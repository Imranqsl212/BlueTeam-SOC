package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/team"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTeamFleetOptIn(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store := snapshotFixture(t, filepath.Join(dir, "projection.db"))
	w := "fleet-opt-in"
	if err := store.CheckFleetMode(ctx, w, true, true, nil); !errors.Is(err, team.ErrDenied) {
		t.Fatal(err)
	}
	policyPath := filepath.Join(dir, "role.json")
	if err := os.WriteFile(policyPath, []byte(encode([]obj{{"id": "lab-admin", "role": "admin", "token_sha256": hash(uid()), "workspaces": []string{w}}})), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CheckFleetMode(ctx, w, true, false, policy); !errors.Is(err, errProjection) {
		t.Fatal("secondary created an unpaired projection", err)
	}
	if err := store.CheckFleetMode(ctx, w, true, true, policy); err != nil {
		t.Fatal(err)
	}
	if _, err = store.EnableFleet(ctx, filepath.Join(dir, "receiver"), w, "127.0.0.1", "https://127.0.0.1:9443", ""); err == nil {
		t.Fatal("live receiver accepted a legacy registry")
	}
	if _, err = store.EnableIndexedFleet(ctx, filepath.Join(dir, "receiver"), w, "127.0.0.1", "https://127.0.0.1:9443", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckFleetMode(ctx, w, false, false, nil); !errors.Is(err, errProjection) {
		t.Fatal("served live evidence without Team", err)
	}
	if err := store.CheckFleetMode(ctx, w, true, false, policy); err != nil {
		t.Fatal(err)
	}
}

func TestRecentIngestionWindowIsBoundedAndScoped(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "feed.db"))
	health, err := s.ingestionHealthReport(t.Context(), Demo, 2)
	if err != nil || len(health.Recent) != 2 {
		t.Fatal(health, err)
	}
	for i, row := range health.Recent {
		for _, field := range []string{"attrs", "raw", "original", "user"} {
			if _, present := row[field]; present {
				t.Fatalf("unrequested field %s", field)
			}
		}
		var id, raw string
		var rowID int64
		if err := s.DB.QueryRow("SELECT rowid,id,data FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1 OFFSET ?", Demo, i).Scan(&rowID, &id, &raw); err != nil {
			t.Fatal(err)
		}
		if row["id"] != id || row["workspace"] != Demo || i == 0 && health.Cursor != encodeLiveCursor(rowID, raw) {
			t.Fatal("window and cursor diverged")
		}
	}
	plain, err := s.IngestionHealthReport(t.Context(), Demo)
	if err != nil || plain.Recent != nil {
		t.Fatal("default report should remain compact")
	}
}
