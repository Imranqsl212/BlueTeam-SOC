package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/team"
)

func TestImpactHistoryAdaptivePagesAndTies(t *testing.T) {
	s := automationStore(t)
	// Force page resizing on the first key. All rows tie at the inclusive
	// bounds, arrive in reverse order and retain exact JSON numbers.
	const stamp = "2026-03-11T12:00:00.001Z"
	var lines strings.Builder
	for i := 520; i > 0; i-- {
		note := "line one\nline two"
		if i == 1 {
			note = strings.Repeat("x", 21<<10)
		}
		fmt.Fprintf(&lines, `{"id":"row-%04d","ts":"%s","kind":"process_start","Image":"Reader.exe","ParentImage":"Desk.exe","note":%q,"n":9007199254740993}`+"\n", i, stamp, note)
	}
	automationImport(t, s, Demo, lines.String())
	var ceiling int64
	var eventsAtStart []model.Event
	if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		if eventsAtStart, err = events(tx, Demo); err != nil {
			return err
		}
		return tx.QueryRow("SELECT max(rowid) FROM events WHERE w=?", Demo).Scan(&ceiling)
	}); err != nil {
		t.Fatal(err)
	}
	// A later insert inside the same time range must not join this scan.
	automationImport(t, s, Demo, `{"id":"row-0001-later","ts":"`+stamp+`","kind":"process_start","Image":"Later.exe"}`+"\n")
	in := ruleimpact.Input{Workspace: Demo, Base: s.Seed.A, Candidate: s.Seed.B, From: stamp, To: stamp, Events: eventsAtStart}
	want, err := ruleimpact.Compare(t.Context(), in)
	if err != nil || want.Total != 520 || want.Status != ruleimpact.Pass {
		t.Fatal("invalid reference", err)
	}
	in.Events = nil
	scope := impactCheck{impactSummary: impactSummary{Workspace: Demo}}
	got, err := s.impactHistory(t.Context(), scope, in, ceiling)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("resized pages changed the snapshot or report", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	pages := 0
	err = s.readImpactPages(ctx, scope, ceiling, "", "~", func(page impactPage) error {
		pages++
		if page.count >= impactPageRows || len(page.data) > impactPageBytes {
			t.Fatal("large row did not resize the page")
		}
		// The single connection is free even while a page is being consumed.
		var one int
		if err := s.DB.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
			t.Fatal("connection held during processing", err)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || pages != 1 {
		t.Fatal("cancellation crossed the page boundary")
	}
	// Resume from scratch. After the first oversized row the remaining
	// short records should fit full pages without admitting the late insert.
	var counts []int
	rows := 0
	at, err := time.Parse(time.RFC3339Nano, stamp)
	projectionCheck(t, err)
	err = s.readImpactPages(t.Context(), scope, ceiling, serviceStamp(at), "~", func(page impactPage) error {
		if page.count > impactPageRows || len(page.data) > impactPageBytes || strings.Contains(page.data, "row-0001-later") {
			t.Fatal("page budget or original snapshot was lost")
		}
		counts = append(counts, page.count)
		rows += page.count
		return nil
	})
	if err != nil || rows != want.Total || !reflect.DeepEqual(counts, []int{64, 128, 256, 72}) {
		t.Fatal("the reader did not recover full pages after the wide row", counts, err)
	}
}

func TestImpactHistoryStopsPrefetchOnFailure(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "nginx", "app")
	rows := apiMinuteRows(time.Now().UTC().Add(-time.Minute), 320, 0, false, 90_000)
	for _, receipt := range f.importSamples(w, "shop", rows, "nginx", "app") {
		if receipt.Accepted != 320 {
			t.Fatal("invalid service sample")
		}
	}
	var ceiling int64
	if err := f.s.DB.QueryRow("SELECT max(rowid) FROM service_events WHERE w=?", w).Scan(&ceiling); err != nil {
		t.Fatal(err)
	}
	in := ruleimpact.Input{Workspace: w, Base: serviceAPIRuleA, Candidate: serviceAPIFilter("/api/orders")}
	scope := impactCheck{impactSummary: impactSummary{Workspace: w, Service: "shop", Environment: "other"}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got, err := f.s.impactHistory(ctx, scope, in, ceiling); !errors.Is(err, team.ErrDenied) || got.Total != 0 {
		t.Fatal("partial service report escaped", err)
	}
	scope.Environment = "production"
	if got, err := f.s.impactHistory(ctx, scope, in, ceiling); err != nil || got.Total != 640 || got.BaseMatches != 320 || got.Status != ruleimpact.Pass {
		t.Fatal("retry after early exit failed", err)
	}
	// A mismatched final key must never skip a later page or report success.
	if _, err := f.s.DB.Exec(`UPDATE events SET data=json_set(data,'$.id','unexpected')
		WHERE w=?1 AND id=(SELECT id FROM service_events WHERE w=?1 ORDER BY ts DESC,id DESC LIMIT 1)`, w); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.impactHistory(ctx, scope, in, ceiling); !errors.Is(err, impactStale) || got.Total != 0 {
		t.Fatal("stale cursor accepted", err)
	}
}
