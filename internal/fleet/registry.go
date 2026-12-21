// Package fleet implements the device-facing TLS service. Its private registry
// is separate from the event database. The callback must return only after
// committing a batch and must tolerate replay if a receipt is lost.
package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/privatefs"
)

const (
	MaxRows       = 256
	MaxBatchBytes = 1 << 20
	maxRegistry   = 16 << 20
	grantTTL      = 10 * time.Minute
	deviceTTL     = 30 * 24 * time.Hour
)

var (
	ErrInvalid     = errors.New("invalid fleet request")
	ErrDenied      = errors.New("enrollment grant is invalid, expired or already used")
	ErrRevoked     = errors.New("device certificate is no longer active")
	ErrExpired     = errors.New("certificate expired or not yet valid, check the clock")
	ErrConflict    = errors.New("fleet identity or event conflict")
	ErrUnavailable = errors.New("fleet service temporarily unavailable")
)

type Spec struct {
	Alias   string   `json:"alias"`
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Profile string   `json:"profile"`
	Group   string   `json:"group"`
	Tags    []string `json:"tags"`
}

type Device struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Spec
	Version   string `json:"version"`
	LastSeen  string `json:"last_seen"`
	ExpiresAt string `json:"expires_at"`
	Revoked   bool   `json:"revoked"`
}

type Grant struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

type Receipt struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
}

type Identity struct {
	Device  Device `json:"device"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

type pending struct {
	Workspace string    `json:"workspace"`
	ExpiresAt time.Time `json:"expires_at"`
	Spec
}

type enrolled struct {
	Device
	Fingerprint string `json:"fingerprint"`
	Pending     string `json:"pending_fingerprint,omitempty"`
}

type registry struct {
	Version   int                 `json:"version"`
	Authority string              `json:"authority"`
	Grants    map[string]pending  `json:"grants"`
	Devices   map[string]enrolled `json:"devices"`
}

type Manager struct {
	mu        sync.RWMutex
	dir       string
	indexID   string
	authority *x509.Certificate
	key       ed25519.PrivateKey
	server    tls.Certificate
	now       func() time.Time
	deliver   func(context.Context, Device, []json.RawMessage) (Receipt, error)
}

var (
	aliasPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	workspacePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	digestPattern    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	devicePattern    = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

func label(s string) bool {
	return len(s) <= 64 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) == -1
}

func validLabels(group string, tags []string) bool {
	if !label(group) || len(tags) > 16 {
		return false
	}
	seen := make(map[string]bool)
	for _, tag := range tags {
		if tag == "" || !label(tag) || seen[tag] {
			return false
		}
		seen[tag] = true
	}
	return true
}

func (s Spec) valid() bool {
	return aliasPattern.MatchString(s.Alias) && (s.OS == "linux" || s.OS == "macos" || s.OS == "windows") &&
		(s.Arch == "amd64" || s.Arch == "arm64") &&
		(s.Profile == "minimal" || s.Profile == "standard" || s.Profile == "advanced" || s.Profile == "custom") &&
		validLabels(s.Group, s.Tags)
}

func digest(b []byte) string {
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

func randomID(size int) string {
	buf := make([]byte, size)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// Open creates a private authority once. Reopening never replaces missing
// registry or signing material in an already initialized directory.
func Open(dir string, hosts []string, deliver func(context.Context, Device, []json.RawMessage) (Receipt, error)) (*Manager, error) {
	return openManager(dir, hosts, deliver, false)
}

// OpenIndexed explicitly selects the indexed receiver and upgrades a v1
// registry under the startup lock. Open never migrates or downgrades a store.
func OpenIndexed(dir string, hosts []string, deliver func(context.Context, Device, []json.RawMessage) (Receipt, error)) (*Manager, error) {
	return openManager(dir, hosts, deliver, true)
}

func openManager(dir string, hosts []string, deliver func(context.Context, Device, []json.RawMessage) (Receipt, error), indexed bool) (*Manager, error) {
	if dir == "" || deliver == nil || !validHosts(hosts) {
		return nil, ErrInvalid
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := privatefs.MkdirAll(path); err != nil {
		return nil, err
	}
	m := &Manager{dir: path, deliver: deliver, now: time.Now}
	err = m.locked(func() error {
		material, err := m.readFile("authority.pem", 16<<10)
		creating := errors.Is(err, os.ErrNotExist)
		if creating {
			for _, file := range []string{"registry.json", indexName, "links.json"} {
				if _, err := os.Lstat(filepath.Join(m.dir, file)); !errors.Is(err, os.ErrNotExist) {
					return errors.New("fleet signing authority missing")
				}
			}
			material, err = newAuthority(m.now())
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := m.loadAuthority(material, hosts); err != nil {
			return err
		}
		if creating {
			if err := m.persist("authority.pem", material); err != nil {
				return err
			}
			if err := m.save(&registry{1, digest(m.authority.Raw), map[string]pending{}, map[string]enrolled{}}); err != nil {
				return err
			}
		}
		if indexed {
			return m.activateIndex()
		}
		_, err = m.load()
		return err
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// The advisory lock also protects against a concurrent receiver process
// accepting a spent grant or using an already revoked identity.
func (m *Manager) locked(fn func() error) error {
	return m.gate(true, fn)
}

// Serializes legacy access, migration, pairing and export. Indexed operations
// may share the gate, even across receiver processes.
func (m *Manager) gate(exclusive bool, fn func() error) error {
	if exclusive {
		m.mu.Lock()
		defer m.mu.Unlock()
	} else {
		m.mu.RLock()
		defer m.mu.RUnlock()
	}
	return m.fileLock("registry.lock", exclusive, fn)
}

func (m *Manager) fileLock(name string, exclusive bool, fn func() error) error {
	f, err := privatefs.Lock(filepath.Join(m.dir, name), exclusive)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn()
}

func (m *Manager) readFile(name string, limit int64) ([]byte, error) {
	return privatefs.ReadFile(filepath.Join(m.dir, name), limit)
}

func (m *Manager) persist(name string, data []byte) error {
	return privatefs.WriteFile(filepath.Join(m.dir, name), data)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (m *Manager) save(state *registry) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxRegistry {
		return ErrUnavailable
	}
	return m.persist("registry.json", data)
}

func (m *Manager) load() (*registry, error) {
	if _, err := os.Lstat(filepath.Join(m.dir, indexName)); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("indexed fleet registry present, use the indexed receiver")
	}
	data, err := m.readFile("registry.json", maxRegistry)
	if err != nil {
		return nil, err
	}
	return m.decodeLegacy(data)
}

func (m *Manager) decodeLegacy(data []byte) (*registry, error) {
	var r registry
	if json.Unmarshal(data, &r) != nil || r.Version != 1 || r.Authority != digest(m.authority.Raw) ||
		r.Grants == nil || r.Devices == nil {
		return nil, ErrUnavailable
	}
	// Accept only our own canonical encoding. This also rejects duplicate or
	// omitted fields such as a dropped revocation flag.
	encoded, err := json.Marshal(r)
	if err != nil || !bytes.Equal(encoded, data) {
		return nil, ErrUnavailable
	}
	for hash, g := range r.Grants {
		if !validGrant(hash, g) {
			return nil, ErrUnavailable
		}
	}
	for id, d := range r.Devices {
		if !validDevice(id, d) {
			return nil, ErrUnavailable
		}
	}
	return &r, nil
}

func validGrant(hash string, g pending) bool {
	return digestPattern.MatchString(hash) && workspacePattern.MatchString(g.Workspace) && g.valid() && !g.ExpiresAt.IsZero()
}

func validDevice(id string, d enrolled) bool {
	_, err := time.Parse(time.RFC3339Nano, d.ExpiresAt)
	return err == nil && id == d.ID && devicePattern.MatchString(id) && workspacePattern.MatchString(d.Workspace) &&
		d.valid() && digestPattern.MatchString(d.Fingerprint) &&
		(d.Pending == "" || digestPattern.MatchString(d.Pending) && d.Pending != d.Fingerprint)
}

func (m *Manager) access(write bool, fn func(*registry) error) error {
	return m.locked(func() error {
		state, err := m.load()
		if err != nil {
			return ErrUnavailable
		}
		if err := fn(state); err != nil {
			return err
		}
		if write && m.save(state) != nil {
			return ErrUnavailable
		}
		return nil
	})
}

func (m *Manager) Grant(workspace string, spec Spec) (Grant, error) {
	if !workspacePattern.MatchString(workspace) || !spec.valid() {
		return Grant{}, ErrInvalid
	}
	spec.Tags = append([]string{}, spec.Tags...)
	if m.indexID != "" {
		return m.grantIndexed(workspace, spec)
	}
	var out Grant
	err := m.access(true, func(state *registry) error {
		now := m.now().UTC()
		for _, d := range state.Devices {
			if d.Workspace == workspace && d.Alias == spec.Alias && !d.Revoked {
				return ErrConflict
			}
		}
		for key, g := range state.Grants {
			// Reissuing a pending grant for this host cancels the previous one.
			if !g.ExpiresAt.After(now) || (g.Workspace == workspace && g.Alias == spec.Alias) {
				delete(state.Grants, key)
			}
		}
		grant, record := newGrant(workspace, spec, now)
		out = grant
		state.Grants[digest([]byte(out.Token))] = record
		return nil
	})
	if err != nil {
		return Grant{}, err
	}
	return out, nil
}

func newGrant(workspace string, spec Spec, now time.Time) (Grant, pending) {
	until := now.UTC().Add(grantTTL)
	return Grant{Token: randomID(32), ExpiresAt: timestamp(until)}, pending{workspace, until, spec}
}

func (m *Manager) Devices(workspace string) []Device {
	if m.indexID != "" {
		devices, _, err := m.indexedPage(workspace, "", "", 0)
		if err != nil {
			return nil
		}
		return devices
	}
	devices := []Device{}
	err := m.access(false, func(state *registry) error {
		for _, d := range state.Devices {
			if d.Workspace == workspace {
				devices = append(devices, d.Device)
			}
		}
		return nil
	})
	if err != nil {
		return nil // An unreadable registry is distinct from an empty fleet.
	}
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Alias == devices[j].Alias {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].Alias < devices[j].Alias
	})
	return devices
}

// DevicesPage uses the last returned (alias, ID) pair, exclusive. The stable
// ID breaks ties when a revoked alias has subsequently been re-enrolled.
func (m *Manager) DevicesPage(workspace, afterAlias, afterID string, limit int) ([]Device, bool, error) {
	if !workspacePattern.MatchString(workspace) || limit < 1 || limit > 500 ||
		((afterAlias != "" || afterID != "") && (!aliasPattern.MatchString(afterAlias) || !devicePattern.MatchString(afterID))) {
		return nil, false, ErrInvalid
	}
	if m.indexID != "" {
		return m.indexedPage(workspace, afterAlias, afterID, limit)
	}
	list := m.Devices(workspace)
	if list == nil {
		return nil, false, ErrUnavailable
	}
	start := sort.Search(len(list), func(i int) bool {
		return list[i].Alias > afterAlias || list[i].Alias == afterAlias && list[i].ID > afterID
	})
	end := min(start+limit, len(list))
	return list[start:end], end < len(list), nil
}

func (m *Manager) changeDevice(id string, missing error, fn func(*enrolled) error) error {
	if !devicePattern.MatchString(id) {
		return missing
	}
	if m.indexID != "" {
		return m.changeIndexedDevice(id, missing, fn)
	}
	return m.access(true, func(state *registry) error {
		d, ok := state.Devices[id]
		if !ok {
			return missing
		}
		if err := fn(&d); err != nil {
			return err
		}
		state.Devices[id] = d
		return nil
	})
}

func (m *Manager) Revoke(workspace, id string) error {
	return m.changeDevice(id, ErrInvalid, func(d *enrolled) error {
		if d.Workspace != workspace {
			return ErrInvalid
		}
		d.Revoked = true
		d.Pending = ""
		return nil
	})
}

func (m *Manager) Update(workspace, id, group string, tags []string) error {
	if !validLabels(group, tags) {
		return ErrInvalid
	}
	return m.changeDevice(id, ErrInvalid, func(d *enrolled) error {
		if d.Workspace != workspace {
			return ErrInvalid
		}
		if d.Revoked {
			return ErrRevoked
		}
		d.Group, d.Tags = group, append([]string{}, tags...)
		return nil
	})
}

type pairing = func(authority, link string, occupied bool, revoked []string) (string, []string, error)

// Pair serializes startup with grants, revocations and ingest. The public CA
// digest identifies the receiver. A random link identifies the evidence
// lineage, including trusted restores. A revocation from either side wins.
func (m *Manager) Pair(workspace string, connect pairing) error {
	if !workspacePattern.MatchString(workspace) || connect == nil {
		return ErrInvalid
	}
	if m.indexID != "" {
		return m.pairIndexed(workspace, connect)
	}
	return m.access(true, func(r *registry) error {
		occupied := false
		var revoked []string
		for _, g := range r.Grants {
			if g.Workspace == workspace {
				occupied = true
			}
		}
		for id, d := range r.Devices {
			if d.Workspace == workspace {
				occupied = true
				if d.Revoked {
					revoked = append(revoked, id)
				}
			}
		}
		deny, err := m.pairWorkspace(workspace, occupied, revoked, connect)
		if err != nil {
			return err
		}
		for _, id := range deny {
			if d, ok := r.Devices[id]; ok && d.Workspace == workspace {
				d.Revoked = true
				d.Pending = ""
				r.Devices[id] = d
			}
		}
		return nil
	})
}

func (m *Manager) links() (map[string]string, error) {
	data, err := m.readFile("links.json", 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	var links map[string]string
	if err != nil || json.Unmarshal(data, &links) != nil || links == nil {
		return nil, ErrUnavailable
	}
	canonical, _ := json.Marshal(links)
	if !bytes.Equal(data, canonical) {
		return nil, ErrUnavailable
	}
	for workspace, id := range links {
		if !workspacePattern.MatchString(workspace) || !digestPattern.MatchString(id) {
			return nil, ErrUnavailable
		}
	}
	return links, nil
}

func (m *Manager) pairWorkspace(workspace string, occupied bool, revoked []string, connect pairing) ([]string, error) {
	links, err := m.links()
	if err != nil {
		return nil, err
	}
	link, deny, err := connect(digest(m.authority.Raw), links[workspace], occupied, revoked)
	if err != nil {
		return nil, err
	}
	if !digestPattern.MatchString(link) || links[workspace] != "" && links[workspace] != link {
		return nil, ErrInvalid
	}
	if links[workspace] != link {
		links[workspace] = link
		data, _ := json.Marshal(links)
		if len(data) > 1<<20 {
			return nil, ErrUnavailable
		}
		if err = m.persist("links.json", data); err != nil {
			return nil, err
		}
	}
	return deny, nil
}
