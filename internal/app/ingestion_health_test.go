package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIngestionHealthUsesPersistedValues(t *testing.T) {
	dir := t.TempDir()
	s := snapshotFixture(t, filepath.Join(dir, "health.db"))
	demo, err := s.IngestionHealthReport(t.Context(), Demo)
	if err != nil {
		t.Fatal(err)
	}
	if demo.State != "observed" || demo.EventCount != 8 || demo.AlertCount != 3 || demo.SourceLines != nil || demo.Cursor == "0" || demo.LastIngested == "" || demo.TransportLatencyMS == nil || demo.EventDelayMS == nil {
		t.Fatalf("unexpected demo health: %+v", demo)
	}
	if demo.LastSummary.Accepted != 8 {
		t.Fatalf("health lost persisted import summary: %+v", demo.LastSummary)
	}

	parent, _, _ := syncRows(t)
	path := filepath.Join(dir, "source.jsonl")
	if err := os.WriteFile(path, []byte(parent+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sync, err := s.SyncFile(t.Context(), path, "sysmon", "health-source", 1, true)
	if err != nil || !sync.Committed {
		t.Fatalf("sync fixture: %+v %v", sync, err)
	}
	health, err := s.IngestionHealthReport(t.Context(), sync.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if health.State != "checkpointed" || health.EventCount != 1 || health.AlertCount != 0 || health.SourceLines == nil || *health.SourceLines != 1 || health.CommitCount != 1 || health.LastCommit == "" || health.LastSummary.Accepted != 1 {
		t.Fatalf("checkpoint health is not derived from committed state: %+v", health)
	}
	if _, err := time.Parse(time.RFC3339Nano, health.LastCommit); err != nil {
		t.Fatalf("last commit is not UTC time: %q", health.LastCommit)
	}
	if health.TransportLatencyMS == nil || health.EventDelayMS == nil {
		t.Fatal("missing measured ingestion latency")
	}
}

func TestIngestionHealthEmptyWorkspace(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "health.db"))
	if _, err := s.DB.Exec("INSERT INTO spaces VALUES(?,?,?,?,?)", "empty-health", "empty-source", s.Seed.A, s.Seed.B, "{}"); err != nil {
		t.Fatal(err)
	}
	health, err := s.IngestionHealthReport(t.Context(), "empty-health")
	if err != nil {
		t.Fatal(err)
	}
	if health.State != "empty" || health.EventCount != 0 || health.AlertCount != 0 || health.Cursor != "0" || health.SourceLines != nil || health.TransportLatencyMS != nil || health.EventDelayMS != nil || health.LastSummary.Issues == nil {
		t.Fatalf("empty health invented data: %+v", health)
	}
}
