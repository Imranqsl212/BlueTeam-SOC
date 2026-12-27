//go:build cgo

package servicenotify

import (
	"database/sql"
	"testing"
	"time"
)

// The receiver never accepted the incident, and the condition resolved
// while the queue was retrying. A later channel recovery cannot revive the
// obsolete incident or create a stand-alone recovery notification.
func TestOutageWithoutAcceptanceWithholdsResolvedPair(t *testing.T) {
	db, targets := fresh(t), fixture(13223)
	m := incident(1)
	enable(t, db, targets, m)
	transaction(t, db, func(tx *sql.Tx) { saveEpisode(t, tx, m, "login", "open", "investigating", false) })
	d := newWorker(db, targets)
	now := time.Now()
	d.clock = func() time.Time { return now }
	calls := 0
	stub(t, d, func(r receipt) int {
		if r.Kind != "incident" {
			t.Fatal("orphaned recovery posted")
		}
		calls++
		return 507
	})
	for i := range maxAttempts {
		if i == maxAttempts/2 {
			back := m
			back.Kind, back.Severity = "recovery", "low"
			transaction(t, db, func(tx *sql.Tx) {
				saveEpisode(t, tx, back, "login", "recovered", "investigating", false)
				must(t, Enqueue(tx, targets, ws, sid, back))
			})
		}
		step(t, d, true)
		now = now.Add(time.Minute)
	}
	step(t, d, true)
	step(t, d, false)
	got := snapshot(t, db, targets)
	if calls != maxAttempts || got.Pending+got.Accepted+got.Dropped != 0 || got.Failed != 2 ||
		got.Deliveries[0].Reason != "incident_not_accepted" || got.Deliveries[1].Reason != "receiver_storage_unavailable" {
		t.Fatal("ambiguous failure after a resolved outage")
	}
	transaction(t, db, func(tx *sql.Tx) {
		for _, failed := range got.Deliveries {
			if failed.Retryable {
				t.Fatal("terminal pair can be replayed")
			}
			reject(t, Retry(tx, targets, ws, sid, failed.ID, failed.Attempts))
		}
	})
	checkLinks(t, db, 0)
}
