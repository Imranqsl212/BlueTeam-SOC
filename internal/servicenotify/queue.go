package servicenotify

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

const (
	maxPending      = 256
	maxHistory      = 512
	historyLifetime = 30 * 24 * time.Hour
)

const schema = `
CREATE TABLE IF NOT EXISTS service_notify_routes(
 w TEXT NOT NULL,sid TEXT NOT NULL,receiver TEXT NOT NULL,binding TEXT NOT NULL,
 minimum TEXT NOT NULL CHECK(minimum IN ('low','medium','high')),
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 PRIMARY KEY(w,sid,receiver), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_notify_outbox(
 seq INTEGER PRIMARY KEY,w TEXT NOT NULL,sid TEXT NOT NULL,id TEXT NOT NULL,receiver TEXT NOT NULL,
 binding TEXT NOT NULL,kind TEXT NOT NULL CHECK(kind IN ('incident','recovery','test')),
 case_id TEXT NOT NULL,rule TEXT NOT NULL,route TEXT NOT NULL,severity TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('queued','sending','retrying','accepted','failed')),
 attempts INTEGER NOT NULL DEFAULT 0,reason TEXT NOT NULL DEFAULT '',lease TEXT NOT NULL DEFAULT '',
 created_ns INTEGER NOT NULL,next_ns INTEGER NOT NULL,accepted_ns INTEGER NOT NULL DEFAULT 0,
 ack_ns INTEGER NOT NULL DEFAULT 0,ack_by TEXT NOT NULL DEFAULT '',
 UNIQUE(w,sid,id), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE INDEX IF NOT EXISTS service_notify_history ON service_notify_outbox(w,sid,seq);
CREATE INDEX IF NOT EXISTS service_notify_due ON service_notify_outbox(binding,next_ns,seq)
 WHERE status IN ('queued','sending','retrying');
CREATE INDEX IF NOT EXISTS service_notify_case ON service_notify_outbox(w,sid,receiver,binding,case_id,seq);
CREATE TABLE IF NOT EXISTS service_notify_retries(
 w TEXT NOT NULL,sid TEXT NOT NULL,id TEXT NOT NULL,
 retry_count INTEGER NOT NULL CHECK(retry_count BETWEEN 1 AND 3),
 base_attempts INTEGER NOT NULL CHECK(base_attempts>0),requested_ns INTEGER NOT NULL,
 PRIMARY KEY(w,sid,id), FOREIGN KEY(w,sid,id) REFERENCES service_notify_outbox(w,sid,id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS service_notify_recovery(
 w TEXT NOT NULL,sid TEXT NOT NULL,id TEXT NOT NULL,
 proof TEXT NOT NULL CHECK(length(proof)=64),
 PRIMARY KEY(w,sid,id), FOREIGN KEY(w,sid,id) REFERENCES service_notify_outbox(w,sid,id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS service_notify_stats(
 w TEXT NOT NULL,sid TEXT NOT NULL,dropped INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(w,sid), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);`

var (
	ErrInvalid   = errors.New("invalid service notification or local receiver")
	ErrFull      = errors.New("notification queue is full")
	ErrConflict  = errors.New("notification does not match its current delivery state")
	hexID        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	caseID       = regexp.MustCompile(`^case-[0-9a-f]{24}$`)
	actorPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// Install is run with the existing service schema in a caller-owned transaction.
func Install(tx *sql.Tx) error {
	_, err := tx.Exec(schema)
	return err
}

func scope(w, sid string) bool { return serviceid.Workspace(w) && serviceid.Valid(sid) }
func level(severity string) int {
	switch severity {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	}
	return 0
}

func fingerprint(parts ...string) string {
	body, _ := json.Marshal(parts)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Persist only a binding digest. A reused receiver ID on another port must not
// silently receive a previous recipient's pending messages.
func (t Target) binding() string {
	body, _ := json.Marshal(t)
	return fingerprint("binding/1", string(body))
}

func validate(targets []Target) error {
	if len(targets) > 64 {
		return ErrInvalid
	}
	seen := map[[3]string]bool{}
	for _, t := range targets {
		key := [3]string{t.Workspace, t.Service, t.ID}
		if !scope(t.Workspace, t.Service) || !serviceid.Valid(t.ID) || t.Channel != "webhook" ||
			t.Port < 1024 || t.Port > 65535 || seen[key] {
			return ErrInvalid
		}
		seen[key] = true
	}
	return nil
}

func find(targets []Target, w, sid, id string) (Target, error) {
	if err := validate(targets); err != nil {
		return Target{}, err
	}
	for _, t := range targets {
		if t.Workspace == w && t.Service == sid && t.ID == id {
			return t, nil
		}
	}
	return Target{}, ErrInvalid
}

func (m Message) valid() bool {
	if (m.Rule == availabilityRule || m.Rule == fileRule) && (m.Route != "" || m.Kind == "incident" && m.Severity != "medium" ||
		m.Kind == "recovery" && m.Severity != "low") {
		return false
	}
	return hexID.MatchString(m.Key) && caseID.MatchString(m.CaseID) &&
		(m.Kind == "incident" || m.Kind == "recovery") && level(m.Severity) > 0 &&
		summaries[m.Rule] != "" && (m.Route == "" || serviceinput.ValidRoute(m.Route))
}

// Configure changes a recipient selected by its operator-provided ID.
// Disabling pauses pending deliveries. An already claimed POST may complete.
func Configure(tx *sql.Tx, targets []Target, w, sid, receiver, minSeverity string, enabled bool) error {
	t, err := find(targets, w, sid, receiver)
	if err != nil || level(minSeverity) == 0 {
		return ErrInvalid
	}
	_, err = tx.Exec(`INSERT INTO service_notify_routes(w,sid,receiver,binding,minimum,enabled)
        VALUES(?,?,?,?,?,?) ON CONFLICT(w,sid,receiver) DO UPDATE
        SET binding=excluded.binding,minimum=excluded.minimum,enabled=excluded.enabled`,
		w, sid, receiver, t.binding(), minSeverity, enabled)
	return err
}

func routes(tx *sql.Tx, targets []Target, w, sid string) ([]Route, error) {
	if !scope(w, sid) || validate(targets) != nil {
		return nil, ErrInvalid
	}
	out := make([]Route, 0)
	for _, t := range targets {
		if t.Workspace != w || t.Service != sid {
			continue
		}
		r, err := readRoute(tx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Route) int { return strings.Compare(a.Receiver, b.Receiver) })
	return out, nil
}

// Enqueue uses the incident transaction. Delivery failure never rolls back a
// committed case. Capacity exhaustion is durable and visible in Status.
func Enqueue(tx *sql.Tx, targets []Target, w, sid string, m Message) error {
	if !m.valid() {
		return ErrInvalid
	}
	rr, err := routes(tx, targets, w, sid)
	if err != nil {
		return err
	}
	for _, r := range rr {
		t, err := find(targets, w, sid, r.Receiver)
		if err != nil {
			return err
		}
		match, err := matchesRoute(tx, t, r, m.Kind, m.Severity, m.CaseID)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		if _, err = enqueue(tx, t, m); err != nil {
			return err
		}
	}
	return nil
}

// Test queues a distinct, explicitly requested, content-free channel check.
// It does not enable or change a notification route.
func Test(tx *sql.Tx, targets []Target, w, sid, receiver string) (string, error) {
	t, err := find(targets, w, sid, receiver)
	if err != nil {
		return "", err
	}
	return enqueue(tx, t, Message{Key: fingerprint(rand.Text()), Kind: "test", Severity: "low"})
}

func enqueue(tx *sql.Tx, t Target, m Message) (string, error) {
	w, sid := t.Workspace, t.Service
	id := fingerprint("delivery/1", w, sid, t.ID, m.CaseID, m.Kind, m.Key)
	var same bool
	err := tx.QueryRow(`SELECT binding=? AND rule=? AND route=? AND severity=?
        FROM service_notify_outbox WHERE w=? AND sid=? AND id=?`,
		t.binding(), m.Rule, m.Route, m.Severity, w, sid, id).Scan(&same)
	if err == nil {
		if !same {
			return "", ErrConflict
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var count int
	if err = tx.QueryRow(`SELECT count(*) FROM service_notify_outbox WHERE w=? AND sid=?
        AND status IN ('queued','sending','retrying')`, w, sid).Scan(&count); err != nil {
		return "", err
	}
	if count >= maxPending {
		if m.Kind == "test" {
			return "", ErrFull
		}
		_, err = tx.Exec(`INSERT INTO service_notify_stats(w,sid,dropped) VALUES(?,?,1)
            ON CONFLICT(w,sid) DO UPDATE SET dropped=dropped+1`, w, sid)
		return "", err
	}
	now := time.Now().UnixNano()
	_, err = tx.Exec(`INSERT INTO service_notify_outbox
        (w,sid,id,receiver,binding,kind,case_id,rule,route,severity,status,created_ns,next_ns)
        VALUES(?,?,?,?,?,?,?,?,?,?,'queued',?,?)`,
		w, sid, id, t.ID, t.binding(), m.Kind, m.CaseID, m.Rule, m.Route, m.Severity, now, now)
	return id, err
}
