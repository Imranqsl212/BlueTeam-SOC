//go:build cgo

package servicenotify

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func checkLinks(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	must(t, ValidateRecovery(t.Context(), db))
	var count int
	must(t, db.QueryRow("SELECT count(*) FROM service_notify_recovery").Scan(&count))
	if count != want {
		t.Fatal("wrong retained recovery count", count, want)
	}
}

func oldAcceptedPair(t *testing.T, db *sql.DB, targets []Target) {
	t.Helper()
	msg := incident(1)
	recovery := msg
	recovery.Kind, recovery.Severity = "recovery", "low"
	enable(t, db, targets, msg, recovery)
	transaction(t, db, func(tx *sql.Tx) {
		saveEpisode(t, tx, recovery, "shop-login", "recovered", "investigating", false)
		old := time.Now().Add(-historyLifetime - time.Hour).UnixNano()
		_, err := tx.Exec(`UPDATE service_notify_outbox SET status='accepted',created_ns=?,accepted_ns=?,attempts=1,
                        next_ns=0,ack_ns=?,ack_by='original-reader' WHERE kind='incident'`, old, old+1, old+2)
		must(t, err)
	})
}

func TestRecoverySnapshotLegacyInstallAndInvalidBindings(t *testing.T) {
	for name, statement := range map[string]string{
		"binding":      "UPDATE service_notify_outbox SET binding=lower(hex(zeroblob(32)))",
		"recipient":    "UPDATE service_notify_outbox SET receiver='other'",
		"proof":        "UPDATE service_notify_recovery SET proof=lower(hex(zeroblob(32)))",
		"changed_case": "UPDATE service_notify_outbox SET case_id='case-000000000000000000000002'",
		"changed_rule": "UPDATE service_cases SET rule='service_stopped'",
		"closed_row":   "UPDATE service_notify_outbox SET status='accepted'",
		"missing_case": "DELETE FROM service_cases",
		"wrong_kind":   "UPDATE service_notify_outbox SET kind='incident'",
		"orphan":       "PRAGMA foreign_keys=OFF; UPDATE service_notify_recovery SET w='svc-other'; PRAGMA foreign_keys=ON",
	} {
		t.Run(name, func(t *testing.T) {
			db, targets := fresh(t), fixture(13230)
			oldAcceptedPair(t, db, targets)
			_, err := db.Exec("DROP TABLE service_notify_recovery")
			must(t, err)
			must(t, ValidateRecovery(t.Context(), db))
			transaction(t, db, func(tx *sql.Tx) { must(t, Install(tx)); must(t, Install(tx)) })
			must(t, prune(t.Context(), db, ws, sid, time.Now()))
			checkLinks(t, db, 1)
			_, err = db.Exec(statement)
			must(t, err)
			if err = ValidateRecovery(t.Context(), db); !errors.Is(err, ErrInvalid) {
				t.Fatal("inconsistent snapshot accepted", err)
			}
		})
	}
}

func TestRecoveryRetentionRollbackAndCascade(t *testing.T) {
	db, targets := fresh(t), fixture(13231)
	oldAcceptedPair(t, db, targets)
	_, err := db.Exec(`CREATE TRIGGER fail_prune BEFORE DELETE ON service_notify_outbox WHEN OLD.kind='incident'
        BEGIN SELECT RAISE(ABORT,'test rollback'); END`)
	must(t, err)
	if err = prune(t.Context(), db, ws, sid, time.Now()); err == nil {
		t.Fatal("expected failed cleanup")
	}
	checkLinks(t, db, 0)
	if got := snapshot(t, db, targets); got.Pending != 1 || got.Accepted != 1 {
		t.Fatal("partial cleanup committed")
	}
	_, err = db.Exec("DROP TRIGGER fail_prune")
	must(t, err)
	must(t, prune(t.Context(), db, ws, sid, time.Now()))
	checkLinks(t, db, 1)
	var columns string
	must(t, db.QueryRow(`SELECT group_concat(name,',') FROM pragma_table_info('service_notify_recovery')`).Scan(&columns))
	if columns != "w,sid,id,proof" {
		t.Fatal("unexpected retained metadata", columns)
	}
	var digest string
	must(t, db.QueryRow("SELECT proof FROM service_notify_recovery").Scan(&digest))
	if !hexID.MatchString(digest) || strings.Contains(digest, "original-reader") {
		t.Fatal("expected only a consistency digest")
	}
	_, err = db.Exec("DELETE FROM service_notify_outbox WHERE w=? AND sid=? AND kind='recovery'", ws, sid)
	must(t, err)
	checkLinks(t, db, 0)
}

func TestRecoveryManualCycleKeepsOnlyPendingDependency(t *testing.T) {
	for _, end := range []string{"accepted", "superseded", "exhausted"} {
		t.Run(end, func(t *testing.T) {
			db, targets := fresh(t), fixture(13232)
			row := failedDelivery(t, db, targets, true)
			transaction(t, db, func(tx *sql.Tx) {
				must(t, Retry(tx, targets, ws, sid, row.ID, row.Attempts))
				_, err := tx.Exec("UPDATE service_notify_outbox SET created_ns=? WHERE kind='incident'",
					time.Now().Add(-historyLifetime-time.Hour).UnixNano())
				must(t, err)
			})
			must(t, prune(t.Context(), db, ws, sid, time.Now()))
			checkLinks(t, db, 1)
			now := time.Now()
			d := newWorker(db, targets)
			d.clock = func() time.Time { return now }
			var first receipt
			calls := 0
			stub(t, d, func(got receipt) int {
				if calls == 0 {
					first = got
				}
				calls++
				if first != got || got.Kind != "recovery" || got.DeliveryID != row.ID {
					t.Fatal("changed retry")
				}
				if end == "accepted" && calls == 2 {
					return 202
				}
				return 507
			})
			step(t, d, true)
			checkLinks(t, db, 1)
			if calls != 1 {
				t.Fatal("initial recovery missing")
			}
			if end == "superseded" {
				transaction(t, db, func(tx *sql.Tx) {
					saveEpisode(t, tx, incident(2), "shop-login", "open", "open", false)
				})
			}
			for i := 1; i < maxAttempts; i++ {
				now = now.Add(time.Minute)
				step(t, d, true)
				if end != "exhausted" {
					break
				}
			}
			step(t, d, false)
			checkLinks(t, db, 0)
			s := snapshot(t, db, targets)
			if s.Total != 1 || s.Pending != 0 || s.Deliveries[0].Retryable {
				t.Fatal("retention opened a new retry cycle")
			}
			switch end {
			case "accepted":
				if s.Accepted != 1 || calls != 2 {
					t.Fatal(s, calls)
				}
			case "superseded":
				if s.Failed != 1 || s.Deliveries[0].Reason != "stale_case" || calls != 1 {
					t.Fatal(s, calls)
				}
			case "exhausted":
				if s.Failed != 1 || s.Deliveries[0].Reason != "receiver_storage_unavailable" || calls != maxAttempts {
					t.Fatal(s, calls)
				}
			}
			transaction(t, db, func(tx *sql.Tx) {
				reject(t, Retry(tx, targets, ws, sid, row.ID, s.Deliveries[0].Attempts))
			})
		})
	}
}

func TestPendingRecoveryLinksStayWithinServiceCapacity(t *testing.T) {
	db, targets := fresh(t), fixture(13233)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", true))
		for i := range maxPending {
			must(t, Enqueue(tx, targets, ws, sid, incident(i+1)))
		}
		old := time.Now().Add(-historyLifetime - time.Minute).UnixNano()
		_, err := tx.Exec("UPDATE service_notify_outbox SET status='accepted',created_ns=?,accepted_ns=?,next_ns=0", old, old+1)
		must(t, err)
		for i := range maxPending {
			m := incident(i + 1)
			m.Kind, m.Severity = "recovery", "low"
			saveEpisode(t, tx, m, m.CaseID, "recovered", "investigating", false)
			must(t, Enqueue(tx, targets, ws, sid, m))
		}
		must(t, Enqueue(tx, targets, ws, sid, incident(maxPending+1)))
	})
	must(t, prune(t.Context(), db, ws, sid, time.Now()))
	checkLinks(t, db, maxPending)
	s := snapshot(t, db, targets)
	if s.Total != maxPending || s.Pending != maxPending || s.Dropped != 1 || s.Accepted != 0 {
		t.Fatal("counted links as queue messages", s.Total, s.Pending, s.Dropped)
	}
	transaction(t, db, func(tx *sql.Tx) {
		q, err := Forecast(tx, targets, ws, sid, receiverID)
		must(t, err)
		if q.Pending != maxPending || q.Waiting != maxPending || q.Sending != 0 || q.Capacity != maxPending {
			t.Fatal("incorrect capacity forecast")
		}
		if _, err = Test(tx, targets, ws, sid, receiverID); !errors.Is(err, ErrFull) {
			t.Fatal("test consumed unavailable capacity")
		}
		if _, err = Test(tx, targets, ws, "second", receiverID); err != nil {
			t.Fatal("another scope was full")
		}
	})
	must(t, prune(t.Context(), db, ws, sid, time.Now()))
	checkLinks(t, db, maxPending)
}

func TestLateReceiptCannotRemovePendingRecoveryProof(t *testing.T) {
	db, targets := fresh(t), fixture(13234)
	oldAcceptedPair(t, db, targets)
	must(t, prune(t.Context(), db, ws, sid, time.Now()))
	a, b := newWorker(db, targets), newWorker(db, targets)
	now := time.Now()
	a.clock = func() time.Time { return now }
	b.clock = a.clock
	var original receipt
	stub(t, a, func(r receipt) int {
		original = r
		now = now.Add(leaseDuration)
		step(t, b, true)
		return 202
	})
	stub(t, b, func(r receipt) int {
		if r != original {
			t.Fatal("reclaimed recovery body changed")
		}
		return 503
	})
	step(t, a, true)
	checkLinks(t, db, 1)
	if s := snapshot(t, db, targets); s.Pending != 1 || s.Deliveries[0].Attempts != 2 || s.Deliveries[0].Status != "retrying" {
		t.Fatal("stale reply overrode a later lease")
	}
	now = now.Add(2 * time.Second)
	stub(t, b, func(r receipt) int {
		if r != original {
			t.Fatal("backoff changed message")
		}
		return 202
	})
	step(t, b, true)
	checkLinks(t, db, 0)
	if s := snapshot(t, db, targets); s.Pending != 0 || s.Accepted != 1 || s.Deliveries[0].Attempts != 3 {
		t.Fatal("corrupt final result")
	}
}

func TestOldDatabaseCannotRecreateAnAlreadyLostAcceptance(t *testing.T) {
	db, targets := fresh(t), fixture(13235)
	oldAcceptedPair(t, db, targets)
	_, err := db.Exec("DROP TABLE service_notify_recovery; DELETE FROM service_notify_outbox WHERE kind='incident'")
	must(t, err)
	must(t, ValidateRecovery(t.Context(), db))
	transaction(t, db, func(tx *sql.Tx) { must(t, Install(tx)) })
	d := newWorker(db, targets)
	stub(t, d, func(receipt) int { t.Fatal("invented a historical acceptance"); return 202 })
	step(t, d, true)
	checkLinks(t, db, 0)
	if s := snapshot(t, db, targets); s.Pending != 0 || s.Accepted != 0 || s.Failed != 1 || s.Deliveries[0].Reason != "incident_not_accepted" {
		t.Fatal("missing receipt was not reported")
	}
}
