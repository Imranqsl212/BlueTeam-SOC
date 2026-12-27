package app

import (
	"path/filepath"
	"testing"
)

// One idle poll occurs every 250 ms per open dashboard. Keep the benchmark
// at the HTTP batch limit, including its SQLite query and cursor check.
func BenchmarkLivePoll(b *testing.B) {
	s := snapshotFixture(b, filepath.Join(b.TempDir(), "idle.db"))
	cursor, err := s.LiveCursor(b.Context(), Demo)
	if err != nil {
		b.Fatal(err)
	}
	head, err := parseLiveCursor(cursor)
	if err != nil || head.rowID < 8 {
		b.Fatal("missing sample", err)
	}
	for _, n := range []struct {
		name string
		rows int64
	}{{"idle", 0}, {"one", 1}, {"replay", 8}} {
		b.Run(n.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				page, err := s.readLiveBatch(b.Context(), Demo, head.rowID-n.rows, 100)
				if err != nil || len(page) != int(n.rows) {
					b.Fatal(err, len(page))
				}
			}
		})
	}
}

func TestLivePollEmptyAndBacklog(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "poll.db"))
	ctx := t.Context()
	// Extend the page past the initial reservation and ensure the replay
	// preserves the first eight events, with alerts on the original IDs only.
	originals, err := s.readLiveBatch(ctx, Demo, 0, 8)
	if err != nil || len(originals) != 8 {
		t.Fatal("seed", err)
	}
	_, err = s.DB.Exec("INSERT INTO events(w,id,ts,hash,data) SELECT w,'more-'||id,ts,hash,json_set(data,'$.id','more-'||id) FROM events WHERE w=? ORDER BY rowid", Demo)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.readLiveBatch(ctx, Demo, 0, 100)
	if err != nil || len(all) != 16 {
		t.Fatal("backlog", err, len(all))
	}
	for i, first := range originals {
		if first.Cursor != all[i].Cursor || len(first.Alerts) != len(all[i].Alerts) || all[i+8].Event.ID != "more-"+first.Event.ID || len(all[i+8].Alerts) != 0 {
			t.Fatal("mixed pages", i)
		}
	}
	last, err := parseLiveCursor(all[15].Cursor)
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.readLiveBatch(ctx, Demo, last.rowID, 100)
	if err != nil || len(idle) != 0 || cap(idle) != 0 {
		t.Fatal("idle poll reserved events", err, len(idle), cap(idle))
	}
}
