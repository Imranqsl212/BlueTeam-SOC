package app

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
)

func TestServiceChangesSeparatedAndLate(t *testing.T) {
	f := liveFixture(t, "app")
	const w = serviceTestSpace
	const path = "services/shop/changes"
	other := shopDefinition()
	other.ID = "other"
	f.call(w, "services", other, 200, nil)
	f.setup("svc-other")
	fetch := func(workspace, sid string) serviceChange {
		t.Helper()
		var result serviceChange
		f.call(workspace, "services/"+sid+"/changes?minutes=3", nil, 200, &result)
		start, e1 := time.Parse(time.RFC3339Nano, result.From)
		end, e2 := time.Parse(time.RFC3339Nano, result.To)
		if len(result.Revision) != 64 || e1 != nil || e2 != nil || end.Sub(start) != 3*time.Minute-time.Nanosecond {
			t.Fatal(result)
		}
		return result
	}
	initial := fetch(w, "shop")
	adjacent, elsewhere := fetch(w, "other"), fetch("svc-other", "shop")
	if adjacent.Revision == initial.Revision || elsewhere.Revision == initial.Revision {
		t.Fatal("shared revisions")
	}
	f.follow("app", serviceexample.Control(time.Now().Add(-time.Second)), 20)
	var detail serviceDetail
	f.call(w, "services/shop", nil, 200, &detail)
	if detail.Revision == initial.Revision || detail.Revision != fetch(w, "shop").Revision {
		t.Fatal("expected same revision as detail")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	type result struct {
		change serviceChange
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		change, err := f.s.serviceChanges(ctx, w, "shop", url.Values{"since": {detail.Revision}})
		ch <- result{change, err}
	}()
	select {
	case <-time.After(35 * time.Millisecond):
	case r := <-ch:
		t.Fatal("returned early", r)
	}
	// The only connection must be available between polls.
	if err := f.s.transaction(ctx, func(tx *sql.Tx) error { return tx.QueryRowContext(ctx, "SELECT 1").Scan(new(int)) }); err != nil {
		t.Fatal(err)
	}
	f.follow("app", serviceexample.Control(time.Now().Add(-time.Hour)), 20)
	r := <-ch
	if r.err != nil || r.change.Revision == detail.Revision || r.change.Revision != fetch(w, "shop").Revision {
		t.Fatal("late arrival lost", r)
	}
	if adjacent.Revision != fetch(w, "other").Revision || elsewhere.Revision != fetch("svc-other", "shop").Revision {
		t.Fatal("another service changed")
	}
	f.call(w, "services/missing/changes", nil, 404, nil)
	f.call(Demo, path, nil, 404, nil)
	for _, suffix := range []string{"?since=", "?since=bad", "?minutes=0", "?minutes=1&minutes=3", "?unrelated=3", "?since=" + initial.Revision + "&since=" + initial.Revision} {
		f.call(w, path+suffix, nil, 400, nil)
	}
	if f.s.serviceWatches.active.Load() != 0 {
		t.Fatal("watcher leaked")
	}
}

func TestServiceChangesCancelAndCapacity(t *testing.T) {
	f := liveFixture(t, "nginx")
	const w = serviceTestSpace
	first, err := f.s.serviceChanges(t.Context(), w, "shop", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	out, err := f.s.serviceChanges(ctx, w, "shop", url.Values{"since": {first.Revision}})
	if !errors.Is(err, context.DeadlineExceeded) || out.Revision != "" || f.s.serviceWatches.active.Load() != 0 {
		t.Fatal(out, err)
	}
	f.s.serviceWatches.active.Store(128)
	if _, err = f.s.serviceChanges(t.Context(), w, "shop", nil); err == nil || f.s.serviceWatches.active.Load() != 128 {
		t.Fatal("unbounded watchers")
	}
}
