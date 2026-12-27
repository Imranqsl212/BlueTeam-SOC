package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bluesoc/internal/privatefs"
)

const (
	snapshotName = "snapshot.json"
	snapshotDB   = "site.db"
)

// The Lite profile uses the legacy registry exclusively. Preserve its
// canonical files byte-for-byte under the receiver's own offline locks.
var receiverParts = []struct {
	name string
	max  int64
}{
	{"receiver/authority.pem", 16 << 10},
	{"receiver/registry.json", 16 << 20},
	{"receiver/links.json", 1 << 20},
}

type snapshot struct {
	Version int               `json:"version"`
	Profile profile           `json:"profile"`
	Exports []string          `json:"exports"`
	Agent   *agentBinding     `json:"agent,omitempty"`
	Files   map[string]string `json:"sha256"`
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return errPair
	}
	if errors.Join(dir.Sync(), dir.Close()) != nil {
		return errPair
	}
	return nil
}

func noSidecars(path string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if !missing(path + suffix) {
			return false
		}
	}
	return true
}

// No journal sidecar belongs to a closed, independently stored snapshot.
// Hash the exact private database bytes, without loading the DB into memory.
func snapshotHash(path string) (string, error) {
	if !noSidecars(path) {
		return "", errPair
	}
	f, err := privatefs.OpenRead(path)
	if err != nil {
		return "", errPair
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 {
		return "", errPair
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, info.Size()+1))
	if err != nil || n != info.Size() {
		return "", errPair
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s site) pairedSnapshot(path, expected string) error {
	dst, err := selectSite(path)
	if err != nil || privatefs.CheckDir(filepath.Dir(path)) != nil ||
		strings.HasPrefix(path+"/", s.Root+"/") || strings.HasPrefix(s.Root+"/", path+"/") {
		return errors.New("use an independent private directory outside the site and kit")
	}
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	v, err := s.scope()
	if err != nil {
		return err
	}
	if v.LocalAgent == 0 {
		return errors.New("only an initialized local Fleet profile uses paired backups")
	}
	restoring := expected != ""
	if restoring && v.check != nil {
		return errRestoreCheck
	}
	if restoring != missing(s.file(database)) || !restoring && !missing(path) {
		return errors.New("back up an existing site to a new directory or restore into a fresh local Fleet profile")
	}
	// The same order is used by the receiver's exporter. Keep lock files
	// in place on release. The SQLite subprocess inherits all three locks.
	lifetime, err := privatefs.TryLock(s.file("receiver/receiver.lock"))
	if err != nil {
		return errOffline
	}
	defer lifetime.Close()
	registry, err := privatefs.TryLock(s.file("receiver/registry.lock"))
	if err != nil {
		return errOffline
	}
	defer registry.Close()
	if restoring {
		return s.restoreSite(v, dst, expected, lock, lifetime, registry)
	}
	return s.backupSite(v, dst, lock, lifetime, registry)
}

func (s site) backupSite(v selection, dst site, locks ...*os.File) error {
	if privatefs.Mkdir(dst.Root) != nil || privatefs.Mkdir(dst.file(receiverDir)) != nil {
		return errPair
	}
	if err := s.snapshotDatabase("backup", dst.file(snapshotDB), locks...); err != nil {
		return err
	}
	hash, err := snapshotHash(dst.file(snapshotDB))
	if err != nil {
		return err
	}
	manifest := snapshot{Version: 1, Profile: v.profile, Agent: v.agent, Files: map[string]string{snapshotDB: hash}}
	for _, source := range v.inputs {
		manifest.Exports = append(manifest.Exports, source.Name)
	}
	for _, part := range receiverParts {
		data, err := privatefs.ReadFile(s.file(part.name), part.max)
		if err != nil || len(data) == 0 || create(dst.file(part.name), data) != nil {
			return errPair
		}
		manifest.Files[part.name] = digest(data)
	}
	raw := encode(manifest)
	if syncDir(dst.file(receiverDir)) != nil || create(dst.file(snapshotName), raw) != nil ||
		syncDir(dst.Root) != nil || syncDir(filepath.Dir(dst.Root)) != nil {
		return errPair
	}
	if _, _, err := dst.verifySnapshot(v.profile, digest(raw)); err != nil {
		return err
	}
	fmt.Println("Snapshot files verified. Protect private signing material and evidence. Store the digest separately and test an isolated restore.")
	fmt.Println("sha256", digest(raw))
	return nil
}

// Verify every hash before touching a fresh site's data. The operator must
// supply the recorded digest from outside the backup directory.
func (src site) verifySnapshot(p profile, expected string) (snapshot, []source, error) {
	var m snapshot
	if privatefs.CheckDir(src.Root) != nil || privatefs.CheckDir(src.file(receiverDir)) != nil {
		return m, nil, errPair
	}
	raw, err := privatefs.ReadFile(src.file(snapshotName), 32<<10)
	if err != nil || digest(raw) != expected || json.Unmarshal(raw, &m) != nil || !bytes.Equal(raw, encode(m)) ||
		m.Version != 1 || m.Profile != p || len(m.Files) != 1+len(receiverParts) {
		return m, nil, errPair
	}
	inputs, err := exportSelection(m.Exports)
	if err != nil || m.Agent != nil && !m.Agent.valid(inputs) {
		return m, nil, errPair
	}
	for _, part := range receiverParts {
		data, err := privatefs.ReadFile(src.file(part.name), part.max)
		if err != nil || len(data) == 0 || digest(data) != m.Files[part.name] {
			return m, nil, errPair
		}
	}
	hash, err := snapshotHash(src.file(snapshotDB))
	if err != nil || hash != m.Files[snapshotDB] {
		return m, nil, errPair
	}
	return m, inputs, nil
}

func (s site) restoreSite(v selection, src site, expected string, locks ...*os.File) error {
	if v.agent != nil || !slices.Equal(v.inputs, defaults) || !missing(s.file(sessionName)) {
		return errPair
	}
	exports, err := os.Open(s.file("inputs"))
	if err != nil {
		return errPair
	}
	entries, readErr := exports.ReadDir(len(defaults) + 1)
	if exports.Close() != nil || readErr != nil || len(entries) != len(defaults) {
		return errPair
	}
	for _, item := range defaults {
		info, err := os.Lstat(s.file("inputs/" + item.File))
		if err != nil || info.Size() != 0 {
			return errPair
		}
	}
	m, inputs, err := src.verifySnapshot(v.profile, expected)
	if err != nil {
		return err
	}
	// Any interrupted restore stays visibly incomplete. Never resume a
	// partial site, overwrite the older one or silently mint a new authority.
	if create(s.file(restorePending), []byte("incomplete paired restore\n")) != nil || syncDir(s.Root) != nil {
		return errPair
	}
	if err := s.snapshotDatabase("restore", src.file(snapshotDB), locks...); err != nil {
		return err
	}
	for _, part := range receiverParts {
		data, err := privatefs.ReadFile(src.file(part.name), part.max)
		if err != nil || digest(data) != m.Files[part.name] || create(s.file(part.name), data) != nil {
			return errPair
		}
		got, err := privatefs.ReadFile(s.file(part.name), part.max)
		if err != nil || digest(got) != m.Files[part.name] {
			return errPair
		}
	}
	for i, item := range inputs {
		if item != defaults[i] && create(s.file("inputs/"+item.File), nil) != nil {
			return errPair
		}
	}
	// Do not carry the original host's application port to the new site.
	v.inputs, v.agent = inputs, m.Agent
	if privatefs.WriteFile(s.file(configName), s.config(v)) != nil {
		return errPair
	}
	for _, name := range []string{receiverDir, "inputs", "evidence"} {
		if syncDir(s.file(name)) != nil {
			return errPair
		}
	}
	if os.Remove(s.file(restorePending)) != nil || syncDir(s.Root) != nil {
		return errPair
	}
	fmt.Println("Restored the private pair. Keep agents paused. Review revocations, grants, notifications and file baselines before resuming.")
	return nil
}
