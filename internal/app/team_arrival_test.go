package app

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestTeamArrivalIndexOnExistingProjection(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "replay.db"))
	ctx := t.Context()
	before, err := s.LiveCursor(ctx, Demo)
	if err != nil || before == "0" {
		t.Fatal("expected populated cursor", err)
	}
	all, err := s.readLiveBatch(ctx, Demo, 0, 256)
	if err != nil || len(all) < 2 {
		t.Fatal("missing initial events", err)
	}
	// Simulate a populated projection from a release without this index.
	if _, err := s.DB.Exec("CREATE TABLE team_projection(w TEXT PRIMARY KEY,position INTEGER); INSERT INTO team_projection SELECT w,count(*) FROM events GROUP BY w"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.transaction(ctx, func(tx *sql.Tx) error { return installProjection(tx, Demo, false) }); err != nil {
			t.Fatal(err)
		}
	}
	checkArrivalPlan(t, s, "SELECT rowid,data FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1", Demo)
	checkArrivalPlan(t, s, "SELECT rowid,data FROM events WHERE w=? AND rowid>? ORDER BY rowid LIMIT ?", Demo, 1, 32)
	after, err := s.LiveCursor(ctx, Demo)
	if err != nil || after != before {
		t.Fatal("index changed the cursor", err)
	}
	cursor, err := parseLiveCursor(all[len(all)-2].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	tail, err := s.readLiveBatch(ctx, Demo, cursor.rowID, 32)
	if err != nil || len(tail) != 1 || tail[0].Cursor != before || tail[0].Event.ID != all[len(all)-1].Event.ID {
		t.Fatal("incorrect resume point", err)
	}
}

func checkArrivalPlan(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(details, " ")
	if !strings.Contains(plan, "team_event_arrival") || strings.Contains(plan, "TEMP B-TREE") || len(args) > 1 && !strings.Contains(plan, "rowid>?") {
		t.Errorf("expected an ordered seek, got %s", plan)
	}
}
