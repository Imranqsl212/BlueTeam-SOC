package app

import (
	"bluesoc/internal/privatefs"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bluesoc/internal/model"
	"github.com/mattn/go-sqlite3"
)

// Backup writes a complete, unsanitized snapshot. Callers must protect the
// output as they would the original evidence database.
func (s *Store) Backup(ctx context.Context, dest string) error {
	return snapshotFile(ctx, s.DB, dest)
}

// Restore accepts trusted local SQLite backups. Open the source read-only
// without running migrations. Any migration runs on the staged copy only.
func Restore(ctx context.Context, src, dest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("expected a local SQLite backup file")
	}
	db, err := sql.Open("sqlite3", privatefs.SQLiteURI(p)+"?mode=ro&_busy_timeout=4000")
	if err != nil {
		return err
	}
	defer db.Close()
	return snapshotFile(ctx, db, dest)
}

func unusedPath(dest string) error {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if suffix != "" && strings.HasSuffix(dest, suffix) {
			return errors.New("choose a filename outside the SQLite journal namespace")
		}
		if _, err := os.Lstat(dest + suffix); err == nil {
			return fmt.Errorf("destination or SQLite sidecar already exists: %w", os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func snapshotFile(ctx context.Context, src *sql.DB, dest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(dest) == "" {
		return errors.New("provide a new destination file")
	}
	path, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err = unusedPath(path); err != nil {
		return err
	}
	parent := filepath.Dir(path)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	// Reserve both names with explicit ownership at creation. Windows can
	// otherwise assign the token's default group to a SQLite-created file,
	// which a subsequent private-home launch must refuse.
	dir := filepath.Join(parent, ".bluesoc-snapshot-"+rand.Text())
	if err := privatefs.Mkdir(dir); err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "stage.db")
	stage, err := privatefs.OpenNew(tmp)
	if err != nil {
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	if err = copyPages(ctx, src, tmp); err != nil {
		return fmt.Errorf("SQLite snapshot: %w", err)
	}
	if err = verifySnapshot(ctx, tmp); err != nil {
		return fmt.Errorf("snapshot verification: %w", err)
	}
	if err = os.Chmod(tmp, 0600); err != nil {
		return err
	}
	file, err := os.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err = unusedPath(path); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A hard link publishes a fully closed file in one operation. Unlike rename,
	// it fails if another writer has claimed the destination after our check.
	return os.Link(tmp, path)
}

func copyPages(ctx context.Context, src *sql.DB, path string) error {
	db, err := sql.Open("sqlite3", privatefs.SQLiteURI(path))
	if err != nil {
		return err
	}
	defer db.Close()
	source, err := src.Conn(ctx)
	if err != nil {
		return err
	}
	defer source.Close()
	dest, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer dest.Close()
	// Use SQLite's online backup API to include committed data still in the WAL.
	// Step in chunks, stop on a busy/no-progress snapshot and allow cancellation.
	err = source.Raw(func(reader any) error {
		return dest.Raw(func(writer any) error {
			b, err := writer.(*sqlite3.SQLiteConn).Backup("main", reader.(*sqlite3.SQLiteConn), "main")
			if err != nil {
				return err
			}
			prior := -1
			for {
				if err = ctx.Err(); err != nil {
					break
				}
				var done bool
				done, err = b.Step(256)
				if err != nil || done {
					break
				}
				left := b.Remaining()
				if left == 0 || (prior >= 0 && left >= prior) {
					err = errors.New("source busy or changed during backup, retry when idle")
					break
				}
				prior = left
			}
			return errors.Join(err, b.Finish())
		})
	})
	if err != nil {
		return err
	}
	var v int
	if err = dest.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v != 1 && v != 2 && v != 3 {
		return fmt.Errorf("unsupported backup schema %d", v)
	}
	// Do not publish a file which requires a separate journal to reopen.
	var mode string
	if err = dest.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return errors.New("failed to make snapshot self-contained")
	}
	return nil
}

func verifySnapshot(ctx context.Context, path string) error {
	db, err := Open(path, Seed{}, false)
	if err != nil {
		return err
	}
	defer db.DB.Close()
	var result string
	if err = db.DB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	// Referencing every required table also rejects unrelated versioned SQLite
	// files and incomplete migrations that pass SQLite's own page checks.
	var invalid bool
	err = db.DB.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM pragma_foreign_key_check
 UNION ALL SELECT 1 FROM audit WHERE actor IS NULL OR action IS NULL
 UNION ALL SELECT 1 FROM spaces WHERE NOT json_valid(summary)
 UNION ALL SELECT 1 FROM incidents WHERE NOT json_valid(data)
 UNION ALL SELECT 1 FROM history WHERE NOT json_valid(data)
 UNION ALL SELECT 1 FROM revisions WHERE rule IS NULL
 UNION ALL SELECT 1 FROM runs WHERE NOT json_valid(data)
 UNION ALL SELECT 1 FROM tests WHERE NOT json_valid(data) OR NOT json_valid(events)
 UNION ALL SELECT 1 FROM saved WHERE NOT json_valid(query)
 UNION ALL SELECT 1 FROM assistance WHERE NOT json_valid(data)
 UNION ALL SELECT 1 FROM submissions WHERE NOT json_valid(data)
 )`).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return errors.New("invalid references or records in snapshot")
	}
	services, err := checkServiceSnapshot(ctx, db.DB)
	if err != nil {
		return err
	}
	projection := "''"
	if services.positions != nil {
		projection = "coalesce((SELECT i.received FROM service_events i WHERE i.w=e.w AND i.id=e.id),'')"
	}
	rows, err := db.DB.QueryContext(ctx, `SELECT e.w,s.source,e.id,e.ts,e.hash,e.data,o.raw,`+projection+`
 FROM events e JOIN spaces s USING(w) LEFT JOIN originals o USING(w,id) ORDER BY e.rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var w, source, id, ts, digest, data, raw, receipt string
		if err = rows.Scan(&w, &source, &id, &ts, &digest, &data, &raw, &receipt); err != nil {
			return err
		}
		var e model.Event
		if !json.Valid([]byte(data)) || decode(data, &e) != nil || e.ID != id || e.Workspace != w || e.Source != source || e.Hash != digest || hash(raw) != digest {
			return errors.New("event identity or original evidence digest mismatch")
		}
		if err = services.verifyEvent(e, raw, receipt); err != nil {
			return err
		}
		stamp, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil || e.TS != stamp.UTC().Format(time.RFC3339Nano) {
			return errors.New("event time mismatch")
		}
	}
	return rows.Err()
}
