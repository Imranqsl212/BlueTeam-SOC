package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/privatefs"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const Demo = "demo-third-export"

type Seed struct{ Data, A, B string }
type Store struct {
	DB             *sql.DB
	Seed           Seed
	teamDB         *sql.DB
	liveWorkspace  string
	teamPolicy     map[string]map[string]string
	model          *inference
	fleet          *Fleet
	providers      map[providerOwner]*providers
	services       serviceConfig
	serviceAuth    *access.Policy
	protectionMu   sync.Mutex
	serviceWatches serviceWatchers
	streamReceipts serviceStreamReceipts
	impactSlot     sync.Mutex
	noticeSession  string
	expiryWake     chan struct{}
	serviceDir     string
}

func uid() string          { b := make([]byte, 12); rand.Read(b); return fmt.Sprintf("%x", b) }
func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func encode(x any) string {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func decode(s string, x any) error {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	return d.Decode(x)
}
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

const migration = `
CREATE TABLE spaces(w TEXT PRIMARY KEY, source TEXT NOT NULL, a TEXT NOT NULL,b TEXT NOT NULL,summary TEXT NOT NULL);
CREATE TABLE events(w TEXT REFERENCES spaces(w),id TEXT,ts TEXT,hash TEXT,data TEXT,PRIMARY KEY(w,id));
CREATE INDEX timeline ON events(w,ts,id);
CREATE TABLE originals(w TEXT,id TEXT,raw BLOB,PRIMARY KEY(w,id),FOREIGN KEY(w,id) REFERENCES events(w,id));
CREATE TABLE incidents(w TEXT REFERENCES spaces(w),id TEXT,version INTEGER, data TEXT,PRIMARY KEY(w,id));
CREATE TABLE history(w TEXT,case_id TEXT,stamp TEXT,data TEXT);
CREATE TABLE revisions(w TEXT REFERENCES spaces(w),digest TEXT,stamp TEXT,rule TEXT,PRIMARY KEY(w,digest));
CREATE TABLE runs(w TEXT REFERENCES spaces(w),snapshot TEXT,digest TEXT,stamp TEXT,data TEXT,PRIMARY KEY(w,snapshot,digest));
CREATE TABLE tests(w TEXT REFERENCES spaces(w),id TEXT,data TEXT,events TEXT,PRIMARY KEY(w,id));
CREATE TABLE saved(w TEXT REFERENCES spaces(w),name TEXT,query TEXT,PRIMARY KEY(w,name));
PRAGMA user_version=1;`

func Open(path string, seed Seed, readOnly bool) (*Store, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := privatefs.SQLiteURI(p) + "?_foreign_keys=1&_busy_timeout=4000"
	if readOnly {
		uri += "&mode=ro"
	} else {
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			return nil, e
		}
		f.Close()
		uri += "&_txlock=immediate"
	}
	db, err := sql.Open("sqlite3", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db, Seed: seed, noticeSession: uid(), serviceDir: filepath.Dir(p), expiryWake: make(chan struct{}, 1)}
	err = s.transaction(context.Background(), func(tx *sql.Tx) error {
		var v int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
			return err
		}
		if v == 0 && !readOnly {
			if _, err := tx.Exec(migration); err != nil {
				return err
			}
			v = 1
		}
		if v == 1 && !readOnly {
			_, err := tx.Exec(`CREATE TABLE assistance(w TEXT REFERENCES spaces(w),id TEXT,data TEXT,PRIMARY KEY(w,id));
			CREATE TABLE submissions(w TEXT REFERENCES spaces(w),id TEXT,data TEXT,PRIMARY KEY(w,id));
			PRAGMA user_version=2;`)
			if err != nil {
				return err
			}
			v = 2
		}
		if v == 2 && !readOnly {
			_, err := tx.Exec(`CREATE TABLE audit(seq INTEGER PRIMARY KEY,stamp TEXT,w TEXT,actor TEXT,action TEXT);
			CREATE INDEX audit_workspace ON audit(w,seq);
			PRAGMA user_version=3;`)
			return err
		}
		if v != 3 {
			return fmt.Errorf("unsupported database schema %d", v)
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}
func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, release, err := ingesttrace.Begin(ctx, s.DB, nil, ingesttrace.LocalCheckout, ingesttrace.LocalBegin)
	if err != nil {
		return err
	}
	defer release()
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	defer ingesttrace.Start(ctx, ingesttrace.LocalCommit)()
	return tx.Commit()
}
func (s *Store) Bootstrap(ctx context.Context) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM spaces WHERE w=?", Demo).Scan(&n); err != nil || n != 0 {
			return err
		}
		sum, err := load(tx, ingest.Settings{Workspace: Demo, Source: "demo-win-01", Host: "LAB-01", User: "demo-analyst", Product: "windows"}, strings.NewReader(s.Seed.Data), s.Seed.A, s.Seed.B)
		if err == nil && (sum.Invalid+sum.Conflicts > 0 || sum.Accepted == 0) {
			return errors.New("invalid demo input")
		}
		return err
	})
}

const maxRows = 10000

func load(tx *sql.Tx, cfg ingest.Settings, input io.Reader, a, b string) (ingest.Summary, error) {
	return loadStamped(tx, cfg, input, a, b, nil)
}
func loadStamped(tx *sql.Tx, cfg ingest.Settings, input io.Reader, a, b string, stamps map[string]string) (ingest.Summary, error) {
	return loadTracked(tx, cfg, input, a, b, stamps, nil)
}

// regrouped accumulates across all devices and pages in a journal projection.
// Once a batch needs correlation the publisher must compare the whole case list.
func loadTracked(tx *sql.Tx, cfg ingest.Settings, input io.Reader, a, b string, stamps map[string]string, regrouped *bool) (ingest.Summary, error) {
	var sum ingest.Summary
	w := cfg.Workspace
	if (cfg.Source == fleetSource) != strings.HasPrefix(w, "fleet-") {
		return sum, errors.New("dedicated fleet source and workspace required")
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO spaces VALUES(?,?,?,?,?)", w, cfg.Source, a, b, "{}"); err != nil {
		return sum, err
	}
	var src string
	if err := tx.QueryRow("SELECT source,a,b FROM spaces WHERE w=?", w).Scan(&src, &a, &b); err != nil {
		return sum, err
	}
	if cfg.Source != src {
		return sum, errors.New("source differs from workspace")
	}
	for _, text := range []string{a, b} {
		if _, err := recordRule(tx, w, text); err != nil {
			return sum, err
		}
	}
	var total, size int
	if cfg.Source != fleetSource {
		if err := tx.QueryRow("SELECT count(*),coalesce(sum(length(raw)),0) FROM originals WHERE w=?", w).Scan(&total, &size); err != nil {
			return sum, err
		}
	}
	devices := map[string]fleetBatch{}
	accepted := map[string]bool{}
	stmt, err := tx.Prepare("INSERT INTO events VALUES(?,?,?,?,?) ON CONFLICT(w,id) DO NOTHING")
	if err != nil {
		return sum, err
	}
	defer stmt.Close()
	sum, err = ingest.Read(input, cfg, time.Now(), func(e model.Event, raw []byte) (string, error) {
		if stamps != nil {
			stamp, ok := stamps[e.ID]
			if !ok {
				return "", errors.New("missing journal timestamp")
			}
			// Endpoint conversion always supplies observed from the original device clock.
			e.Ingested = stamp
		}
		t, _ := time.Parse(time.RFC3339Nano, e.TS)
		stamp := t.Format(eventTimeLayout)
		result, err := stmt.Exec(w, e.ID, stamp, e.Hash, encode(e))
		if err != nil {
			return "", err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return "", err
		}
		if n == 0 {
			var orig string
			if err = tx.QueryRow("SELECT hash FROM events WHERE w=? AND id=?", w, e.ID).Scan(&orig); err != nil {
				return "", err
			}
			if orig != e.Hash {
				return "conflict", nil
			}
			return "duplicate", nil
		}
		if cfg.Source == fleetSource {
			id, _, _ := strings.Cut(e.ID, ":")
			devices[id] = devices[id].append(e, stamp, t)
		} else {
			total++
			accepted[e.ID] = true
			size += len(raw)
			if total > maxRows || size > 16<<20 {
				return "", errors.New("workspace limit exceeded (10,000 rows or 16 MiB), import rolled back")
			}
		}
		_, err = tx.Exec("INSERT INTO originals VALUES(?,?,?)", w, e.ID, raw)
		return "accepted", err
	})
	if err != nil {
		return sum, err
	}
	// A later clean batch cannot fill an earlier unrecorded gap. No raw
	// rows or line contents are stored in this conservative coverage flag.
	if cfg.Source != fleetSource && sum.Invalid+sum.Conflicts > 0 {
		if _, err = tx.Exec("INSERT INTO history SELECT ?1,'@impact-gap',?2,'{}' WHERE NOT EXISTS(SELECT 1 FROM history WHERE w=?1 AND case_id='@impact-gap')", w, now()); err != nil {
			return sum, err
		}
	}
	if cfg.Source == fleetSource && sum.Accepted == 0 {
		return sum, nil
	}
	if _, err = tx.Exec("UPDATE spaces SET summary=? WHERE w=?", encode(sum), w); err != nil {
		return sum, err
	}
	if cfg.Source == fleetSource {
		for device, batch := range devices {
			replay, err := batch.needsReplay(tx, w, a, device)
			if err != nil {
				return sum, err
			}
			if replay {
				if regrouped != nil {
					*regrouped = true
				}
				if err := correlateDevice(tx, w, a, device); err != nil {
					return sum, err
				}
			}
		}
	} else if sum.Accepted > 0 {
		err = correlateImport(tx, w, a, accepted)
	}
	return sum, err
}
func readRows[T any](tx *sql.Tx, query string, args ...any) ([]T, error) {
	return readRowsContext[T](context.Background(), tx, query, args...)
}
func readRowsContext[T any](ctx context.Context, tx *sql.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dest := []T{}
	for rows.Next() {
		var raw string
		var item T
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = decode(raw, &item); err != nil {
			return nil, err
		}
		dest = append(dest, item)
	}
	return dest, rows.Err()
}
func cases(tx *sql.Tx, w string) ([]model.Case, error) {
	return readRows[model.Case](tx, "SELECT data FROM incidents WHERE w=? ORDER BY json_extract(data,'$.start') DESC,id", w)
}
func caseByID(tx *sql.Tx, w, id string) (model.Case, error) {
	var c model.Case
	var raw string
	if err := tx.QueryRow("SELECT data FROM incidents WHERE w=? AND id=?", w, id).Scan(&raw); err != nil {
		return c, err
	}
	return c, decode(raw, &c)
}
func events(tx *sql.Tx, w string) ([]model.Event, error) {
	return readRows[model.Event](tx, "SELECT data FROM events WHERE w=? ORDER BY ts,id", w)
}
func evidence(tx *sql.Tx, c model.Case) ([]model.Event, error) {
	return readRows[model.Event](tx, `SELECT data FROM events WHERE w=? AND id IN (SELECT value FROM json_each(?)) ORDER BY ts,id`, c.Workspace, encode(c.EventIDs))
}
func correlate(tx *sql.Tx, w, text string) error {
	return correlateImport(tx, w, text, nil)
}

// Record each accepted batch once. The Sigma predicate is per event. Grouping
// still uses the complete ordered evidence so late arrivals repair the case.
// Rule promotion passes nil to evaluate and retain the entire new revision.
func correlateImport(tx *sql.Tx, w, text string, accepted map[string]bool) error {
	f, err := latestFileRule(tx, w)
	if err != nil {
		return err
	}
	var ev []model.Event
	if f.Through == 0 {
		ev, err = events(tx, w)
	} else {
		if f.Active != hash(text) {
			return errors.New("file rule and committed boundary differ")
		}
		// A reader produces one normalized row per physical line. Keep late
		// events in the revision active at receipt even if event times overlap.
		ev, err = readRows[model.Event](tx, `SELECT data FROM events WHERE w=?
		 AND CAST(substr(json_extract(data,'$.locator'),6) AS INTEGER)>? ORDER BY ts,id`, w, f.Through)
	}
	if err != nil {
		return err
	}
	r, err := detect.Parse(text)
	if err != nil {
		return err
	}
	batch := ev
	if accepted != nil && (f.Through != 0 || len(accepted) != len(ev)) {
		batch = make([]model.Event, 0, len(accepted))
		for _, e := range ev {
			if accepted[e.ID] {
				batch = append(batch, e)
			}
		}
		if len(batch) != len(accepted) {
			return errors.New("accepted batch differs from stored evidence")
		}
	}
	run := evaluate(r, batch)
	if err = recordRun(tx, w, run); err != nil {
		return err
	}
	alerts := []model.Alert{}
	var digest string
	if strings.HasPrefix(w, "stream-") {
		digest = r.Digest
	}
	for _, e := range ev {
		tr, ok := run.Traces[e.ID]
		if !ok {
			tr = r.Eval(e)
		}
		if tr.Match {
			alerts = append(alerts, model.Alert{ID: hash(encode([]string{w, e.ID, r.Digest})), EventID: e.ID, RuleID: r.ID, Revision: "A", RuleDigest: digest, Reason: tr.Reason})
		}
	}
	return groupSince(tx, w, ev, alerts, f.Through, "")
}

// Only a complete device replay can withdraw cases. A file revision covers
// just its own interval and cannot invalidate a preceding assignment.
func groupSince(tx *sql.Tx, w string, ev []model.Event, alerts []model.Alert, through int, device string) error {
	var prior []model.Case
	var err error
	if device == "" {
		prior, err = cases(tx, w)
	} else {
		prior, err = readRows[model.Case](tx, `SELECT data FROM incidents WHERE w=? AND id IN (
			SELECT case_id FROM fleet_case_risk WHERE w=? AND device=?
		) ORDER BY id`, w, w, device)
	}
	if err != nil {
		return err
	}
	last := map[string]model.Case{}
	for _, c := range prior {
		last[c.ID] = c
	}
	minutes, err := window(tx, w)
	if err != nil {
		return err
	}
	grouped, err := investigate.GroupMinutes(ev, alerts, minutes)
	if err != nil {
		return err
	}
	var changed []model.Case
	for _, c := range grouped {
		// A rollback may reuse the same digest and the same UTC bucket.
		// It still starts a separate case from the earlier assignment.
		if through > 0 {
			c.ID = "case-" + hash(encode([]any{c.ID, through}))[:32]
		}
		if old, ok := last[c.ID]; ok {
			delete(last, c.ID)
			c.Notes, c.Owner, c.Disposition = old.Notes, old.Owner, old.Disposition
			c.Version = old.Version
			if encode(c) == encode(old) {
				continue
			}
			// A genuinely new match can reuse the bucket ID. Retain the
			// withdrawn evidence in the local handoff before replacing it.
			if old.Superseded {
				if _, err := tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, "@superseded:"+c.ID, now(), encode(old)); err != nil {
					return err
				}
			}
			c.Version++
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO incidents VALUES(?,?,?,?)", w, c.ID, c.Version, encode(c)); err != nil {
			return err
		}
		changed = append(changed, c)
	}
	if device != "" {
		if err := reconcileFleetCases(tx, w, prior, last, alerts); err != nil {
			return err
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return runAutomation(tx, w, changed)
}

// Retain the last evidence and disposition for replay, including in Team's
// published set. Only the evidence revision changes, never an analyst decision.
func reconcileFleetCases(tx *sql.Tx, w string, prior []model.Case, missing map[string]model.Case, alerts []model.Alert) error {
	if len(prior) == 0 {
		return nil
	}
	current := make(map[string]bool, len(alerts))
	for _, a := range alerts {
		current[a.ID] = true
	}
	var removed []string
	for _, old := range prior {
		if old.Superseded {
			continue
		}
		start := len(removed)
		for _, a := range old.Alerts {
			if !current[a.ID] {
				removed = append(removed, a.ID)
			}
		}
		if _, absent := missing[old.ID]; absent {
			old.Superseded = true
			old.Version++
			if _, err := tx.Exec("UPDATE incidents SET version=?,data=? WHERE w=? AND id=?", old.Version, encode(old), w, old.ID); err != nil {
				return err
			}
		} else if len(removed) > start {
			// The group still has other matches. Keep its prior evidence
			// available even though the current case remains active.
			old.Superseded = true
			if _, err := tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, "@superseded:"+old.ID, now(), encode(old)); err != nil {
				return err
			}
		}
	}
	if len(removed) == 0 {
		return nil
	}
	// Attach withdrawals to the last event in this workspace batch. A
	// catch-up page can replay several devices at the same cursor.
	var id string
	if err := tx.QueryRow("SELECT id FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1", w).Scan(&id); err != nil {
		return err
	}
	key := "@withdrawn:" + id
	var raw string
	err := tx.QueryRow(`SELECT data FROM history WHERE w=? AND case_id GLOB '@withdrawn:*' AND case_id=?`, w, key).Scan(&raw)
	if err == nil {
		var previous []string
		if err := decode(raw, &previous); err != nil {
			return err
		}
		removed = append(removed, previous...)
		slices.Sort(removed)
		_, err = tx.Exec("UPDATE history SET data=? WHERE w=? AND case_id=?", encode(slices.Compact(removed)), w, key)
		return err
	}
	if err != sql.ErrNoRows {
		return err
	}
	slices.Sort(removed)
	_, err = tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, key, now(), encode(removed))
	return err
}
