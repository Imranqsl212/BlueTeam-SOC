package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveEditPinsProjectionUntilDecision(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "projection.db"))
	var id string
	if err := s.DB.QueryRow("SELECT id FROM incidents WHERE w=? LIMIT 1", Demo).Scan(&id); err != nil {
		t.Fatal(err)
	}

	// Block the Team transaction at connection checkout. No Team SQL runs,
	// so this exercises the lock ordering without requiring a server.
	pool, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	held, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, teamContext{}, session{db: pool, actor: "analyst", live: true})
	req := httptest.NewRequestWithContext(ctx, "PATCH", "/api/v1/cases/"+id, strings.NewReader(`{"version":1}`))
	done := make(chan error, 1)
	go func() {
		_, err := s.updateTeam(req, Demo)
		done <- err
	}()
	for pool.Stats().WaitCount == 0 {
		select {
		case err := <-done:
			t.Fatalf("edit returned before Team checkout: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if s.DB.Stats().InUse != 1 {
		t.Error("receiver can append between the evidence read and the decision")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled edit: %v", err)
	}
	if err := s.transaction(t.Context(), func(*sql.Tx) error { return nil }); err != nil {
		t.Fatalf("projection unavailable after cancellation: %v", err)
	}
}
