//go:build cgo

package servicenotify

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

// The application owns these two projections and writes the outbox in the
// same transaction. Only the fields relevant to retries are required here.
func saveEpisode(t *testing.T, tx *sql.Tx, m Message, subject, status, disposition string, superseded bool) {
	t.Helper()
	info, err := json.Marshal(map[string]string{"id": m.CaseID, "service": sid, "route": m.Route, "rule": m.Rule,
		"subject": subject, "severity": m.Severity, "status": status})
	must(t, err)
	data, err := json.Marshal(model.Case{Workspace: ws, Host: sid, ID: m.CaseID, Source: serviceid.Source,
		Disposition: disposition, Superseded: superseded})
	must(t, err)
	_, err = tx.Exec(`INSERT INTO incidents(w,id,data) VALUES(?,?,?)
        ON CONFLICT(w,id) DO UPDATE SET data=excluded.data`, ws, m.CaseID, string(data))
	must(t, err)
	_, err = tx.Exec(`INSERT INTO service_cases(w,sid,id,rule,route,info) VALUES(?,?,?,?,?,?)
        ON CONFLICT(w,id) DO UPDATE SET info=excluded.info`, ws, sid, m.CaseID, m.Rule, m.Route, string(info))
	must(t, err)
}

func failedDelivery(t *testing.T, db *sql.DB, targets []Target, recovery bool) Delivery {
	t.Helper()
	m := incident(1)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", true))
		saveEpisode(t, tx, m, "shop-login", "open", "open", false)
		must(t, Enqueue(tx, targets, ws, sid, m))
		if recovery {
			_, err := tx.Exec(`UPDATE service_notify_outbox SET status='accepted',attempts=1,accepted_ns=?,next_ns=0`, time.Now().UnixNano())
			must(t, err)
			m.Kind, m.Severity = "recovery", "low"
			saveEpisode(t, tx, m, "shop-login", "recovered", "investigating", false)
			must(t, Enqueue(tx, targets, ws, sid, m))
		}
		_, err := tx.Exec(`UPDATE service_notify_outbox SET status='failed',reason='receiver_unavailable',
            attempts=?,next_ns=0 WHERE kind=?`, maxAttempts, m.Kind)
		must(t, err)
	})
	s := snapshot(t, db, targets)
	if s.Failed != 1 || s.Pending != 0 || !s.Deliveries[0].Retryable {
		t.Fatal(s)
	}
	return s.Deliveries[0]
}

func reject(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("expected non-retryable delivery, got %v", err)
	}
}

func TestRetryCyclesKeepOneReceiptAndCumulativeAttempts(t *testing.T) {
	db, targets := fresh(t), fixture(17150)
	m := incident(1)
	enable(t, db, targets, m)
	transaction(t, db, func(tx *sql.Tx) { saveEpisode(t, tx, m, "shop-login", "open", "escalated", false) })
	d := newWorker(db, targets)
	now := time.Now().Add(time.Second)
	d.clock = func() time.Time { return now }
	var original receipt
	var posts int
	stub(t, d, func(body receipt) int {
		if posts == 0 {
			original = body
		}
		if body != original {
			t.Fatal("receipt changed on retry")
		}
		posts++
		if posts <= maxAttempts {
			return 507
		}
		return 503
	})
	for cycle := 0; cycle <= maxManualCycles; cycle++ {
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			step(t, d, true)
			s := snapshot(t, db, targets)
			row := s.Deliveries[0]
			if cycle == 0 && row.Reason != "receiver_storage_unavailable" || cycle > 0 && row.Reason != "receiver_busy" {
				t.Fatal("receiver storage and other 5xx failures must be distinguishable", row)
			}
			if row.RetryCount != cycle || row.Attempts != cycle*maxAttempts+attempt ||
				row.Retryable != (attempt == maxAttempts && cycle < maxManualCycles) || len(s.Deliveries) != 1 {
				t.Fatal(cycle, attempt, s)
			}
			if attempt < maxAttempts {
				delay := min(time.Second<<min(attempt-1, 6), time.Minute)
				if row.NextAt != stamp(now.Add(delay).UnixNano()) || row.Status != "retrying" {
					t.Fatal("backoff did not restart", cycle, attempt, row)
				}
				step(t, d, false)
			}
			now = now.Add(time.Minute)
		}
		step(t, d, false)
		row := snapshot(t, db, targets).Deliveries[0]
		transaction(t, db, func(tx *sql.Tx) {
			reject(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts-maxAttempts))
			if cycle == maxManualCycles {
				reject(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
				return
			}
			must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
			reject(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
			s, err := Status(tx, targets, ws, sid)
			must(t, err)
			if s.Pending != 1 || s.Failed != 0 || s.Deliveries[0].Retryable ||
				s.Deliveries[0].Status != "queued" || s.Deliveries[0].Attempts != row.Attempts ||
				s.Deliveries[0].RetryCount != cycle+1 || s.Deliveries[0].Reason != "" {
				t.Fatal("bad state at manual requeue", s)
			}
		})
	}
	if posts != (maxManualCycles+1)*maxAttempts {
		t.Fatal(posts)
	}
	must(t, prune(t.Context(), db, ws, sid, time.Now().Add(historyLifetime+time.Hour)))
	var n int
	must(t, db.QueryRow("SELECT count(*) FROM service_notify_retries").Scan(&n))
	if n != 0 {
		t.Fatal("stale retry metadata survived matching history", n)
	}
}

func TestRetryRollbackReopenAndRecoveryOnly(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		t.Run(fmt.Sprint("recovery-", recovery), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "outbox.db")
			db, targets := database(t, path), fixture(17151)
			row := failedDelivery(t, db, targets, recovery)
			tx, err := db.Begin()
			must(t, err)
			must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
			must(t, tx.Rollback())
			if got := snapshot(t, db, targets).Deliveries[0]; got != row {
				t.Fatal("rollback escaped", got)
			}
			transaction(t, db, func(tx *sql.Tx) {
				// A later episode for a different monitored subject is unrelated.
				saveEpisode(t, tx, incident(2), "another-site", "open", "open", false)
				must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
			})
			must(t, db.Close())
			db = database(t, path)
			d := newWorker(db, targets)
			calls := 0
			stub(t, d, func(body receipt) int {
				calls++
				if body.DeliveryID != row.ID || body.Kind != row.Kind || body.CreatedAt != row.CreatedAt {
					t.Fatal(body)
				}
				return 202
			})
			step(t, d, true)
			step(t, d, false)
			s := snapshot(t, db, targets)
			accepted := s.Deliveries[0]
			if calls != 1 || s.Failed+s.Pending != 0 || accepted.Status != "accepted" || accepted.RetryCount != 1 ||
				accepted.Attempts != maxAttempts+1 || accepted.Retryable || accepted.AcknowledgedAt != "" || accepted.ID != row.ID {
				t.Fatal("unexpected retry receipt", s, calls)
			}
			if recovery && (len(s.Deliveries) != 2 || s.Deliveries[1].Attempts != 1 || s.Deliveries[1].RetryCount != 0) {
				t.Fatal("partner was replayed", s)
			}
		})
	}
}

func TestRetryChecksCurrentEpisodeAndRecipientInWriteTransaction(t *testing.T) {
	for _, test := range []string{"recovered", "superseded", "corrected", "closed", "benign", "later", "different severity",
		"rebound", "paused", "other tenant", "other service", "expired", "wrong attempts", "terminal reason", "too early",
		"missing case", "capacity", "test message", "recovery without incident", "recovery wrong binding",
		"recovery rejected", "recovery expired prior", "recovery later", "recovery corrected", "recovery closed"} {
		t.Run(test, func(t *testing.T) {
			db, targets := fresh(t), fixture(17152)
			recovery := strings.HasPrefix(test, "recovery ")
			row := failedDelivery(t, db, targets, recovery)
			transaction(t, db, func(tx *sql.Tx) {
				m := incident(1)
				if recovery {
					m.Kind, m.Severity = "recovery", "low"
				}
				w, service, attempts := ws, sid, row.Attempts
				exec := func(q string, args ...any) { t.Helper(); _, err := tx.Exec(q, args...); must(t, err) }
				switch test {
				case "recovered":
					saveEpisode(t, tx, m, "shop-login", "recovered", "open", false)
				case "superseded":
					saveEpisode(t, tx, m, "shop-login", "superseded", "open", false)
				case "corrected":
					saveEpisode(t, tx, m, "shop-login", "open", "open", true)
				case "closed", "benign":
					saveEpisode(t, tx, m, "shop-login", "open", test, false)
				case "later", "recovery later":
					saveEpisode(t, tx, incident(2), "shop-login", "open", "open", false)
				case "different severity":
					m.Severity = "medium"
					saveEpisode(t, tx, m, "shop-login", "open", "open", false)
				case "rebound":
					targets = fixture(17153)
				case "paused":
					must(t, Configure(tx, targets, ws, sid, receiverID, "high", false))
				case "other tenant":
					w = "svc-two"
				case "other service":
					service = "second"
				case "expired":
					exec("UPDATE service_notify_outbox SET created_ns=1")
				case "wrong attempts":
					attempts++
				case "terminal reason":
					exec("UPDATE service_notify_outbox SET reason='receiver_rejected'")
				case "too early":
					attempts--
					exec("UPDATE service_notify_outbox SET attempts=?", attempts)
				case "missing case":
					exec("DELETE FROM incidents")
				case "capacity":
					for range maxPending {
						_, err := Test(tx, targets, ws, sid, receiverID)
						must(t, err)
					}
				case "test message":
					exec("UPDATE service_notify_outbox SET kind='test'")
				case "recovery without incident":
					exec("DELETE FROM service_notify_outbox WHERE kind='incident'")
				case "recovery wrong binding":
					exec("UPDATE service_notify_outbox SET binding='other' WHERE kind='incident'")
				case "recovery rejected":
					exec("UPDATE service_notify_outbox SET status='failed' WHERE kind='incident'")
				case "recovery expired prior":
					exec("UPDATE service_notify_outbox SET created_ns=1 WHERE kind='incident'")
				case "recovery corrected":
					saveEpisode(t, tx, m, "shop-login", "recovered", "open", true)
				case "recovery closed":
					saveEpisode(t, tx, m, "shop-login", "recovered", "closed", false)
				}
				reject(t, Retry(tx, targets, w, service, row.ID, attempts))
				s, err := Status(tx, targets, w, service)
				must(t, err)
				for _, d := range s.Deliveries {
					if d.ID == row.ID && (d.RetryCount != 0 || d.Status != "failed" || d.Retryable != (test == "wrong attempts")) {
						t.Fatal(d)
					}
				}
			})
		})
	}
}

func TestRetryStopsWhenConditionClearsDuringBackoff(t *testing.T) {
	db, targets := fresh(t), fixture(17154)
	row := failedDelivery(t, db, targets, false)
	transaction(t, db, func(tx *sql.Tx) { must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts)) })
	d := newWorker(db, targets)
	now := time.Now()
	d.clock = func() time.Time { return now }
	calls := 0
	stub(t, d, func(receipt) int { calls++; return 503 })
	step(t, d, true)
	transaction(t, db, func(tx *sql.Tx) { saveEpisode(t, tx, incident(1), "shop-login", "recovered", "open", false) })
	now = now.Add(time.Second)
	step(t, d, true)
	step(t, d, false)
	s := snapshot(t, db, targets)
	if calls != 1 || s.Deliveries[0].Reason != "stale_case" || s.Failed != 1 || s.Deliveries[0].Retryable {
		t.Fatal(calls, s)
	}
}

func TestRetryAfterLastLeaseExpiresDoesNotPostAnExtraCopy(t *testing.T) {
	db, targets := fresh(t), fixture(17155)
	row := failedDelivery(t, db, targets, false)
	_, err := db.Exec("UPDATE service_notify_outbox SET status='sending',lease='lost',next_ns=1")
	must(t, err)
	d := newWorker(db, targets)
	stub(t, d, func(receipt) int { t.Fatal("posted beyond the cycle bound"); return 500 })
	step(t, d, true)
	after := snapshot(t, db, targets).Deliveries[0]
	if !after.Retryable || after.Reason != "delivery_unconfirmed" || after.Attempts != maxAttempts {
		t.Fatal(after)
	}
	transaction(t, db, func(tx *sql.Tx) { must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts)) })
	stub(t, d, func(body receipt) int {
		if body.DeliveryID != row.ID {
			t.Fatal("changed id")
		}
		return 204
	})
	step(t, d, true)
	if got := snapshot(t, db, targets).Deliveries[0]; got.Status != "accepted" || got.Attempts != maxAttempts+1 {
		t.Fatal(got)
	}
}
