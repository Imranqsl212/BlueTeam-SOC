package app

import (
	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Changes in arrival order may alter the evidence around an alert, but should
// never multiply the stored traces of independent Sigma predicate checks.
func TestIncrementalImportPreservesTraceCoverage(t *testing.T) {
	s := automationStore(t)
	const w = "local-late"
	parts := strings.Split(strings.TrimSpace(s.Seed.Data), "\n")
	slices.Reverse(parts)
	for _, line := range parts {
		automationImport(t, s, w, line)
	}
	automationImport(t, s, w, s.Seed.Data)
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		ev, err := events(tx, w)
		if err != nil {
			return err
		}
		if len(ev) != 8 {
			t.Fatal("expected the complete sample")
		}
		r, err := detect.Parse(s.Seed.A)
		if err != nil {
			return err
		}
		full := evaluate(r, ev)
		stored, err := readRows[Evaluation](tx, "SELECT data FROM runs WHERE w=?", w)
		if err != nil {
			return err
		}
		if len(stored) != len(ev) {
			t.Fatalf("expected one run per accepted batch, got %d", len(stored))
		}
		expected := map[string]model.Event{}
		for _, e := range ev {
			expected[e.ID] = e
		}
		for _, batch := range stored {
			if len(batch.Traces) != 1 {
				t.Fatalf("one-event append rewrote %d traces", len(batch.Traces))
			}
			for id, trace := range batch.Traces {
				event, ok := expected[id]
				if !ok || encode(trace) != encode(full.Traces[id]) || batch.Snapshot != hash(encode([]model.Event{event})) || batch.Digest != full.Digest || batch.Mapping != full.Mapping || batch.Engine != full.Engine || batch.At == "" {
					t.Fatal("lost or altered trace", id)
				}
				if !slices.Equal(batch.Matches, evaluate(r, []model.Event{event}).Matches) {
					t.Fatal("wrong batch matches", id)
				}
				delete(expected, id)
			}
		}
		incidents, err := cases(tx, w)
		if err != nil {
			return err
		}
		if len(incidents) != 1 || !slices.Equal(incidents[0].EventIDs, []string{"e01", "e02", "e03", "e04", "e05", "e06", "e07", "e08"}) {
			t.Fatal("incomplete or misordered late case context")
		}
		var got []string
		for _, c := range incidents {
			for _, a := range c.Alerts {
				got = append(got, a.EventID)
			}
		}
		slices.Sort(got)
		if len(expected) != 0 || !slices.Equal(got, []string{"e03", "e04", "e06"}) {
			t.Fatalf("trace or alert mismatch %v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStorageExhaustionRejectsWholeBatchAndAllowsRetry(t *testing.T) {
	s := automationStore(t)
	const w = "local-small"
	automationImport(t, s, w, s.Seed.Data)
	var pages int
	if err := s.DB.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	limit := func(n int) {
		t.Helper()
		var got int
		if err := s.DB.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", n)).Scan(&got); err != nil || got != n {
			t.Fatal("setting storage limit", err)
		}
	}
	var lines strings.Builder
	for i := range 60 {
		fmt.Fprintf(&lines, "{\"id\":\"new-%d\",\"ts\":\"2026-04-10T09:00:00Z\",\"kind\":\"login\",\"padding\":\"%s\"}\n", i, strings.Repeat("q", 1024))
	}
	body := obj{"source": "demo-win-01", "host": "LAB-01", "product": "windows", "user": "demo-analyst", "data": lines.String(), "append": true}
	invoke := func(want, n int) {
		t.Helper()
		rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), w, "POST", "imports", "", body)
		if rec.Code != want {
			t.Fatalf("status %d: %.90s", rec.Code, rec.Body.String())
		}
		for _, table := range []string{"events", "originals"} {
			var got int
			if err := s.DB.QueryRow("SELECT count(*) FROM "+table+" WHERE w=?", w).Scan(&got); err != nil || got != n {
				t.Fatal(table, got, n, err)
			}
		}
	}
	limit(pages)
	invoke(507, 8)
	limit(pages + 256)
	invoke(200, 68)
	invoke(200, 68)
}
