//go:build cgo

package servicenotify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	_ "github.com/mattn/go-sqlite3"
)

const (
	ws         = "svc-one"
	sid        = "shop"
	receiverID = "oncall"
)

func fixture(port int) []Target {
	return []Target{
		{Workspace: ws, Service: sid, ID: receiverID, Channel: "webhook", Port: port},
		{Workspace: "svc-two", Service: sid, ID: receiverID, Channel: "webhook", Port: port},
		{Workspace: ws, Service: "second", ID: receiverID, Channel: "webhook", Port: port},
	}
}
func incident(i int) Message {
	return Message{Key: fmt.Sprintf("%064x", i), CaseID: fmt.Sprintf("case-%024x", i),
		Kind: "incident", Rule: "auth_denials", Route: "/api/login", Severity: "high"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", privatefs.SQLiteURI(path)+"?_foreign_keys=1&_txlock=immediate&_busy_timeout=2000")
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	transaction(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS services(w TEXT,sid TEXT,PRIMARY KEY(w,sid));
        CREATE TABLE IF NOT EXISTS incidents(w TEXT,id TEXT,data TEXT,PRIMARY KEY(w,id));
        CREATE TABLE IF NOT EXISTS service_cases(w TEXT,sid TEXT,id TEXT,rule TEXT,route TEXT,info TEXT,PRIMARY KEY(w,id));
        INSERT OR IGNORE INTO services(w,sid) VALUES('svc-one','shop'),('svc-two','shop'),('svc-one','second')`)
		must(t, err)
		must(t, Install(tx))
	})
	return db
}

func fresh(t *testing.T) *sql.DB {
	t.Helper()
	return database(t, filepath.Join(t.TempDir(), "outbox.db"))
}

func transaction(t *testing.T, db *sql.DB, fn func(*sql.Tx)) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)
	defer tx.Rollback()
	fn(tx)
	must(t, tx.Commit())
}

func snapshot(t *testing.T, db *sql.DB, targets []Target) Snapshot {
	t.Helper()
	var got Snapshot
	transaction(t, db, func(tx *sql.Tx) {
		var err error
		got, err = Status(tx, targets, ws, sid)
		must(t, err)
	})
	return got
}

func enable(t *testing.T, db *sql.DB, targets []Target, msgs ...Message) {
	t.Helper()
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", true))
		for _, m := range msgs {
			must(t, Enqueue(tx, targets, ws, sid, m))
		}
	})
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func stub(t *testing.T, d *worker, fn func(receipt) int) {
	t.Helper()
	d.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Scheme != "http" || r.URL.Hostname() != "127.0.0.1" || r.URL.Path != "/notify" ||
			r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || len(r.Header) != 2 {
			t.Fatal("unexpected delivery contract")
		}
		var body receipt
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		must(t, decoder.Decode(&body))
		if r.Header.Get("Idempotency-Key") != body.DeliveryID || body.Workspace != ws || body.Service != sid || body.Receiver != receiverID ||
			body.Version != 1 || body.Summary == "" || body.CreatedAt == "" {
			t.Fatal(body)
		}
		return &http.Response{StatusCode: fn(body), Body: io.NopCloser(strings.NewReader("synthetic response body")),
			Header: http.Header{"Location": []string{"http://127.0.0.1:1/unused"}}}, nil
	})
}

func step(t *testing.T, d *worker, want bool) {
	t.Helper()
	sent, err := d.step(t.Context())
	must(t, err)
	if sent != want {
		t.Fatalf("delivery step %v, want %v", sent, want)
	}
}

func TestIncidentTransactionScopesThresholdAndDeduplication(t *testing.T) {
	db, targets := fresh(t), fixture(17000)
	msg := incident(1)
	initial := snapshot(t, db, targets)
	if len(initial.Routes) != 1 || initial.Routes[0].Enabled || len(initial.Deliveries) != 0 {
		t.Fatal(initial)
	}
	tx, err := db.Begin()
	must(t, err)
	must(t, Configure(tx, targets, ws, sid, receiverID, "medium", true))
	must(t, Enqueue(tx, targets, ws, sid, msg))
	must(t, tx.Rollback())
	if got := snapshot(t, db, targets); got.Pending != 0 || got.Routes[0].Enabled {
		t.Fatal("rollback escaped", got)
	}
	low := incident(2)
	low.Severity = "low"
	enable(t, db, targets, msg, msg, low)
	got := snapshot(t, db, targets)
	if got.Pending != 1 || len(got.Deliveries) != 1 || got.Deliveries[0].CaseID != msg.CaseID {
		t.Fatal(got)
	}
	id := got.Deliveries[0].ID
	transaction(t, db, func(tx *sql.Tx) {
		for _, scope := range [][2]string{{"svc-two", sid}, {ws, "second"}} {
			other, err := Status(tx, targets, scope[0], scope[1])
			must(t, err)
			if other.Pending != 0 || len(other.Deliveries) != 0 || other.Routes[0].Enabled {
				t.Fatal("crossed scope", other)
			}
			if err = Acknowledge(tx, scope[0], scope[1], id, "reader"); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
		}
		if err := Acknowledge(tx, ws, sid, id, "reader"); !errors.Is(err, ErrConflict) {
			t.Fatal("premature read mark", err)
		}
		msg.Route = "/api/orders"
		if err := Enqueue(tx, targets, ws, sid, msg); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	})
}

func TestChannelCheckDoesNotEnableRoute(t *testing.T) {
	db, targets := fresh(t), fixture(17001)
	var id string
	transaction(t, db, func(tx *sql.Tx) {
		var err error
		id, err = Test(tx, targets, ws, sid, receiverID)
		must(t, err)
		must(t, Enqueue(tx, targets, ws, sid, incident(1)))
	})
	d := newWorker(db, targets)
	stub(t, d, func(m receipt) int {
		if m.Kind != "test" || m.CaseID != "" || m.Severity != "low" {
			t.Fatal(m)
		}
		return 204
	})
	step(t, d, true)
	got := snapshot(t, db, targets)
	if got.Pending != 0 || got.Routes[0].Enabled || len(got.Deliveries) != 1 || got.Deliveries[0].ID != id ||
		got.Deliveries[0].Status != "accepted" || got.Deliveries[0].AcknowledgedAt != "" {
		t.Fatal(got)
	}
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Acknowledge(tx, ws, sid, id, "on-duty"))
		must(t, Acknowledge(tx, ws, sid, id, "on-duty"))
		if err := Acknowledge(tx, ws, sid, id, "another"); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		if err := Acknowledge(tx, "svc-two", sid, id, "on-duty"); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	})
	after := snapshot(t, db, targets).Deliveries[0]
	if after.AcknowledgedAt == "" || after.AcknowledgedBy != "on-duty" || after.AcceptedAt == "" {
		t.Fatal(after)
	}
}

func TestRetryBackoffRecoveryAndNoConnectionHeldOverHTTP(t *testing.T) {
	db, targets := fresh(t), fixture(17002)
	msg := incident(1)
	recovered := msg
	recovered.Kind = "recovery"
	recovered.Severity = "low"
	enable(t, db, targets, msg, recovered)
	d := newWorker(db, targets)
	now := time.Now()
	d.clock = func() time.Time { return now }
	var calls []string
	stub(t, d, func(m receipt) int {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		// The SQL pool only has one connection.
		must(t, db.PingContext(ctx))
		calls = append(calls, m.Kind)
		if len(calls) == 1 {
			return 503
		}
		return 202
	})
	step(t, d, true)
	got := snapshot(t, db, targets)
	if got.Pending != 2 || got.Deliveries[1].Status != "retrying" || got.Deliveries[1].Reason != "receiver_busy" ||
		got.Deliveries[1].NextAt != stamp(now.Add(time.Second).UnixNano()) {
		t.Fatal(got)
	}
	step(t, d, false)
	now = now.Add(time.Second)
	step(t, d, true)
	step(t, d, true)
	step(t, d, false)
	got = snapshot(t, db, targets)
	if !slices.Equal(calls, []string{"incident", "incident", "recovery"}) || got.Pending != 0 ||
		got.Deliveries[0].Status != "accepted" || got.Deliveries[1].Attempts != 2 {
		t.Fatal(got, calls)
	}
}

func TestChangedTargetAndPausedRouteCannotStealWork(t *testing.T) {
	db, targets := fresh(t), fixture(17003)
	enable(t, db, targets, incident(3))
	changed := fixture(17004)
	enable(t, db, changed)
	d := newWorker(db, changed)
	stub(t, d, func(receipt) int { t.Fatal("rebound receiver got old work"); return 500 })
	step(t, d, false)
	if got := snapshot(t, db, changed); got.Deliveries[0].Reason != "receiver_unavailable" {
		t.Fatal(got)
	}
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "medium", false))
	})
	d = newWorker(db, targets)
	stub(t, d, func(receipt) int { return 200 })
	step(t, d, false)
	if got := snapshot(t, db, targets); got.Deliveries[0].Reason != "paused" {
		t.Fatal(got)
	}
	enable(t, db, targets)
	step(t, d, true)
}

// Reusing the same case ID and recipient ID in other workspaces and
// services must neither share acknowledgements nor delay healthy routes.
func TestReceiverOutageIsScopedToItsWorkspaceAndService(t *testing.T) {
	db, targets := fresh(t), fixture(17020)
	byPort := map[string]Target{}
	opened := incident(1)
	recovery := opened
	recovery.Kind, recovery.Severity = "recovery", "low"
	for i := range targets {
		targets[i].Port += i
		r := targets[i]
		byPort[fmt.Sprint(r.Port)] = r
		transaction(t, db, func(tx *sql.Tx) {
			must(t, Configure(tx, targets, r.Workspace, r.Service, r.ID, "high", true))
			for _, m := range []Message{opened, recovery} {
				must(t, Enqueue(tx, targets, r.Workspace, r.Service, m))
			}
		})
	}
	d := newWorker(db, targets)
	now := time.Now()
	d.clock = func() time.Time { return now }
	calls := map[Target][]string{}
	d.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		var row receipt
		must(t, json.NewDecoder(r.Body).Decode(&row))
		dest, ok := byPort[r.URL.Port()]
		if !ok || row.Workspace != dest.Workspace || row.Service != dest.Service || row.Receiver != dest.ID {
			t.Fatal("wrong recipient", row)
		}
		calls[dest] = append(calls[dest], row.Kind)
		status := 202
		if dest == targets[0] && len(calls[dest]) == 1 {
			status = 503
		}
		return &http.Response{StatusCode: status, Body: http.NoBody}, nil
	})
	for range 5 {
		step(t, d, true)
	}
	step(t, d, false)
	transaction(t, db, func(tx *sql.Tx) {
		for i, r := range targets {
			s, err := Status(tx, targets, r.Workspace, r.Service)
			must(t, err)
			if i == 0 {
				if s.Pending != 2 || !slices.Equal(calls[r], []string{"incident"}) {
					t.Fatal(s, calls)
				}
				continue
			}
			if s.Pending+s.Failed != 0 || len(s.Deliveries) != 2 || !slices.Equal(calls[r], []string{"incident", "recovery"}) {
				t.Fatal(s, calls)
			}
			id := s.Deliveries[1].ID
			if err := Acknowledge(tx, ws, sid, id, "operator"); !errors.Is(err, ErrConflict) {
				t.Fatal("accepted an acknowledgement across scopes", err)
			}
			must(t, Acknowledge(tx, r.Workspace, r.Service, id, strings.Repeat("a", 128)))
		}
	})
	now = now.Add(time.Second)
	step(t, d, true)
	step(t, d, true)
	step(t, d, false)
	s := snapshot(t, db, targets)
	if s.Pending+s.Failed != 0 || len(s.Deliveries) != 2 || s.Deliveries[1].AcknowledgedBy != "" ||
		!slices.Equal(calls[targets[0]], []string{"incident", "incident", "recovery"}) {
		t.Fatal(s, calls)
	}
}

func TestLostReceiptReopensWithOriginalIDAndNoImmediateResend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	db, targets := database(t, path), fixture(17005)
	enable(t, db, targets, incident(4))
	d := newWorker(db, targets)
	now := time.Now()
	d.clock = func() time.Time { return now }
	j, err := d.claim(t.Context())
	must(t, err)
	if j == nil {
		t.Fatal("expected claim")
	}
	must(t, db.Close())
	db = database(t, path)
	d = newWorker(db, targets)
	d.clock = func() time.Time { return now }
	stub(t, d, func(m receipt) int {
		if m.DeliveryID != j.DeliveryID {
			t.Fatal("delivery identity changed")
		}
		return 200
	})
	step(t, d, false)
	now = now.Add(leaseDuration)
	step(t, d, true)
	step(t, d, false)
	got := snapshot(t, db, targets)
	if got.Deliveries[0].Attempts != 2 || got.Deliveries[0].Status != "accepted" {
		t.Fatal(got)
	}
}

func TestPermanentRejectionAndExhaustedBackoff(t *testing.T) {
	for _, status := range []int{307, 400, 429, 503} {
		db, targets := fresh(t), fixture(17006)
		enable(t, db, targets, incident(5))
		d := newWorker(db, targets)
		now := time.Now()
		d.clock = func() time.Time { return now }
		count := 0
		stub(t, d, func(m receipt) int { count++; return status })
		limit := 1
		if status == 429 || status >= 500 {
			limit = maxAttempts
		}
		for i := 0; i < limit; i++ {
			step(t, d, true)
			now = now.Add(time.Minute)
		}
		step(t, d, false)
		got := snapshot(t, db, targets)
		raw, _ := json.Marshal(got)
		if got.Failed != 1 || got.Pending != 0 || count != limit || strings.Contains(string(raw), "synthetic response") ||
			strings.Contains(string(raw), "127.0.0.1") || strings.Contains(string(raw), "\"port\":") {
			t.Fatal(got, count)
		}
	}
}

func TestBoundsAndRetentionArePerService(t *testing.T) {
	db, targets := fresh(t), fixture(17007)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", true))
		for i := 0; i < maxPending+1; i++ {
			must(t, Enqueue(tx, targets, ws, sid, incident(i+1)))
		}
		if _, err := Test(tx, targets, ws, sid, receiverID); !errors.Is(err, ErrFull) {
			t.Fatal(err)
		}
		_, err := Test(tx, targets, ws, "second", receiverID)
		must(t, err)
	})
	got := snapshot(t, db, targets)
	if got.Pending != maxPending || got.Dropped != 1 || len(got.Deliveries) != 100 {
		t.Fatal(got.Pending, got.Dropped)
	}
	_, err := db.Exec("UPDATE service_notify_outbox SET status='accepted' WHERE w=? AND sid=?", ws, sid)
	must(t, err)
	must(t, prune(t.Context(), db, ws, sid, time.Now().Add(historyLifetime+time.Hour)))
	if n := snapshot(t, db, targets); len(n.Deliveries) != 0 || n.Dropped != 1 {
		t.Fatal(n)
	}
	var n int
	must(t, db.QueryRow("SELECT count(*) FROM service_notify_outbox WHERE sid='second'").Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}

func TestOnlyConfiguredLocalTargetsAndFiniteStructuredMessages(t *testing.T) {
	db, targets := fresh(t), fixture(17008)
	if err := Run(t.Context(), db, nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]Target{fixture(80), fixture(65536), append(slices.Clone(targets), targets[0])} {
		if err := Run(t.Context(), db, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	transaction(t, db, func(tx *sql.Tx) {
		if err := Configure(tx, targets, ws, sid, "unknown", "high", true); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if err := Configure(tx, targets, ws, sid, receiverID, "other", true); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		for _, route := range []string{"/api/login?example=value", "//orders", "/../example", "example"} {
			m := incident(1)
			m.Route = route
			if err := Enqueue(tx, targets, ws, sid, m); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
		}
	})
}

func TestFreedLeaseRejectsLateFailureAndKeepsOneAcknowledgement(t *testing.T) {
	db, targets := fresh(t), fixture(17009)
	enable(t, db, targets, incident(1))
	a, b := newWorker(db, targets), newWorker(db, targets)
	now := time.Now()
	a.clock = func() time.Time { return now }
	b.clock = func() time.Time { return now }
	stub(t, b, func(receipt) int { return 200 })
	stub(t, a, func(first receipt) int {
		step(t, b, false)
		now = now.Add(leaseDuration)
		step(t, b, true)
		return 503
	})
	step(t, a, true)
	step(t, b, false)
	got := snapshot(t, db, targets)
	if len(got.Deliveries) != 1 || got.Deliveries[0].Attempts != 2 || got.Deliveries[0].Status != "accepted" {
		t.Fatal("stale lease completed over a newer receipt", got)
	}
}

func TestRecoveryDoesNotOvertakeAnUnacceptedIncident(t *testing.T) {
	db, targets := fresh(t), fixture(17010)
	m := incident(1)
	r := m
	r.Kind = "recovery"
	r.Severity = "low"
	enable(t, db, targets, m, r)
	d := newWorker(db, targets)
	calls := 0
	stub(t, d, func(msg receipt) int {
		calls++
		if msg.Kind != "incident" {
			t.Fatal("recovery sent for rejected incident")
		}
		return 400
	})
	step(t, d, true)
	step(t, d, true)
	got := snapshot(t, db, targets)
	if calls != 1 || got.Pending != 0 || got.Failed != 2 || got.Deliveries[0].Reason != "incident_not_accepted" {
		t.Fatal(got)
	}
}

func TestBoundedHistoryRetainsPendingAndTheMostRecentOutcomes(t *testing.T) {
	db, targets := fresh(t), fixture(17011)
	enable(t, db, targets, incident(2))
	transaction(t, db, func(tx *sql.Tx) {
		for i := 0; i < maxHistory+10; i++ {
			_, err := tx.Exec("INSERT INTO service_notify_outbox(w,sid,id,receiver,binding,kind,case_id,rule,route,severity,status,created_ns,next_ns) VALUES(?,?,?,?,?,'test','','','','low','accepted',?,0)",
				ws, sid, fmt.Sprintf("sample%d", i), receiverID, targets[0].binding(), time.Now().UnixNano())
			must(t, err)
		}
	})
	must(t, prune(t.Context(), db, ws, sid, time.Now()))
	got := snapshot(t, db, targets)
	if got.Pending != 1 || len(got.Deliveries) != 100 {
		t.Fatal(got.Pending)
	}
	var count int
	var first string
	must(t, db.QueryRow("SELECT count(*) FROM service_notify_outbox WHERE w=? AND sid=? AND status='accepted'", ws, sid).Scan(&count))
	must(t, db.QueryRow("SELECT id FROM service_notify_outbox WHERE w=? AND sid=? AND status='accepted' ORDER BY seq LIMIT 1", ws, sid).Scan(&first))
	if count != maxHistory || first != "sample10" {
		t.Fatal(count, first)
	}
}
