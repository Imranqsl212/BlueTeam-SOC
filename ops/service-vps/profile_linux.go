// The owner-only VPS kit runs the shipped Lite CLI. This file prepares a
// fresh, fixed site profile and describes the exact scope for local consent.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"bluesoc/internal/access"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceid"
)

const (
	panelName   = "bluesoc-lite"
	managerName = "bluesoc-vps"
	configName  = "service-inputs.json"
	policyName  = "access.json"
	profileName = "vps.json"
	managerLock = "manager.lock"
	database    = "evidence/site.db"
	workspace   = "svc-site"
)

var (
	errData     = errors.New("select the original private absolute data directory outside the kit")
	errProfile  = errors.New("check the owner policy, site configuration and private export files")
	errKit      = errors.New("use a complete verified Linux kit, extracted privately under this account")
	errApproval = errors.New("review the site and provide its current approval digest")
	errOffline  = errors.New("stop the managed service first")
	hexDigest   = regexp.MustCompile("^[a-f0-9]{64}$")
)

type site struct {
	Root, Kit string
}

type profile struct {
	Schema     int  `json:"schema"`
	Port       int  `json:"port"`
	Inbox      bool `json:"inbox"`
	LocalAgent int  `json:"local_agent,omitempty"`
}

type selection struct {
	profile
	digest string
	inputs []source
	agent  *agentBinding
	check  *checkBinding
}

func (p profile) valid() bool {
	validPort := func(port int) bool {
		return port >= 1024 && port <= 65535 && !(p.Inbox && port == 19120)
	}
	return p.Schema == 1 && validPort(p.Port) &&
		(p.LocalAgent == 0 || validPort(p.LocalAgent) && p.LocalAgent != p.Port)
}

func (p profile) workspaces() []string {
	if p.LocalAgent != 0 {
		return []string{workspace, receiverSpace}
	}
	return []string{workspace}
}

func encode(value any) []byte {
	data, _ := json.MarshalIndent(value, "", "  ")
	return append(data, '\n')
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s site) file(name string) string { return filepath.Join(s.Root, name) }
func (s site) panel() string           { return filepath.Join(s.Kit, panelName) }

func selectSite(path string) (site, error) {
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != managerName || os.Geteuid() == 0 {
		return site{}, errKit
	}
	s := site{Root: path, Kit: filepath.Dir(exe)}
	parent := filepath.Dir(path)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil || !filepath.IsAbs(path) || parent == path || resolved != parent ||
		filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n") ||
		strings.HasPrefix(path+"/", s.Kit+"/") || strings.HasPrefix(s.Kit+"/", path+"/") ||
		privatefs.RestrictedSource("", path) {
		return site{}, errData
	}
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 ||
		info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return site{}, errData
	}
	return s, nil
}

// Keep the site export list deliberately small. The server cannot read a
// file until an operator registers the matching live source in the UI.
type source struct{ Format, Name, Resource, File string }

var defaults = []source{
	{"nginx", "edge", "edge-vps", "nginx.jsonl"},
	{"app", "backend", "app-vps", "app.jsonl"},
	{"linux", "node", "linux-vps", "linux.jsonl"},
}

func (s site) config(v selection) []byte {
	rows := make([]map[string]any, 0, len(v.inputs)+2)
	for _, input := range v.inputs {
		rows = append(rows, map[string]any{
			"workspace": workspace, "service": "site", "environment": "production",
			"resource": input.Resource, "source": input.Name, "format": input.Format,
			"path": s.file("inputs/" + input.File),
		})
	}
	if v.agent != nil {
		rows = append(rows, v.agent.row())
	}
	if v.check != nil {
		rows = append(rows, v.check.row())
	}
	config := map[string]any{"workspaces": []string{workspace}, "inputs": rows}
	if v.Inbox {
		config["receivers"] = []map[string]any{{
			"workspace": workspace, "service": "site", "id": "duty", "port": 19120, "channel": "webhook",
		}}
	}
	return encode(config)
}

func replacement(id string) bool {
	return serviceid.Valid(id) && id != "example-nginx" && id != "example-app" &&
		!slices.ContainsFunc(defaults, func(item source) bool { return item.Name == id })
}

func exportSelection(names []string) ([]source, error) {
	if len(names) != len(defaults) {
		return nil, errProfile
	}
	inputs := slices.Clone(defaults)
	for i, id := range names {
		if id == inputs[i].Name {
			continue
		}
		if !replacement(id) || slices.ContainsFunc(inputs, func(row source) bool { return row.Name == id }) {
			return nil, errProfile
		}
		inputs[i].Name, inputs[i].File = id, "replacement-"+id+".jsonl"
	}
	return inputs, nil
}

func (s site) configured(p profile) (selection, error) {
	v := selection{profile: p}
	if privatefs.CheckDir(s.file("inputs")) != nil {
		return v, errProfile
	}
	data, err := privatefs.ReadFile(s.file(configName), 32<<10)
	var parsed struct {
		Inputs []struct {
			agentBinding
			Check *struct{ Port int } `json:"local_check"`
		}
	}
	if err != nil || json.Unmarshal(data, &parsed) != nil || len(parsed.Inputs) < len(defaults) || len(parsed.Inputs) > len(defaults)+2 {
		return v, errProfile
	}
	names := make([]string, len(defaults))
	for i := range defaults {
		names[i] = parsed.Inputs[i].Source
	}
	v.inputs, err = exportSelection(names)
	if err != nil {
		return v, err
	}
	// The canonical sequence is files, optional enrolled device, then
	// optional local check. Re-encoding below also checks every fixed field.
	extra := parsed.Inputs[len(defaults):]
	if len(extra) > 0 && extra[0].Check == nil {
		v.agent = &extra[0].agentBinding
		if p.LocalAgent == 0 || !v.agent.valid(v.inputs) {
			return v, errProfile
		}
		extra = extra[1:]
	}
	if len(extra) == 1 && extra[0].Check != nil {
		v.check = &checkBinding{Source: extra[0].Source, Port: extra[0].Check.Port}
		if !v.check.valid(v) {
			return v, errProfile
		}
	}
	if !bytes.Equal(data, s.config(v)) {
		return v, errProfile
	}
	return v, nil
}

// Prepare a replacement only after the operator revokes the old source
// through the UI. The site CLI never updates the SQLite catalog directly.
func (s site) replaceSource(format, id string) error {
	if _, err := s.kitDigest(); err != nil {
		return err
	}
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	if !missing(s.file(restorePending)) {
		return errPair
	}
	p, err := s.readProfile()
	if err != nil {
		return err
	}
	v, err := s.configured(p)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(v.inputs, func(row source) bool { return row.Format == format })
	if i < 0 || !replacement(id) || v.check.uses(id) || v.agent != nil && v.agent.Source == id ||
		slices.ContainsFunc(v.inputs, func(row source) bool { return row.Name == id }) {
		return errors.New("select a configured format and a fresh source ID")
	}
	v.inputs[i].Name, v.inputs[i].File = id, "replacement-"+id+".jsonl"
	if create(s.file("inputs/"+v.inputs[i].File), nil) != nil {
		return errors.New("select an unused source ID, existing exports stay in place")
	}
	if privatefs.WriteFile(s.file(configName), s.config(v)) != nil {
		return errors.New("cannot save the site selection, check storage and retain all prior exports")
	}
	fmt.Printf("Prepared inputs/%s. Review before starting, then register %s in the panel.\n", v.inputs[i].File, id)
	return nil
}

func create(path string, data []byte) error {
	f, err := privatefs.OpenNew(path)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

// Never reuse a directory. A partially written profile cannot be used
// until its final marker exists. Leave any interruption visible to the owner.
func (s site) init(p profile) error {
	if !p.valid() {
		return errors.New("select distinct non-privileged ports for the panel and any local receiver or inbox")
	}
	if _, err := s.kitDigest(); err != nil {
		return err
	}
	for _, path := range []string{s.Root, s.file("inputs"), s.file("evidence")} {
		if privatefs.Mkdir(path) != nil {
			return errors.New("cannot initialize the private site, select a new directory")
		}
	}
	for _, item := range defaults {
		if create(s.file("inputs/"+item.File), nil) != nil {
			return errProfile
		}
	}
	if p.LocalAgent != 0 && privatefs.Mkdir(s.file(receiverDir)) != nil {
		return errProfile
	}
	if err := s.writeOwner(p, false); err != nil {
		return err
	}
	if create(s.file(configName), s.config(selection{profile: p, inputs: defaults})) != nil ||
		create(s.file(managerLock), nil) != nil ||
		create(s.file(profileName), encode(p)) != nil {
		return errProfile
	}
	return nil
}

func (s site) writeOwner(p profile, replace bool) error {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errProfile
	}
	credential := hex.EncodeToString(random[:])
	policy := []map[string]any{{
		"id": "owner", "role": "admin", "workspaces": p.workspaces(), "token_sha256": digest([]byte(credential)),
	}}
	if create(s.file("owner.token"), []byte(credential+"\n")) != nil {
		return errors.New("cannot create a fresh owner.token, secure any existing transfer file first")
	}
	write := create
	if replace {
		write = privatefs.WriteFile
	}
	if write(s.file(policyName), encode(policy)) != nil {
		return errors.New("owner policy update unconfirmed, keep the transfer file private and review local storage")
	}
	return nil
}

func (s site) rotateOwner() error {
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	// Never replace a different access policy or reuse an old transfer file.
	v, err := s.scope()
	if err != nil {
		return err
	}
	if err := s.writeOwner(v.profile, true); err != nil {
		return err
	}
	fmt.Println("Changed the owner policy. Secure owner.token, review the new scope, start and confirm access.")
	return nil
}

// Check the binaries against the independently verified archive's manifest.
// Hash only owner-private regular files. Runtime logs and secrets stay out.
func (s site) kitDigest() (string, error) {
	if privatefs.CheckDir(s.Kit) != nil {
		return "", errKit
	}
	sums, err := privatefs.ReadFile(filepath.Join(s.Kit, "SHA256SUMS"), 16<<10)
	if err != nil {
		return "", errKit
	}
	for _, name := range []string{panelName, managerName} {
		f, err := privatefs.OpenRead(filepath.Join(s.Kit, name))
		if err != nil {
			return "", errKit
		}
		info, err := f.Stat()
		hash := sha256.New()
		size, copyErr := io.Copy(hash, io.LimitReader(f, (96<<20)+1))
		if f.Close() != nil || copyErr != nil || err != nil || info.Mode().Perm() != 0700 ||
			size != info.Size() || size > 96<<20 || size < 64 ||
			!bytes.Contains(append([]byte{'\n'}, sums...), []byte(fmt.Sprintf("\n%x  %s\n", hash.Sum(nil), name))) {
			return "", errKit
		}
	}
	return digest(sums), nil
}

func (s site) layout() error {
	for _, path := range []string{s.Root, s.file("evidence")} {
		if privatefs.CheckDir(path) != nil {
			return errData
		}
	}
	for _, path := range []string{s.file(managerLock), s.file(profileName)} {
		if privatefs.CheckFile(path) != nil {
			return errData
		}
	}
	return nil
}

func (s site) checkDatabase() error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := privatefs.CheckDatabaseFile(s.file(database + suffix)); err != nil && !os.IsNotExist(err) {
			return errData
		}
	}
	return nil
}

func (s site) readProfile() (profile, error) {
	var p profile
	raw, err := privatefs.ReadFile(s.file(profileName), 2048)
	if err != nil || json.Unmarshal(raw, &p) != nil || !bytes.Equal(raw, encode(p)) ||
		!p.valid() {
		return p, errProfile
	}
	return p, nil
}

func (s site) scope() (selection, error) {
	var v selection
	kit, err := s.kitDigest()
	if err != nil {
		return v, err
	}
	v.profile, err = s.readProfile()
	if err != nil {
		return v, err
	}
	v, err = s.configured(v.profile)
	if err != nil {
		return v, err
	}
	policy, err := access.Load(s.file(policyName))
	if err != nil {
		return v, errProfile
	}
	granted := map[string]bool{}
	expected := v.workspaces()
	unexpected := false
	err = policy.EachGrant(func(actor, role, w string) {
		if actor == "owner" && role == "admin" && slices.Contains(expected, w) && !granted[w] {
			granted[w] = true
		} else {
			unexpected = true
		}
	})
	if err != nil || len(granted) != len(expected) || unexpected {
		return v, errProfile
	}
	accessData, err := privatefs.ReadFile(s.file(policyName), 1<<20)
	if err != nil || s.checkDatabase() != nil {
		return v, errProfile
	}
	fields := []string{"site/1", s.Root, kit, digest(encode(v.profile)), digest(s.config(v)), digest(accessData)}
	if err := s.receiverScope(v, &fields); err != nil {
		return v, err
	}
	if v.check != nil {
		// An unbind followed by an identical bind still requires a new
		// review. Only the manager atomically replaces the operator file.
		info, err := os.Lstat(s.file(configName))
		if err != nil {
			return v, errProfile
		}
		stat := info.Sys().(*syscall.Stat_t)
		fields = append(fields, fmt.Sprintf("check:%d:%d:%d:%d", stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec))
	}
	for _, item := range v.inputs {
		path := s.file("inputs/" + item.File)
		if privatefs.CheckFile(path) != nil || privatefs.RestrictedSource("", path) {
			return v, errProfile
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			return v, errProfile
		}
		stat := info.Sys().(*syscall.Stat_t)
		fields = append(fields, strconv.FormatUint(uint64(stat.Dev), 10), strconv.FormatUint(stat.Ino, 10))
	}
	v.digest = digest(encode(fields))
	return v, nil
}
