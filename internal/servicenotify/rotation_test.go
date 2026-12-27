//go:build cgo

package servicenotify

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRotationWrapSkipsPausedAndFutureBindings(t *testing.T) {
	db, targets := fresh(t), fixture(14210)
	for i := range targets {
		targets[i].Port += i
	}
	slices.SortFunc(targets, func(a, b Target) int { return strings.Compare(a.binding(), b.binding()) })
	first, middle, last := targets[0], targets[1], targets[2]
	enableMiddle := func(tx *sql.Tx, enabled bool) {
		must(t, Configure(tx, targets, middle.Workspace, middle.Service, middle.ID, "high", enabled))
	}
	transaction(t, db, func(tx *sql.Tx) {
		for _, dest := range targets {
			must(t, Configure(tx, targets, dest.Workspace, dest.Service, dest.ID, "high", true))
			must(t, Enqueue(tx, targets, dest.Workspace, dest.Service, incident(1)))
		}
		for _, n := range []int{2, 3} {
			must(t, Enqueue(tx, targets, first.Workspace, first.Service, incident(n)))
		}
		enableMiddle(tx, false)
	})
	now := time.Now()
	// Configuration order is deliberately different from binding order.
	d := newWorker(db, []Target{last, first, middle})
	d.clock = func() time.Time { return now }
	expected := []struct {
		dest   Target
		n      int
		status int
	}{
		{first, 1, 202}, {last, 1, 507},
		{first, 2, 202}, // Wrap at the last configured binding.
		{middle, 1, 202},
		{first, 3, 202}, // Wrap past a scheduled retry.
		{last, 1, 202},
	}
	calls := 0
	var retryID string
	d.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if calls >= len(expected) {
			t.Fatal("unexpected delivery during rotation")
		}
		want := expected[calls]
		calls++
		var m receipt
		must(t, json.NewDecoder(r.Body).Decode(&m))
		if r.URL.Port() != fmt.Sprint(want.dest.Port) || m.Workspace != want.dest.Workspace ||
			m.Service != want.dest.Service || m.Receiver != want.dest.ID || m.CaseID != incident(want.n).CaseID ||
			m.DeliveryID != r.Header.Get("Idempotency-Key") {
			t.Fatal("unexpected recipient or message", calls)
		}
		if want.status == 507 {
			retryID = m.DeliveryID
		} else if want.dest == last && m.DeliveryID != retryID {
			t.Fatal("scheduled retry changed identity")
		}
		return &http.Response{StatusCode: want.status, Body: http.NoBody}, nil
	})
	for range 3 {
		step(t, d, true)
	}
	transaction(t, db, func(tx *sql.Tx) { enableMiddle(tx, true) })
	step(t, d, true)
	step(t, d, true)
	step(t, d, false)
	now = now.Add(time.Second)
	step(t, d, true)
	step(t, d, false)
	if calls != len(expected) {
		t.Fatal("incomplete rotation", calls)
	}
}
