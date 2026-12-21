package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

func TestSearchFiringRuleAndDevice(t *testing.T) {
	db := filepath.Join(t.TempDir(), "search.db")
	s, err := Open(db, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	const (
		device      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		replacement = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		rule        = "training-rule"
		stamp       = "2026-03-10T09:00:00.000000000Z"
	)
	// The alias is reused and another workspace even has identical event IDs.
	// Only one workspace has the requested trigger. Neither the literal rule ID
	// in an attribute nor an adjacent evidence ID is a trigger.
	want := []string{}
	err = s.transaction(t.Context(), func(tx *sql.Tx) error {
		for _, w := range []string{"fleet-a", "fleet-b"} {
			if _, err := tx.Exec("INSERT INTO spaces VALUES(?,?, '', '', '{}')", w, fleetSource); err != nil {
				return err
			}
			c := model.Case{Workspace: w, ID: "incident"}
			for i := 205; i >= 0; i-- {
				id := fmt.Sprintf("%s:%03d", device, i)
				e := model.Event{ID: id, Workspace: w, Source: fleetSource, Host: "reused", Product: "linux", User: "training",
					TS: stamp, Kind: "login", Proc: "p1", Attrs: map[string]any{"device_id": device, "rule_id": rule, "marker": "sYntHETic"}}
				if i == 205 {
					e.ID = replacement + ":205"
					e.Attrs["device_id"] = replacement
				}
				if _, err := tx.Exec("INSERT INTO events VALUES(?,?,?,?,?)", w, e.ID, e.TS, "hash", encode(e)); err != nil {
					return err
				}
				if i == 0 {
					continue
				}
				current := rule
				if w == "fleet-b" {
					current = "different-rule"
				} else if i < 205 {
					want = append(want, id)
				}
				c.Alerts = append(c.Alerts, model.Alert{ID: fmt.Sprint(i), EventID: e.ID, RuleID: current, EvidenceIDs: []string{device + ":000"}})
			}
			c.Alerts = append(c.Alerts, c.Alerts[1])
			if _, err := tx.Exec("INSERT INTO incidents VALUES(?,?,1,?)", w, c.ID, encode(c)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	q := url.Values{"source": {fleetSource}, "rule": {rule}, "device": {device}, "host": {"reused"}, "user": {"training"}, "proc": {"p1"}, "kind": {"login"}, "q": {"synthetic"}, "from": {"2026-03-10T10:00:00+01:00"}, "to": {stamp}}
	page := func(w, filters string) ([]string, string) {
		t.Helper()
		got, err := s.Search(t.Context(), w, filters)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, e := range got.(obj)["events"].([]model.Event) {
			if e.Workspace != w {
				t.Fatal("wrong workspace")
			}
			ids = append(ids, e.ID)
		}
		return ids, got.(obj)["next"].(string)
	}
	for _, filter := range []string{"device=reused", "device=aaa", "source=authenticated", "source=Authenticated-endpoint", "rule=training", "rule=Training-rule", "rule=different-rule", "rule=" + rule + "&id=" + device + ":000", "rule=" + url.QueryEscape("training-rule' OR 1=1"), "rule=" + rule + "&to=2026-03-10T08:59:59.999999999Z"} {
		if ids, cursor := page("fleet-a", filter); len(ids) > 0 || cursor != "" {
			t.Fatalf("%q leaked %d matches", filter, len(ids))
		}
	}
	if ids, _ := page("fleet-b", q.Encode()); len(ids) != 0 {
		t.Fatal("same event IDs in another workspace polluted matches")
	}
	if ids, _ := page("fleet-a", "rule="+rule+"&device="+replacement); !slices.Equal(ids, []string{replacement + ":205"}) {
		t.Fatal(ids)
	}
	if ids, _ := page("fleet-a", "device="+device+"&id="+device+":000"); !slices.Equal(ids, []string{device + ":000"}) {
		t.Fatal("evidence still needs to be discoverable")
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(db, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for i, size := range []int{100, 100, 4} {
		ids, cursor := page("fleet-a", q.Encode())
		if len(ids) != size || i < 2 && cursor != ids[len(ids)-1] || i == 2 && cursor != "" {
			t.Fatalf("page %d has %d rows and cursor %q", i, len(ids), cursor)
		}
		all = append(all, ids...)
		q.Set("cursor", cursor)
	}
	if !slices.Equal(all, want) {
		t.Fatal("same-time pagination lost or duplicated trigger events")
	}
	q.Del("cursor")
	q.Set("order", "desc")
	var reverse []string
	for _, count := range []int{100, 100, 4} {
		ids, next := page("fleet-a", q.Encode())
		if len(ids) != count {
			t.Fatalf("descending page size %d, want %d", len(ids), count)
		}
		reverse = append(reverse, ids...)
		q.Set("cursor", next)
	}
	slices.Reverse(want)
	if !slices.Equal(reverse, want) || q.Get("cursor") != "" {
		t.Fatal("descending pagination lost a trigger")
	}
	t.Log("204 distinct trigger events with equal timestamps, pages 100/100/4; unrelated evidence and replacement device excluded")
}

func TestSearchRejectsAmbiguousFilters(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "validation.db"), Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	for _, q := range []string{"rule=&rule=one", "device=abc&device=def", "source=" + strings.Repeat("s", 513), "from=2026-03-10T09:00:01Z&to=2026-03-10T09:00:00Z", "other=value", "unknown=", "rule=%XY", "order=recent", "order=asc&order=desc"} {
		if _, err := s.Search(t.Context(), "test", q); err == nil {
			t.Errorf("accepted %q", q)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Search(ctx, "test", "q=unused"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSearchPlanUsesRuleTriggersOnce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "plan.db"), Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if _, err = s.DB.Exec(fleetProjection); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		filters url.Values
		plan    string
	}{
		{url.Values{"rule": {"training"}}, "(w=? AND id=?)"},
		{url.Values{"device": {strings.Repeat("c", 32)}}, "fleet_timeline"},
		{url.Values{"kind": {"process_start"}}, "fleet_kind_time"},
	} {
		query, args, err := searchQuery("fleet-training", tc.filters, true)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.DB.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		steps := strings.Join(plan, " | ")
		if !strings.Contains(steps, tc.plan) || strings.Contains(steps, "CORRELATED") {
			t.Fatalf("unexpected scan for %v: %s", tc.filters, steps)
		}
		t.Log(steps)
	}
}
