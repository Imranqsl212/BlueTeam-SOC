package fleet

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"bluesoc/internal/privatefs"
)

var ErrLegacyTooLarge = errors.New("current fleet registry exceeds the 16 MiB legacy format limit")

// A v2 marker replaces the old JSON atomically. Even binaries built before
// the indexed format existed reject this file instead of writing stale grants.
type indexMarker struct {
	Version    int    `json:"version"`
	Authority  string `json:"authority"`
	Generation string `json:"generation"`
}

func (m *Manager) marker() []byte {
	data, _ := json.Marshal(indexMarker{2, digest(m.authority.Raw), m.indexID})
	return data
}

func (m *Manager) loadMarker(data []byte) error {
	var marker indexMarker
	if json.Unmarshal(data, &marker) != nil || !devicePattern.MatchString(marker.Generation) {
		return ErrUnavailable
	}
	m.indexID = marker.Generation
	if !bytes.Equal(data, m.marker()) {
		return ErrUnavailable
	}
	return nil
}

func (m *Manager) checkMetadata(db *sql.DB) (string, error) {
	var version int
	var authority, generation, source string
	err := db.QueryRow("SELECT version,authority,generation,source FROM metadata WHERE id=1").Scan(&version, &authority, &generation, &source)
	if err != nil || version != 2 || authority != digest(m.authority.Raw) || !devicePattern.MatchString(generation) ||
		(m.indexID != "" && generation != m.indexID) || (source != "" && !digestPattern.MatchString(source)) {
		return "", ErrUnavailable
	}
	// Only startup recovering between database publication and marker
	// publication can be missing its generation.
	if m.indexID == "" {
		m.indexID = generation
	}
	return source, nil
}

// Called exclusively with registry.lock held. The old JSON remains usable
// until the new file is complete. Recovery is possible at either rename.
func (m *Manager) activateIndex() error {
	data, err := m.readFile("registry.json", maxRegistry)
	if err != nil {
		return err
	}
	if _, err := m.links(); err != nil {
		return err
	}
	path := filepath.Join(m.dir, indexName)
	var version struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(data, &version) != nil {
		return ErrUnavailable
	}
	migrating := version.Version == 1
	if migrating {
		state, err := m.decodeLegacy(data)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if err := m.stageIndex(state, digest(data)); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	} else if err := m.loadMarker(data); err != nil {
		return err
	}
	db, err := openDB(path)
	if err != nil {
		return err
	}
	defer db.Close()
	source, err := m.checkMetadata(db)
	if err != nil || (migrating && source != digest(data)) {
		return ErrUnavailable
	}
	var result string
	if db.QueryRow("PRAGMA quick_check(1)").Scan(&result) != nil || result != "ok" {
		return ErrUnavailable
	}
	if source == "" {
		return nil
	}
	// Verify every field, including pending rotations and revocations,
	// before publishing the v2 marker or completing a crashed migration.
	reloaded, err := m.snapshot(db)
	if err != nil || digest(reloaded) != source || (migrating && !bytes.Equal(data, reloaded)) {
		return ErrUnavailable
	}
	if migrating {
		if err := m.persist("registry.json", m.marker()); err != nil {
			return err
		}
	}
	// After this point restoring a stale v1 JSON over the marker must fail
	// closed even if its contents match the original migration input.
	if _, err := db.Exec("UPDATE metadata SET source='' WHERE id=1"); err != nil {
		return ErrUnavailable
	}
	return nil
}

func (m *Manager) stageIndex(state *registry, source string) error {
	path := filepath.Join(m.dir, indexName)
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return ErrUnavailable
		}
	}
	// Create the stage with the same explicit owner and private permissions
	// as the marker. The Windows token's default owner can differ from the user.
	f, err := privatefs.OpenNew(filepath.Join(m.dir, ".index-"+rand.Text()))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Close(); err != nil {
		return err
	}
	db, err := openDB(f.Name())
	if err != nil {
		return err
	}
	m.indexID = randomID(16)
	err = transact(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(schema); err != nil {
			return ErrUnavailable
		}
		if _, err := tx.Exec("INSERT INTO metadata(id,version,authority,generation,source) VALUES(1,2,?,?,?)", state.Authority, m.indexID, source); err != nil {
			return ErrUnavailable
		}
		grants, err := tx.Prepare(insertGrant)
		if err != nil {
			return ErrUnavailable
		}
		defer grants.Close()
		for hash, g := range state.Grants {
			if _, err := grants.Exec(grantArgs(hash, g)...); err != nil {
				return ErrUnavailable
			}
		}
		devices, err := tx.Prepare(insertDevice)
		if err != nil {
			return ErrUnavailable
		}
		defer devices.Close()
		for _, d := range state.Devices {
			if _, err := devices.Exec(deviceArgs(d)...); err != nil {
				return ErrUnavailable
			}
		}
		return nil
	})
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// SQLite committed the stage with synchronous=FULL and closed it above.
	// On Windows use the same write-through, no-replacement move as the
	// rollback export. A read-only directory handle cannot be flushed there.
	if runtime.GOOS == "windows" {
		return publishLegacy(f.Name(), path)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(m.dir)
}

// The only full materialization of the indexed registry is for migration
// verification or a requested rollback. Bound allocations before scanning.
func (m *Manager) snapshot(db *sql.DB) ([]byte, error) {
	var size int64
	if db.QueryRow(`SELECT
		(SELECT coalesce(sum(length(body)+length(token_hash)),0) FROM grants) +
		(SELECT coalesce(sum(length(body)+length(id)),0) FROM devices)`).Scan(&size) != nil {
		return nil, ErrUnavailable
	}
	if size > maxRegistry {
		return nil, ErrLegacyTooLarge
	}
	state := registry{1, digest(m.authority.Raw), map[string]pending{}, map[string]enrolled{}}
	grants, err := db.Query(selectGrant)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer grants.Close()
	for grants.Next() {
		hash, g, err := readGrant(grants)
		if err != nil {
			return nil, ErrUnavailable
		}
		state.Grants[hash] = g
	}
	if grants.Err() != nil {
		return nil, ErrUnavailable
	}
	devices, err := db.Query(selectDevice)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer devices.Close()
	for devices.Next() {
		d, _, err := readDevice(devices)
		if err != nil {
			return nil, ErrUnavailable
		}
		state.Devices[d.ID] = d
	}
	if devices.Err() != nil {
		return nil, ErrUnavailable
	}
	data, err := json.Marshal(state)
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(data) > maxRegistry {
		return nil, ErrLegacyTooLarge
	}
	return data, nil
}

// ExportLegacy writes a consistent v1 registry in a new directory only.
// Stop receivers before taking a paired backup and keep them stopped until
// rollback is complete. A v1 binary must never use a stale copy after writes.
func ExportLegacy(sourceDir, destinationDir string) error {
	if sourceDir == "" || destinationDir == "" {
		return ErrInvalid
	}
	source, err := registryDirectory(sourceDir, false)
	if err != nil {
		return err
	}
	m := &Manager{dir: source, now: time.Now}
	// Older registries have only registry.lock. A receiver starting for the
	// first time has only receiver.lock. Never initialize either in an empty
	// or unrelated directory, and report busy even during first startup.
	if err := privatefs.CheckFile(filepath.Join(source, receiverLock)); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := m.readFile("registry.lock", 0); err != nil {
			return err
		}
	}
	guard, err := lockReceiver(source, true)
	if err != nil {
		return err
	}
	defer guard.Close()
	if _, err := m.readFile("registry.lock", 0); err != nil {
		return err
	}
	dest, err := exportTarget(source, destinationDir)
	if err != nil {
		return err
	}
	return m.locked(func() error {
		material, err := m.readFile("authority.pem", 16<<10)
		if err != nil {
			return err
		}
		if err := m.parseAuthority(material); err != nil {
			return err
		}
		data, err := m.readFile("registry.json", 512)
		if err != nil || m.loadMarker(data) != nil {
			return ErrUnavailable
		}
		db, err := openDB(filepath.Join(m.dir, indexName))
		if err != nil {
			return err
		}
		defer db.Close()
		pending, err := m.checkMetadata(db)
		if err != nil || pending != "" {
			return ErrUnavailable
		}
		snapshot, err := m.snapshot(db)
		if err != nil {
			return err
		}
		links, err := m.links()
		if err != nil {
			return err
		}
		return writeLegacy(dest, material, snapshot, links)
	})
}

// Check actual directory identities, including aliases on case-insensitive
// volumes. The destination cannot be the source or a directory inside it.
func exportTarget(source, destination string) (string, error) {
	dest, err := filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	// On Windows this also rules out UNC paths and reparse points before
	// resolving the parent. A later exclusive rename enforces no replacement.
	err = privatefs.CheckDir(dest)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	exists := err == nil
	parent, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return "", err
	}
	registry, err := os.Stat(source)
	if err != nil {
		return "", err
	}
	current := parent
	if exists {
		current = dest
	}
	for {
		info, err := os.Stat(current)
		if err != nil {
			return "", err
		}
		if os.SameFile(info, registry) {
			return "", ErrInvalid
		}
		if current == filepath.Dir(current) {
			break
		}
		current = filepath.Dir(current)
	}
	if exists {
		return "", os.ErrExist
	}
	return filepath.Join(parent, filepath.Base(dest)), nil
}

// A crash before the rename can leave a private staging directory. Never
// accept it as a rollback or discover and clean up other processes' files.
func writeLegacy(dest string, material, snapshot []byte, links map[string]string) error {
	parent := filepath.Dir(dest)
	stage := filepath.Join(parent, ".fleet-export-"+rand.Text())
	if err := privatefs.Mkdir(stage); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			for _, name := range []string{"authority.pem", "links.json", "registry.json"} {
				os.Remove(filepath.Join(stage, name))
			}
			os.Remove(stage)
		}
	}()
	out := &Manager{dir: stage}
	if err := out.persist("authority.pem", material); err != nil {
		return err
	}
	if len(links) > 0 {
		data, _ := json.Marshal(links)
		if err := out.persist("links.json", data); err != nil {
			return err
		}
	}
	if err := out.persist("registry.json", snapshot); err != nil {
		return err
	}
	if err := publishLegacy(stage, dest); err != nil {
		return err
	}
	published = true
	if runtime.GOOS == "windows" {
		return nil // MoveFileEx was instructed to write through.
	}
	return syncDir(parent)
}
