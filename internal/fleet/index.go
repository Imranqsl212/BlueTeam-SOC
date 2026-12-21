package fleet

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"bluesoc/internal/privatefs"

	_ "github.com/mattn/go-sqlite3"
)

const indexName = "registry.db"

// The canonical records preserve v1 field semantics. The extra columns are
// checked against those records on read and support bounded indexed lookups.
const schema = `
CREATE TABLE metadata (
	id INTEGER PRIMARY KEY CHECK (id=1),
	version INTEGER NOT NULL CHECK (version=2),
	authority TEXT NOT NULL,
	generation TEXT NOT NULL,
	source TEXT NOT NULL
);
CREATE TABLE grants (
	token_hash TEXT PRIMARY KEY,
	workspace TEXT NOT NULL,
	alias TEXT NOT NULL,
	expires TEXT NOT NULL,
	body BLOB NOT NULL,
	UNIQUE(workspace,alias)
) WITHOUT ROWID;
CREATE INDEX grant_expiration ON grants(expires);
CREATE TABLE devices (
	id TEXT PRIMARY KEY,
	workspace TEXT NOT NULL,
	alias TEXT NOT NULL,
	revoked INTEGER NOT NULL CHECK (revoked IN (0,1)),
	body BLOB NOT NULL
) WITHOUT ROWID;
CREATE UNIQUE INDEX active_device ON devices(workspace,alias) WHERE revoked=0;
CREATE INDEX device_listing ON devices(workspace,alias,id);
CREATE INDEX revoked_devices ON devices(workspace,id) WHERE revoked=1;
`

const (
	insertGrant  = "INSERT INTO grants(token_hash,workspace,alias,expires,body) VALUES(?,?,?,?,?)"
	insertDevice = "INSERT INTO devices(id,workspace,alias,revoked,body) VALUES(?,?,?,?,?)"
	selectGrant  = "SELECT token_hash,workspace,alias,expires,body FROM grants"
	selectDevice = "SELECT id,workspace,alias,revoked,body FROM devices"
)

// Open only existing files. SQLite's rollback journal is recoverable after a
// crash. WAL and shared-memory files do not belong to this registry format.
func openDB(path string) (*sql.DB, error) {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		err := privatefs.CheckDatabaseFile(path + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || suffix == "-wal" || suffix == "-shm" {
			return nil, ErrUnavailable
		}
	}
	u := privatefs.SQLiteURI(path)
	db, err := sql.Open("sqlite3", u+"?mode=rw&_busy_timeout=5000&_txlock=immediate&_synchronous=FULL")
	if err != nil {
		return nil, ErrUnavailable
	}
	db.SetMaxOpenConns(1)
	var mode string
	if db.QueryRow("PRAGMA journal_mode").Scan(&mode) != nil || mode != "delete" {
		db.Close()
		return nil, ErrUnavailable
	}
	return db, nil
}

// No persistent handles. A receiver may be stopped, backed up and restarted
// using the same API as v1. Reject a missing or replaced database on each use.
func (m *Manager) withIndex(exclusive bool, fn func(*sql.DB) error) error {
	return m.gate(exclusive, func() error { return m.useIndex(fn) })
}

// SQLite already serializes writers, but with independent opens the rollback
// journal of one enrollment can change while the next manager is validating
// file metadata or initializing its connection. Include those checks in the
// same cross-process critical section. Keep the registry gate shared so
// delivery, revocation and paging need not wait on an enrollment lock.
func (m *Manager) changeEnrollment(fn func(*sql.Tx) error) error {
	return m.gate(false, func() error {
		lock, err := privatefs.Lock(filepath.Join(m.dir, "enrollment.lock"), true)
		if err != nil {
			return ErrUnavailable
		}
		defer lock.Close()
		return m.useIndex(func(db *sql.DB) error { return transact(db, fn) })
	})
}

// useIndex requires the registry gate. Callers close each handle before
// releasing their locks, including the enrollment lock when applicable.
func (m *Manager) useIndex(fn func(*sql.DB) error) error {
	data, err := m.readFile("registry.json", 512)
	if err != nil || !bytes.Equal(data, m.marker()) {
		return ErrUnavailable
	}
	db, err := openDB(filepath.Join(m.dir, indexName))
	if err != nil {
		return err
	}
	defer db.Close()
	source, err := m.checkMetadata(db)
	if err != nil || source != "" {
		return ErrUnavailable
	}
	return fn(db)
}

func transact(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if tx.Commit() != nil {
		return ErrUnavailable
	}
	return nil
}

func expiry(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func grantArgs(hash string, g pending) []any {
	body, _ := json.Marshal(g)
	return []any{hash, g.Workspace, g.Alias, expiry(g.ExpiresAt), body}
}

func deviceArgs(d enrolled) []any {
	body, _ := json.Marshal(d)
	return []any{d.ID, d.Workspace, d.Alias, d.Revoked, body}
}

type scanner interface{ Scan(...any) error }

func readGrant(row scanner) (string, pending, error) {
	var hash, workspace, alias, expires string
	var body []byte
	var g pending
	if err := row.Scan(&hash, &workspace, &alias, &expires, &body); err != nil {
		return "", g, err
	}
	if json.Unmarshal(body, &g) != nil || !validGrant(hash, g) || workspace != g.Workspace ||
		alias != g.Alias || expiry(g.ExpiresAt) != expires {
		return "", g, ErrUnavailable
	}
	canonical, err := json.Marshal(g)
	if err != nil || !bytes.Equal(canonical, body) {
		return "", g, ErrUnavailable
	}
	return hash, g, nil
}

func readDevice(row scanner) (enrolled, []byte, error) {
	var id, workspace, alias string
	var revoked bool
	var body []byte
	var d enrolled
	if err := row.Scan(&id, &workspace, &alias, &revoked, &body); err != nil {
		return d, nil, err
	}
	if json.Unmarshal(body, &d) != nil || !validDevice(id, d) || workspace != d.Workspace ||
		alias != d.Alias || revoked != d.Revoked {
		return d, nil, ErrUnavailable
	}
	canonical, err := json.Marshal(d)
	if err != nil || !bytes.Equal(canonical, body) {
		return d, nil, ErrUnavailable
	}
	return d, body, nil
}

func (m *Manager) grantIndexed(workspace string, spec Spec) (Grant, error) {
	var out Grant
	err := m.changeEnrollment(func(tx *sql.Tx) error {
		var exists bool
		if tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM devices WHERE workspace=? AND alias=? AND revoked=0)`, workspace, spec.Alias).Scan(&exists) != nil {
			return ErrUnavailable
		}
		if exists {
			return ErrConflict
		}
		now := m.now()
		if _, err := tx.Exec(`DELETE FROM grants WHERE expires<=? OR (workspace=? AND alias=?)`, expiry(now), workspace, spec.Alias); err != nil {
			return ErrUnavailable
		}
		grant, record := newGrant(workspace, spec, now)
		if _, err := tx.Exec(insertGrant, grantArgs(digest([]byte(grant.Token)), record)...); err != nil {
			return ErrUnavailable
		}
		out = grant
		return nil
	})
	if err != nil {
		return Grant{}, err
	}
	return out, nil
}

func (m *Manager) redeemIndexed(hash string, issue func(pending) (enrolled, error)) error {
	return m.changeEnrollment(func(tx *sql.Tx) error {
		_, g, err := readGrant(tx.QueryRow(selectGrant+" WHERE token_hash=?", hash))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDenied
		}
		if err != nil {
			return ErrUnavailable
		}
		d, err := issue(g)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM grants WHERE token_hash=?", hash); err != nil {
			return ErrUnavailable
		}
		if _, err := tx.Exec(insertDevice, deviceArgs(d)...); err != nil {
			return ErrUnavailable
		}
		return nil
	})
}

type deviceStore interface {
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

func changeRow(store deviceStore, id string, missing error, fn func(*enrolled) error) error {
	d, before, err := readDevice(store.QueryRow(selectDevice+" WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return missing
	}
	if err != nil {
		return ErrUnavailable
	}
	if err := fn(&d); err != nil {
		return err
	}
	after, err := json.Marshal(d)
	if err != nil || !validDevice(id, d) {
		return ErrUnavailable
	}
	if bytes.Equal(after, before) {
		return nil
	}
	result, err := store.Exec(`UPDATE devices SET revoked=?,body=? WHERE id=? AND workspace=? AND alias=? AND body=?`,
		d.Revoked, after, id, d.Workspace, d.Alias, before)
	if err != nil {
		return ErrUnavailable
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return ErrUnavailable
	}
	return nil
}

func (m *Manager) changeIndexedDevice(id string, missing error, fn func(*enrolled) error) error {
	return m.withIndex(false, func(db *sql.DB) error {
		// The delivery callback can be slow. Hold one of 256 advisory lock
		// stripes, never a SQLite write transaction, across that callback.
		// A concurrent revoke in another process must take the same stripe.
		return m.fileLock("device-"+id[:2]+".lock", true, func() error {
			return changeRow(db, id, missing, fn)
		})
	})
}

func (m *Manager) indexedPage(workspace, afterAlias, afterID string, limit int) ([]Device, bool, error) {
	list := []Device{}
	more := false
	err := m.withIndex(false, func(db *sql.DB) error {
		bound := limit + 1
		if limit == 0 {
			bound = -1
		}
		rows, err := db.Query(selectDevice+` WHERE workspace=? AND (alias,id)>(?,?) ORDER BY alias,id LIMIT ?`,
			workspace, afterAlias, afterID, bound)
		if err != nil {
			return ErrUnavailable
		}
		defer rows.Close()
		for rows.Next() {
			d, _, err := readDevice(rows)
			if err != nil {
				return ErrUnavailable
			}
			if len(list) == limit && limit > 0 {
				more = true
				break
			}
			list = append(list, d.Device)
		}
		if rows.Err() != nil {
			return ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return list, more, nil
}

func (m *Manager) pairIndexed(workspace string, connect pairing) error {
	return m.withIndex(true, func(db *sql.DB) error {
		var occupied bool
		if db.QueryRow(`SELECT EXISTS(SELECT 1 FROM devices WHERE workspace=?) OR
			EXISTS(SELECT 1 FROM grants WHERE workspace=?)`, workspace, workspace).Scan(&occupied) != nil {
			return ErrUnavailable
		}
		rows, err := db.Query(selectDevice+" WHERE workspace=? AND revoked=1 ORDER BY id", workspace)
		if err != nil {
			return ErrUnavailable
		}
		defer rows.Close()
		var revoked []string
		for rows.Next() {
			d, _, err := readDevice(rows)
			if err != nil {
				return ErrUnavailable
			}
			revoked = append(revoked, d.ID)
		}
		if rows.Err() != nil {
			return ErrUnavailable
		}
		deny, err := m.pairWorkspace(workspace, occupied, revoked, connect)
		if err != nil || len(deny) == 0 {
			return err
		}
		return transact(db, func(tx *sql.Tx) error {
			for _, id := range deny {
				if err := changeRow(tx, id, nil, func(d *enrolled) error {
					if d.Workspace == workspace {
						d.Revoked = true
						d.Pending = ""
					}
					return nil
				}); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
