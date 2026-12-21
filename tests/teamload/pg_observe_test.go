package main

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPostgresObserverBoundsAndSeparatesMissingSamples(t *testing.T) {
	var h pgWaitHistory
	for i := range 90 {
		s := pgWaitSample{At: int64(i) * time.Second.Microseconds(), Status: "observed", Counts: &pgActivity{Active: 1, Waiting: 1, IO: 1}}
		switch i {
		case 33:
			s.Status, s.Counts = "skipped_pool_busy", nil
		case 79:
			s.Status, s.Counts = "timeout", nil
		}
		h.add(s)
	}
	report := h.report(88 * time.Second.Microseconds())
	samples := report["samples"].([]pgWaitSample)
	if len(samples) != 59 || samples[0].At != 30*time.Second.Microseconds() || samples[58].At != 88*time.Second.Microseconds() ||
		report["observed"] != 57 || report["skipped"] != 1 || report["failed"] != 1 || samples[3].Counts != nil || samples[49].Counts != nil {
		t.Fatal("observer overwrote the cutoff or included a missing sample as a measurement")
	}
	if got := h.report(151 * time.Second.Microseconds())["samples"].([]pgWaitSample); len(got) != 0 {
		t.Fatal("expired observations leaked into the report")
	}
}

func TestPostgresObserverLeavesSpareCapacityAndRedactsErrors(t *testing.T) {
	// SQLite has no PostgreSQL activity views. Use that predictable failure
	// to verify that a database error cannot supply arbitrary report text.
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	held, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	row := samplePostgres(t.Context(), start, db)
	if row.Status != "skipped_pool_busy" || row.Idle != 1 || row.InUse != 1 || row.Counts != nil {
		t.Fatal("observer used the last idle connection")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	row = samplePostgres(t.Context(), start, db)
	data, err := json.Marshal(row)
	if err != nil || row.Status != "unavailable" || row.Counts != nil || strings.Contains(string(data), "pg_catalog") ||
		strings.Contains(string(data), "no such table") || db.Stats().MaxOpenConnections != 2 {
		t.Fatal("observer did not isolate a failed read")
	}
	out := object{"status": "FAIL"}
	observePostgres(t.Context(), start, nil, out)()
	if len(out) != 1 || out["status"] != "FAIL" {
		t.Fatal("missing pool affected the trial")
	}
}
