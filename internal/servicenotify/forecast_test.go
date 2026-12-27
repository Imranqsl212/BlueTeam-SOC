//go:build cgo

package servicenotify

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
)

func changes(t *testing.T, tx *sql.Tx) int64 {
	t.Helper()
	var n int64
	must(t, tx.QueryRow("SELECT total_changes()").Scan(&n))
	return n
}

func TestMatchAgreesWithEnqueueWithoutConsumingCapacity(t *testing.T) {
	db, targets := fresh(t), fixture(13201)
	transaction(t, db, func(tx *sql.Tx) {
		index, pending := 0, 0
		for _, enabled := range []bool{false, true} {
			for _, min := range []string{"low", "medium", "high"} {
				must(t, Configure(tx, targets, ws, sid, receiverID, min, enabled))
				route := Route{Receiver: receiverID, MinSeverity: min, Enabled: enabled}
				for _, severity := range []string{"low", "medium", "high"} {
					index++
					m := incident(index)
					m.Severity = severity
					before := changes(t, tx)
					want := enabled && level(severity) >= level(min)
					for _, id := range []string{"", m.CaseID} {
						got, err := Matches(tx, targets, ws, sid, route, "incident", severity, id)
						must(t, err)
						if got != want {
							t.Fatal(route, severity, got)
						}
					}
					// A predicted incident cannot provide the prior delivery
					// needed by a recovery on that route.
					got, err := Matches(tx, targets, ws, sid, route, "recovery", "low", m.CaseID)
					must(t, err)
					if got || changes(t, tx) != before {
						t.Fatal("prediction wrote a delivery or invented a prior incident")
					}
					must(t, Enqueue(tx, targets, ws, sid, m))
					got, err = Matches(tx, targets, ws, sid, route, "recovery", "low", m.CaseID)
					must(t, err)
					if got != want {
						t.Fatal("recovery selection disagrees with original delivery")
					}
					m.Kind, m.Severity = "recovery", "low"
					must(t, Enqueue(tx, targets, ws, sid, m))
					if want {
						pending += 2
					}
					q, err := Forecast(tx, targets, ws, sid, receiverID)
					must(t, err)
					if q.Pending != pending || q.Waiting != pending || q.Sending != 0 || q.Capacity != maxPending ||
						q.Route.Enabled != enabled || q.Route.MinSeverity != min || q.Route.Channel != "webhook" {
						t.Fatal("predicted and committed queues differ", q.Route, q.Waiting, q.Pending)
					}
				}
			}
		}
		m := incident(99)
		m.CaseID = ""
		if !errors.Is(Enqueue(tx, targets, ws, sid, m), ErrInvalid) {
			t.Fatal("a hypothetical case reached the outbox")
		}
	})
}

func TestForecastSeparatesPendingFromBoundCaseNotices(t *testing.T) {
	db, targets := fresh(t), fixture(13202)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "medium", true))
		route := Route{Receiver: receiverID, Channel: "webhook", MinSeverity: "medium", Enabled: true}
		set := func(id, status string) {
			t.Helper()
			n, err := tx.Exec(`UPDATE service_notify_outbox SET status=? WHERE id=? AND w=? AND sid=?`, status, id, ws, sid)
			must(t, err)
			count, err := n.RowsAffected()
			must(t, err)
			if count != 1 {
				t.Fatal("missing seeded delivery")
			}
		}
		for i, status := range []string{"queued", "retrying", "sending", "accepted", "failed"} {
			m := incident(i + 1)
			id, err := enqueue(tx, targets[0], m)
			must(t, err)
			set(id, status)
			match, err := Matches(tx, targets, ws, sid, route, "recovery", "low", m.CaseID)
			must(t, err)
			if match != (status != "failed") {
				t.Fatal("unexpected prior status", status)
			}
			if i == 0 || i == 3 || i == 4 {
				m.Kind, m.Severity = "recovery", "low"
				must(t, Enqueue(tx, targets, ws, sid, m))
				if i == 3 {
					id, err := enqueue(tx, targets[0], m)
					must(t, err)
					set(id, "sending")
				}
			}
		}
		// A second binding and two tests at the selected binding use
		// capacity but are outside the count of affected case notices.
		alternate := targets[0]
		alternate.ID, alternate.Port = "desk", 13203
		targets = append(targets, alternate)
		_, err := enqueue(tx, alternate, incident(42))
		must(t, err)
		_, err = Test(tx, targets, ws, sid, receiverID)
		must(t, err)
		id, err := Test(tx, targets, ws, sid, receiverID)
		must(t, err)
		set(id, "sending")
		for _, other := range targets[1:3] {
			_, err := Test(tx, targets, other.Workspace, other.Service, other.ID)
			must(t, err)
		}
		must(t, Configure(tx, targets, ws, sid, receiverID, "high", false))
		before := changes(t, tx)
		q, err := Forecast(tx, targets, ws, sid, receiverID)
		must(t, err)
		if q.Route.Enabled || q.Route.MinSeverity != "high" || q.Pending != 8 || q.Waiting != 3 || q.Sending != 2 ||
			q.Binding != targets[0].binding() || q.Capacity != 256 {
			t.Fatal("wrong scope", q.Route, q.Pending, q.Waiting, q.Sending)
		}
		raw, err := json.Marshal(q)
		must(t, err)
		for _, private := range []string{q.Binding, "binding", "13202", "desk", "http://", "127.0.0.1"} {
			if bytes.Contains(raw, []byte(private)) {
				t.Fatal("forecast exposed a private binding or another target")
			}
		}
		for _, rule := range []Route{q.Route, route} {
			got, err := Matches(tx, targets, ws, sid, rule, "recovery", "low", incident(1).CaseID)
			must(t, err)
			if got != rule.Enabled {
				t.Fatal("current or hypothetical route ignored its enabled state")
			}
		}
		changed := append([]Target(nil), targets...)
		changed[0].Port = 13205
		other, err := Forecast(tx, changed, ws, sid, receiverID)
		must(t, err)
		if other.Route.Enabled || other.Waiting != 0 || other.Sending != 0 || other.Pending != q.Pending ||
			other.Binding == q.Binding || other.Binding != changed[0].binding() {
			t.Fatal("a changed recipient inherited case notices")
		}
		got, err := Matches(tx, changed, ws, sid, route, "recovery", "low", incident(1).CaseID)
		must(t, err)
		if got {
			t.Fatal("another binding qualified for recovery")
		}
		if _, err := Forecast(tx, targets[1:], ws, sid, receiverID); !errors.Is(err, ErrInvalid) {
			t.Fatal("removed target available", err)
		}
		if _, err := Matches(tx, targets[1:], ws, sid, route, "incident", "high", ""); !errors.Is(err, ErrInvalid) {
			t.Fatal("removed target matched", err)
		}
		if changes(t, tx) != before {
			t.Fatal("a forecast changed queue contents")
		}
	})
}

func TestMatchesRejectsUnusableFilters(t *testing.T) {
	db, targets := fresh(t), fixture(13204)
	transaction(t, db, func(tx *sql.Tx) {
		r := Route{Receiver: receiverID, Enabled: true, MinSeverity: "high"}
		for _, q := range []struct{ kind, severity, id string }{
			{"test", "high", ""}, {"recovery", "low", ""}, {"incident", "urgent", ""},
			{"incident", "high", "not-a-case"}, {"recovery", "low", "not-a-case"},
		} {
			if ok, err := Matches(tx, targets, ws, sid, r, q.kind, q.severity, q.id); ok || !errors.Is(err, ErrInvalid) {
				t.Fatal(q, ok, err)
			}
		}
		r.Channel = "other"
		if _, err := Matches(tx, targets, ws, sid, r, "incident", "high", ""); !errors.Is(err, ErrInvalid) {
			t.Fatal("changed channel accepted")
		}
		r.Channel, r.MinSeverity = "", "urgent"
		if _, err := Matches(tx, targets, ws, sid, r, "incident", "high", ""); !errors.Is(err, ErrInvalid) {
			t.Fatal("unknown minimum accepted")
		}
	})
}

func TestForecastCapacityNeverQueuesAHypotheticalNotification(t *testing.T) {
	db, targets := fresh(t), fixture(13206)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Configure(tx, targets, ws, sid, receiverID, "medium", true))
		for range maxPending {
			_, err := Test(tx, targets, ws, sid, receiverID)
			must(t, err)
		}
		before := changes(t, tx)
		q, err := Forecast(tx, targets, ws, sid, receiverID)
		must(t, err)
		got, err := Matches(tx, targets, ws, sid, q.Route, "incident", "medium", "")
		must(t, err)
		if !q.Route.Enabled || q.Pending != q.Capacity || q.Waiting != 0 || q.Sending != 0 || !got {
			t.Fatal("a full service and a matching filter are independent facts")
		}
		changed := append([]Target(nil), targets...)
		changed[0].Port++
		next, err := Forecast(tx, changed, ws, sid, receiverID)
		must(t, err)
		if next.Binding == q.Binding || next.Route.Enabled || next.Route.MinSeverity != "high" ||
			next.Pending != q.Pending || changes(t, tx) != before {
			t.Fatal("changed receiver retained settings or altered the history")
		}
		// Only a real enqueue records a dropped message at capacity.
		report, err := Status(tx, targets, ws, sid)
		must(t, err)
		if report.Dropped != 0 {
			t.Fatal("forecast recorded a drop")
		}
		must(t, Enqueue(tx, targets, ws, sid, incident(1)))
		report, err = Status(tx, targets, ws, sid)
		must(t, err)
		if report.Dropped != 1 || report.Pending != q.Pending {
			t.Fatal("full queue did not account for dropped incident")
		}
	})
}
