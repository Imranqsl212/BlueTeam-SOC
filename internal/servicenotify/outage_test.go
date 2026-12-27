//go:build cgo

package servicenotify

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// A single slow receiver with a full queue must not consume every turn.
// The transport advances simulated time by the exact request budget.
func TestReadyReceiversShareEachWorkerRound(t *testing.T) {
	db, targets := fresh(t), fixture(13210)
	for i := range targets {
		targets[i].Port += i
	}
	transaction(t, db, func(tx *sql.Tx) {
		for i, target := range targets {
			must(t, Configure(tx, targets, target.Workspace, target.Service, target.ID, "high", true))
			count := 2
			if i == 0 {
				count = maxPending
			}
			for j := range count {
				must(t, Enqueue(tx, targets, target.Workspace, target.Service, incident(j+1)))
			}
		}
		// Equal eligibility, with the slow target's backlog first by sequence.
		_, err := tx.Exec("UPDATE service_notify_outbox SET next_ns=1")
		must(t, err)
	})
	start := time.Now()
	now := start
	d := newWorker(db, targets)
	d.clock = func() time.Time { return now }
	calls := map[string]int{}
	d.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		var m receipt
		must(t, json.NewDecoder(r.Body).Decode(&m))
		port := r.URL.Port()
		calls[port]++
		for i, target := range targets {
			if port != fmt.Sprint(target.Port) {
				continue
			}
			if m.Workspace != target.Workspace || m.Service != target.Service || m.Receiver != target.ID ||
				m.CaseID != incident(calls[port]).CaseID || r.Header.Get("Idempotency-Key") != m.DeliveryID {
				t.Fatal("delivery scope or order changed", i, calls[port])
			}
			if i == 0 {
				now = now.Add(requestLimit)
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: 202, Body: http.NoBody}, nil
		}
		t.Fatal("unexpected receiver")
		return nil, nil
	})
	turns := 0
	for turns < maxPending+4 && len(calls) < len(targets) {
		step(t, d, true)
		turns++
	}
	t.Logf("three ready bindings served after %d attempts and %v simulated timeout time", turns, now.Sub(start))
	if turns != len(targets) || now.Sub(start) != requestLimit {
		t.Fatal("one slow receiver delayed a ready binding", turns, now.Sub(start))
	}
	for range targets {
		step(t, d, true)
	}
	for i, target := range targets {
		if calls[fmt.Sprint(target.Port)] != 2 {
			t.Fatal("incomplete second round", i)
		}
	}
	got := snapshot(t, db, targets)
	if got.Pending != maxPending || got.Dropped != 0 || got.Unavailable != 2 {
		t.Fatal("changed unavailable queue", got.Pending, got.Dropped, got.Unavailable)
	}
}

func TestAcceptedIncidentSurvivesUntilPendingRecovery(t *testing.T) {
	for _, pressure := range []string{"age", "count"} {
		t.Run(pressure, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "outbox.db")
			db, targets := database(t, path), fixture(13220)
			msg := incident(1)
			recovered := msg
			recovered.Kind, recovered.Severity = "recovery", "low"
			enable(t, db, targets, msg, recovered)
			transaction(t, db, func(tx *sql.Tx) {
				saveEpisode(t, tx, recovered, "shop-login", "recovered", "investigating", false)
			})
			now := time.Now()
			if pressure == "age" {
				now = now.Add(historyLifetime + time.Hour)
			} else {
				transaction(t, db, func(tx *sql.Tx) {
					for i := range maxHistory {
						_, err := tx.Exec(`INSERT INTO service_notify_outbox
                            (w,sid,id,receiver,binding,kind,case_id,rule,route,severity,status,created_ns,accepted_ns,next_ns)
                            VALUES(?,?,?,?,?,'test','','','','low','accepted',?,?,0)`,
							ws, sid, fmt.Sprintf("completed-%d", i), receiverID, targets[0].binding(), now.UnixNano(), now.UnixNano())
						must(t, err)
					}
				})
			}
			var sent []receipt
			workerAt := func(targets []Target) *worker {
				d := newWorker(db, targets)
				d.clock = func() time.Time { return now }
				stub(t, d, func(m receipt) int {
					sent = append(sent, m)
					return 202
				})
				return d
			}
			step(t, workerAt(targets), true)
			if len(sent) != 1 || sent[0].Kind != "incident" {
				t.Fatal("missing incident")
			}
			must(t, db.Close())
			db = database(t, path)
			must(t, prune(t.Context(), db, ws, sid, now))
			checkLinks(t, db, 1)
			transaction(t, db, func(tx *sql.Tx) {
				forecast, err := Forecast(tx, targets, ws, sid, receiverID)
				must(t, err)
				if forecast.Pending != 1 || forecast.Waiting != 1 || forecast.Sending != 0 || forecast.Capacity != maxPending {
					t.Fatal("inaccurate recovery forecast")
				}
				match, err := Matches(tx, targets, ws, sid, forecast.Route, "recovery", "low", msg.CaseID)
				must(t, err)
				if match {
					t.Fatal("archived confirmation qualified a new recovery")
				}
				must(t, Enqueue(tx, targets, ws, sid, recovered))
				history, n, err := Report(t.Context(), tx, ws, sid, msg.CaseID, now.Add(-time.Hour), now)
				must(t, err)
				if n != 1 || len(history) != 1 || history[0].Kind != "recovery" || history[0].Status != "queued" || history[0].Accepted != "" || history[0].Actor != "" {
					t.Fatal("expired acceptance escaped into case report")
				}
			})
			step(t, workerAt(targets[1:]), false)
			if s := snapshot(t, db, targets[1:]); s.Unavailable != 1 {
				t.Fatal("revoked receiver remains active")
			}
			transaction(t, db, func(tx *sql.Tx) {
				must(t, Configure(tx, targets, ws, sid, receiverID, "high", false))
			})
			step(t, workerAt(targets), false)
			if s := snapshot(t, db, targets); s.Pending != 1 || s.Paused != 1 || s.Accepted > maxHistory {
				t.Fatal("unexpected paused history", s.Paused, s.Pending, s.Accepted)
			}
			changed := fixture(13221)
			enable(t, db, changed)
			step(t, workerAt(changed), false)
			if s := snapshot(t, db, changed); s.Pending != 1 || s.Unavailable != 1 {
				t.Fatal("recipient binding changed")
			}
			enable(t, db, targets)
			step(t, workerAt(targets), true)
			step(t, workerAt(targets), false)
			s := snapshot(t, db, targets)
			t.Logf("HTTP calls %d, pending %d, accepted %d, failed %d, dropped %d", len(sent), s.Pending, s.Accepted, s.Failed, s.Dropped)
			if len(sent) != 2 || sent[1].Kind != "recovery" || sent[1].DeliveryID == sent[0].DeliveryID ||
				sent[1].CaseID != msg.CaseID || s.Pending+s.Failed+s.Dropped != 0 || s.Accepted > maxHistory {
				t.Fatal("accepted incident lost its pending recovery")
			}
			checkLinks(t, db, 0)
			if pressure == "age" && s.Total != 0 {
				t.Fatal("stale receipts kept after delivery", s.Total)
			}
		})
	}
}
