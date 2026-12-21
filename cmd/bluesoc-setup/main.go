// Command bluesoc-setup installs a fixed offline pair. It never runs either
// binary, opens enrollment material or traverses a collector state directory.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"bluesoc/internal/privatefs"
)

const usage = "use version, install|verify|remove -dir DIR or update|recover -from PREVIOUS_DIR -dir NEW_DIR"
const manifestName = "bluesoc-agent.manifest.json"
const maxBinary = 64 << 20
const setupVersion = "0.2.0"

// The default developer build contains no payload. The offline bundler
// supplies both embedded files and the expected digests at link time.
var (
	bundle                payload
	agentSHA, endpointSHA string
)

type payload struct {
	agent, endpoint []byte
}

type manifest struct {
	Schema   int    `json:"schema"`
	Product  string `json:"product"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Agent    string `json:"agent_sha256"`
	Endpoint string `json:"endpoint_sha256"`
	Version  string `json:"version,omitempty"`
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (p payload) identity() manifest {
	return manifest{1, "bluesoc-agent", runtime.GOOS, runtime.GOARCH, digest(p.agent), digest(p.endpoint), setupVersion}
}

func (m manifest) bytes() []byte {
	b, _ := json.Marshal(m)
	return append(b, '\n')
}

func (m manifest) valid() bool {
	// The first setup release omitted version. Keep its exact manifest
	// readable as an update source, but never remove it with a newer kit.
	if m.Version != "" && m.Version != setupVersion {
		return false
	}
	if m.Schema != 1 || m.Product != "bluesoc-agent" || m.OS != runtime.GOOS || m.Arch != runtime.GOARCH || m.Agent == m.Endpoint {
		return false
	}
	for _, value := range []string{m.Agent, m.Endpoint} {
		if len(value) != 64 || value != strings.ToLower(value) {
			return false
		}
		if _, err := hex.DecodeString(value); err != nil {
			return false
		}
	}
	return true
}

func names() [3]string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return [3]string{"bluesoc-agent" + ext, "bluesoc-endpoint" + ext, manifestName}
}

func main() {
	if err := execute(os.Args[1:], bundle, agentSHA, endpointSHA, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(args []string, p payload, agentHash, endpointHash string, out io.Writer) error {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(out, "bluesoc-setup %s %s/%s\n", setupVersion, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("bluesoc-setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var target, source string
	bind := func(name string, value *string) {
		flags.Func(name, "", func(v string) error {
			if *value != "" || strings.TrimSpace(v) == "" {
				return errors.New(usage)
			}
			*value = v
			return nil
		})
	}
	bind("dir", &target)
	bind("from", &source)
	upgrade := args[0] == "update" || args[0] == "recover"
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || target == "" || upgrade != (source != "") {
		return errors.New(usage)
	}
	if len(p.agent) == 0 || len(p.endpoint) == 0 || len(p.agent) > maxBinary || len(p.endpoint) > maxBinary {
		return errors.New("a complete offline setup bundle is required")
	}
	m := p.identity()
	if !m.valid() || m.Agent != agentHash || m.Endpoint != endpointHash {
		return errors.New("embedded binary checksum mismatch")
	}
	dir, err := directory(target)
	if err != nil {
		return err
	}
	switch args[0] {
	case "update", "recover", "install":
		if source != "" {
			from, err := directory(source)
			if err != nil {
				return err
			}
			if !separateInstallations(from, dir) {
				return errors.New("use separate previous and new installation directories")
			}
			if err := inspect(from, nil); err != nil {
				return fmt.Errorf("previous installation: %w", err)
			}
		}
		// The atomic publish is the only transition. A crash before it
		// leaves the destination absent. A crash after it leaves a complete
		// pair. Never discover, reuse or delete another process's staging area.
		if args[0] == "recover" {
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				if err != nil || inspect(dir, &m) != nil {
					return errors.New("destination does not match this update. Keep both directories and recover to a fresh path")
				}
				fmt.Fprintln(out, "Update already complete. Both installations verified. Nothing was started.")
				return nil
			}
		}
		if err := install(dir, p, m); err != nil {
			if upgrade {
				return fmt.Errorf("update did not finish: %w. Keep the previous directory and retry with recover -from PREVIOUS_DIR -dir NEW_DIR", err)
			}
			return err
		}
		fmt.Fprintf(out, "Installed and verified the offline agent and collector (%s). Nothing was started. Keep device state in a separate directory.\n", setupVersion)
		if source != "" {
			fmt.Fprintln(out, "Previous files retained. Stop the previous agent before switching to the new pair.")
		}
	case "verify":
		if err := inspect(dir, &m); err != nil {
			return err
		}
		fmt.Fprintln(out, "Both installed files match this offline bundle. No collection or network check was performed.")
	case "remove":
		if err := remove(dir, p, m, os.Remove); err != nil {
			return err
		}
		fmt.Fprintln(out, "Removed the matching binaries and installation manifest. Device state and remote enrollment are unchanged.")
	default:
		return errors.New(usage)
	}
	return nil
}

func directory(arg string) (string, error) {
	path, err := filepath.Abs(arg)
	if err != nil || path == filepath.Dir(path) || filepath.Base(arg) == "." || filepath.Base(arg) == ".." {
		return "", errors.New("choose an explicit installation subdirectory")
	}
	// CheckDir on Windows rejects UNC paths and reparse points before access.
	if err := privatefs.CheckDir(path); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil || !info.IsDir() {
		return "", errors.New("choose a real, existing parent directory")
	}
	return path, nil
}

func nested(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// A parent component can have multiple names even when neither installation
// is a symlink. An accepted source contains only three regular files, so the
// only existing parent inside it could be the source directory itself.
func separateInstallations(from, dir string) bool {
	if nested(from, dir) || nested(dir, from) {
		return false
	}
	source, err := os.Lstat(from)
	if err != nil || !source.IsDir() {
		return false
	}
	parent, err := os.Lstat(filepath.Dir(dir))
	if err != nil || !parent.IsDir() || os.SameFile(source, parent) {
		return false
	}
	// Recovery may accept an existing complete pair, but it must be distinct.
	target, err := os.Lstat(dir)
	return os.IsNotExist(err) || err == nil && target.IsDir() && !os.SameFile(source, target)
}

// A previous pair may be inspected for a side-by-side update. Only an
// exact match to the running bundle can authorize removal.
func inspect(dir string, want *manifest) error {
	if err := privatefs.CheckDir(dir); err != nil {
		return err
	}
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != len(names()) {
		return errors.New("expected exactly two binaries and one manifest, keep state elsewhere")
	}
	raw, err := privatefs.ReadFile(filepath.Join(dir, manifestName), 1024)
	var m manifest
	if err != nil || json.Unmarshal(raw, &m) != nil || !m.valid() || !bytes.Equal(raw, m.bytes()) || (want != nil && m != *want) {
		return errors.New("installation manifest missing, changed or for a different bundle")
	}
	for i, sha := range []string{m.Agent, m.Endpoint} {
		name := names()[i]
		path := filepath.Join(dir, name)
		b, err := privatefs.ReadFile(path, maxBinary)
		if err != nil || len(b) == 0 || digest(b) != sha {
			return fmt.Errorf("cannot verify %s", name)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Lstat(path)
			if err != nil || info.Mode().Perm() != 0700 {
				return fmt.Errorf("%s requires mode 0700", name)
			}
		}
	}
	return nil
}

// Only write to a fresh, private staging directory. Publishing a member
// during rollback always uses a separate no-replace rename.
func writeMember(path string, data []byte) error {
	if err := privatefs.WriteFile(path, data); err != nil {
		return err
	}
	if runtime.GOOS != "windows" && filepath.Base(path) != manifestName {
		return os.Chmod(path, 0700)
	}
	return nil
}

// Publish only a complete, checked pair. A concurrent installer or a
// pre-existing destination must never be replaced, even if it is empty.
func install(dir string, p payload, m manifest) error {
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return errors.New("choose a fresh installation directory")
	}
	stage := filepath.Join(filepath.Dir(dir), ".bluesoc-install-"+rand.Text())
	if err := privatefs.Mkdir(stage); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			// Only our own staging files. Never recurse into user data.
			for _, name := range names() {
				os.Remove(filepath.Join(stage, name))
			}
			os.Remove(stage)
		}
	}()
	for i, b := range [][]byte{p.agent, p.endpoint, m.bytes()} {
		if err := writeMember(filepath.Join(stage, names()[i]), b); err != nil {
			return err
		}
	}
	if err := inspect(stage, &m); err != nil {
		return err
	}
	if err := moveNew(stage, dir); err != nil {
		return err
	}
	published = true
	if runtime.GOOS != "windows" {
		parent, err := os.Open(filepath.Dir(dir))
		if err != nil {
			return err
		}
		defer parent.Close()
		if err := parent.Sync(); err != nil {
			return errors.New("installation published but directory sync failed. Verify before using it")
		}
	}
	return nil
}
