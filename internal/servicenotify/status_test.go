//go:build cgo

package servicenotify

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func statusPage(t *testing.T, db *sql.DB, targets []Target, state, before string) Snapshot {
	t.Helper()
	var s Snapshot
	transaction(t, db, func(tx *sql.Tx) {
		var err error
		s, err = StatusPage(tx, targets, ws, sid, state, before)
		must(t, err)
	})
	return s
}

func TestStatusPageFiltersBeforePaginationAndKeepsServiceCounts(t *testing.T) {
	db, targets := fresh(t), fixture(17300)
	failed := failedDelivery(t, db, targets, false)
	ids := []string{"", failed.ID}
	old := time.Now().Add(-3 * time.Hour).UTC()
	transaction(t, db, func(tx *sql.Tx) {
		for range 200 {
			id, err := Test(tx, targets, ws, sid, receiverID)
			must(t, err)
			ids = append(ids, id)
		}
		_, err := tx.Exec(`UPDATE service_notify_outbox SET status='accepted',accepted_ns=?,next_ns=0 WHERE seq BETWEEN 2 AND 124`, time.Now().UnixNano())
		must(t, err)
		_, err = tx.Exec(`UPDATE service_notify_outbox SET status='failed',reason='receiver_rejected',attempts=1,next_ns=0 WHERE seq BETWEEN 125 AND 132`)
		must(t, err)
		_, err = tx.Exec(`UPDATE service_notify_outbox SET created_ns=? WHERE seq=133`, old.UnixNano())
		must(t, err)
		for seq, reason := range []string{"receiver_busy", "receiver_storage_unavailable", "receiver_unavailable"} {
			_, err = tx.Exec(`UPDATE service_notify_outbox SET status='retrying',reason=?,attempts=1 WHERE seq=?`, reason, 199+seq)
			must(t, err)
		}
		_, err = Test(tx, targets, "svc-two", sid, receiverID)
		must(t, err)
	})
	for state, want := range map[string]int{"all": 201, "pending": 69, "accepted": 123, "failed": 9, "paused": 0, "unavailable": 3} {
		t.Run(state, func(t *testing.T) {
			before := ""
			seen := map[string]bool{}
			previous := len(ids)
			for page := 0; page < 4; page++ {
				s := statusPage(t, db, targets, state, before)
				if s.Total != 201 || s.Accepted != 123 || s.Pending != 69 || s.Failed != 9 || s.Dropped != 0 || s.Paused != 0 ||
					s.Unavailable != 3 || s.Matching != want || s.Visible != len(s.Deliveries) || s.Visible != min(100, want-len(seen)) ||
					s.OldestPendingAt != old.Format(time.RFC3339Nano) || s.OldestPendingSeconds < 10800 || s.OldestPendingSeconds > 10860 {
					t.Fatalf("wrong counters for %s page %d total=%d matching=%d visible=%d pending=%d failed=%d age=%d",
						state, page, s.Total, s.Matching, s.Visible, s.Pending, s.Failed, s.OldestPendingSeconds)
				}
				for _, d := range s.Deliveries {
					seq := 0
					for i, id := range ids {
						if d.ID == id {
							seq = i
							break
						}
					}
					if seq <= 0 || seq >= previous || seen[d.ID] {
						t.Fatal("missing or repeated ID", seq, previous)
					}
					previous = seq
					seen[d.ID] = true
					switch state {
					case "accepted", "failed":
						if d.Status != state {
							t.Fatal(d)
						}
					case "pending":
						if d.Status != "queued" && d.Status != "retrying" {
							t.Fatal(d)
						}
					case "unavailable":
						if seq < 199 || d.NextAt == "" || d.Status != "retrying" {
							t.Fatal(d)
						}
					}
					if (d.ID == failed.ID) != d.Retryable {
						t.Fatal("incorrect retry eligibility", d)
					}
				}
				if len(seen) == want {
					if s.NextBefore != "" {
						t.Fatal("spurious next page")
					}
					break
				}
				if s.NextBefore == "" || s.NextBefore != s.Deliveries[99].ID {
					t.Fatal("missing page cursor")
				}
				before = s.NextBefore
			}
			if len(seen) != want {
				t.Fatal("incomplete page set", len(seen), want)
			}
		})
	}
	first := snapshot(t, db, targets)
	if first.Total != 201 || first.NextBefore != ids[102] || first.Visible != 100 {
		t.Fatal("legacy status lost its first page")
	}
	transaction(t, db, func(tx *sql.Tx) {
		d, err := DeliveryByID(tx, targets, ws, sid, failed.ID)
		must(t, err)
		if d != failed {
			t.Fatal("older delivery changed", d, failed)
		}
		must(t, Retry(tx, targets, ws, sid, d.ID, d.Attempts))
		updated, err := DeliveryByID(tx, targets, ws, sid, failed.ID)
		must(t, err)
		if updated.Retryable || updated.Status != "queued" || updated.RetryCount != 1 {
			t.Fatal(updated)
		}
	})
}

func TestStatusPagePausedUnavailableAndManualAge(t *testing.T) {
	db, targets := fresh(t), fixture(17301)
	f := failedDelivery(t, db, targets, false)
	started := time.Now().Add(-2 * time.Minute).UTC()
	transaction(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec("UPDATE service_notify_outbox SET created_ns=?", time.Now().Add(-time.Hour).UnixNano())
		must(t, err)
		must(t, Retry(tx, targets, ws, sid, f.ID, f.Attempts))
		_, err = tx.Exec("UPDATE service_notify_retries SET requested_ns=?", started.UnixNano())
		must(t, err)
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", false))
		_, err = Test(tx, targets, ws, sid, receiverID)
		must(t, err)
	})
	s := statusPage(t, db, targets, "paused", "")
	if s.Visible != 1 || s.Paused != 1 || s.Unavailable != 0 || s.Pending != 2 || s.Deliveries[0].ID != f.ID ||
		s.Deliveries[0].NextAt != "" || s.Deliveries[0].Reason != "paused" || s.OldestPendingAt != stamp(started.UnixNano()) ||
		s.OldestPendingSeconds < 120 || s.OldestPendingSeconds > 180 {
		t.Fatal(s)
	}
	for _, changed := range [][]Target{nil, fixture(17302)} {
		s = statusPage(t, db, changed, "unavailable", "")
		if s.Visible != 2 || s.Paused != 0 || s.Unavailable != 2 || s.Pending != 2 {
			t.Fatal(s)
		}
		for _, d := range s.Deliveries {
			if d.NextAt != "" || d.Reason != "receiver_unavailable" {
				t.Fatal(d)
			}
		}
		data, err := json.Marshal(s)
		must(t, err)
		if strings.Contains(string(data), targets[0].binding()) || strings.Contains(string(data), `"port":`) {
			t.Fatal("private target in status")
		}
	}
	enable(t, db, targets)
	d := newWorker(db, targets)
	stub(t, d, func(receipt) int { return 202 })
	step(t, d, true)
	step(t, d, true)
	s = statusPage(t, db, targets, "pending", "")
	if s.Total != 2 || s.Accepted != 2 || s.Pending != 0 || s.Visible != 0 || s.Matching != 0 || s.OldestPendingAt != "" ||
		s.OldestPendingSeconds != 0 || s.Deliveries == nil {
		t.Fatal(s)
	}
}

func TestStatusPageCursorScopeAndRetention(t *testing.T) {
	db, targets := fresh(t), fixture(17303)
	transaction(t, db, func(tx *sql.Tx) {
		id, err := Test(tx, targets, ws, sid, receiverID)
		must(t, err)
		for _, scope := range [][2]string{{"svc-two", sid}, {ws, "second"}} {
			_, err := StatusPage(tx, targets, scope[0], scope[1], "all", id)
			if !errors.Is(err, ErrCursorExpired) {
				t.Fatal("cursor crossed scope", err)
			}
			_, err = DeliveryByID(tx, targets, scope[0], scope[1], id)
			if !errors.Is(err, ErrCursorExpired) {
				t.Fatal("delivery crossed scope", err)
			}
		}
		for _, bad := range []string{"n/a", " ", strings.Repeat("0", 63), strings.Repeat("A", 64)} {
			if _, err := StatusPage(tx, targets, ws, sid, "all", bad); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
			if _, err := DeliveryByID(tx, targets, ws, sid, bad); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
			if _, err := StatusPage(tx, targets, ws, sid, bad, ""); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
		}
		_, err = tx.Exec("DELETE FROM service_notify_outbox WHERE id=?", id)
		must(t, err)
		for _, missing := range []string{id, fmt.Sprintf("%064x", 4)} {
			if _, err := StatusPage(tx, targets, ws, sid, "pending", missing); !errors.Is(err, ErrCursorExpired) {
				t.Fatal("deleted cursor", err)
			}
			if _, err := DeliveryByID(tx, targets, ws, sid, missing); !errors.Is(err, ErrCursorExpired) {
				t.Fatal("deleted delivery", err)
			}
		}
	})
}

// Exercise the full 512-row outcome history. Each synthetic monitored unit
// has its own current service episode and a failed, retryable delivery.
func TestStatusPageExhaustedHistory(t *testing.T) {
	db, targets := fresh(t), fixture(17308)
	ids := []string{""}
	transaction(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec("CREATE INDEX service_episode_subject ON service_cases(w,sid,rule,route,json_extract(info,'$.subject'))")
		must(t, err)
		must(t, Configure(tx, targets, ws, sid, receiverID, "medium", true))
		for i := 1; i <= 512; i++ {
			m := incident(i)
			m.Rule = "service_stopped"
			m.Severity = "medium"
			m.Route = ""
			saveEpisode(t, tx, m, fmt.Sprintf("unit-%04d", i), "open", "open", false)
			must(t, Enqueue(tx, targets, ws, sid, m))
			var id string
			must(t, tx.QueryRow("UPDATE service_notify_outbox SET status='failed',attempts=?,reason='receiver_busy',next_ns=0 WHERE seq=? RETURNING id", maxAttempts, i).Scan(&id))
			ids = append(ids, id)
		}
	})
	for _, view := range []struct {
		state, before string
		expect        int
	}{
		{"pending", "", 0}, {"failed", "", 100}, {"failed", ids[113], 100}, {"all", ids[101], 100}, {"one", ids[1], 1},
	} {
		// Warm once before collecting local diagnostics. Elapsed times are
		// observations only. Every sample must pass the complete state checks.
		var samples []time.Duration
		for round := 0; round < 7; round++ {
			start := time.Now()
			transaction(t, db, func(tx *sql.Tx) {
				if view.state == "one" {
					d, err := DeliveryByID(tx, targets, ws, sid, view.before)
					must(t, err)
					if !d.Retryable || d.ID != view.before {
						t.Fatal("bad receipt")
					}
					return
				}
				s, err := StatusPage(tx, targets, ws, sid, view.state, view.before)
				must(t, err)
				if s.Visible != view.expect || s.Failed != 512 || s.Total != 512 {
					t.Fatal("bad page")
				}
				for _, row := range s.Deliveries {
					if !row.Retryable {
						t.Fatal("not retryable")
					}
				}
			})
			if round != 0 {
				samples = append(samples, time.Since(start))
			}
		}
		slices.Sort(samples)
		t.Logf("state=%s before=%v visible=%d n=%d p50=%s max=%s", view.state, view.before != "", view.expect, len(samples), samples[2], samples[len(samples)-1])
	}
}
