package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func liveNext(t *testing.T, sub LiveSubscription) LiveEvent {
	t.Helper()
	select {
	case event, ok := <-sub.Events:
		if !ok {
			t.Fatal("live event channel closed early")
		}
		return event
	case err := <-sub.Errors:
		t.Fatalf("live stream failed before event: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live event")
	}
	return LiveEvent{}
}

func liveError(t *testing.T, sub LiveSubscription) error {
	t.Helper()
	select {
	case err, ok := <-sub.Errors:
		if !ok {
			t.Fatal("live error channel closed without result")
		}
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live stream termination")
	}
	return nil
}

func TestLiveReplayResumeWorkspaceAndAlerts(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub, err := s.SubscribeLive(ctx, Demo, LiveOptions{PollInterval: 10 * time.Millisecond, Batch: 8, Buffer: 8}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := make([]LiveEvent, 0, 3)
	for len(seen) < 3 {
		seen = append(seen, liveNext(t, sub))
	}
	for i, event := range seen {
		if event.Event.Workspace != Demo {
			t.Fatalf("event escaped workspace at %d: %+v", i, event.Event)
		}
		parsed, err := parseLiveCursor(event.Cursor)
		if err != nil || parsed.rowID <= 0 {
			t.Fatalf("invalid opaque cursor %q: %v", event.Cursor, err)
		}
		if i > 0 {
			before, _ := parseLiveCursor(seen[i-1].Cursor)
			if parsed.rowID <= before.rowID {
				t.Fatal("live cursors are not monotonic")
			}
		}
	}
	resumeCtx, stop := context.WithCancel(t.Context())
	defer stop()
	resumed, err := s.SubscribeLive(resumeCtx, Demo, LiveOptions{After: seen[2].Cursor, PollInterval: 10 * time.Millisecond, Batch: 8, Buffer: 8}, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := liveNext(t, resumed)
	if next.Event.ID == seen[2].Event.ID {
		t.Fatal("resume replayed the acknowledged event")
	}
	if next.Event.Workspace != Demo {
		t.Fatal("resume crossed workspace scope")
	}
	allCtx, allStop := context.WithCancel(t.Context())
	defer allStop()
	all, err := s.SubscribeLive(allCtx, Demo, LiveOptions{PollInterval: 10 * time.Millisecond, Batch: 8, Buffer: 8}, nil)
	if err != nil {
		t.Fatal(err)
	}
	alerted := map[string]int{}
	for i := 0; i < 8; i++ {
		event := liveNext(t, all)
		alerted[event.Event.ID] = len(event.Alerts)
		for _, alert := range event.Alerts {
			if alert.EventID != event.Event.ID {
				t.Fatalf("alert lacks matching supporting event: %+v / %+v", alert, event.Event)
			}
		}
	}
	if alerted["e03"] != 1 || alerted["e04"] != 1 || alerted["e06"] != 1 {
		t.Fatalf("live envelopes lost generated alerts: %+v", alerted)
	}
}

func TestLiveBoundsCancellationAndRevocation(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))

	slow, err := s.SubscribeLive(t.Context(), Demo, LiveOptions{PollInterval: 10 * time.Millisecond, Batch: 8, Buffer: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := liveError(t, slow); !errors.Is(err, ErrLiveSlowConsumer) {
		t.Fatalf("slow consumer was not bounded: %v", err)
	}

	revoked := errors.New("fixture grant revoked")
	var checks atomic.Int32
	guard := func(context.Context, string) error {
		if checks.Add(1) >= 4 {
			return revoked
		}
		return nil
	}
	guarded, err := s.SubscribeLive(t.Context(), Demo, LiveOptions{PollInterval: 10 * time.Millisecond, Batch: 8, Buffer: 8}, guard)
	if err != nil {
		t.Fatal(err)
	}
	_ = liveNext(t, guarded)
	if err := liveError(t, guarded); !errors.Is(err, revoked) {
		t.Fatalf("revocation did not stop delivery: %v", err)
	}
	if _, ok := <-guarded.Events; ok {
		t.Fatal("event delivery continued after revocation")
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cursor, err := s.LiveCursor(t.Context(), Demo)
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.SubscribeLive(cancelled, Demo, LiveOptions{After: cursor, PollInterval: 10 * time.Millisecond, Batch: 2, Buffer: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := liveError(t, idle); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel did not terminate live stream: %v", err)
	}
	for _, bad := range []string{
		"-1", "01", "x", "9223372036854775808", "1.",
		"1." + strings.Repeat("a", 64) + ".extra",
		"1." + strings.Repeat("a", 65),
	} {
		if _, err := s.SubscribeLive(t.Context(), Demo, LiveOptions{After: bad}, nil); err == nil {
			t.Fatalf("accepted invalid cursor %q", bad)
		}
	}
	if _, err := s.SubscribeLive(t.Context(), Demo, LiveOptions{After: encodeLiveCursor(999999, "missing")}, nil); !errors.Is(err, ErrLiveCursorReset) {
		t.Fatalf("foreign or restored cursor did not require a reset: %v", err)
	}
	var existingRow int64
	if err := s.DB.QueryRow(`SELECT rowid FROM events WHERE w=? ORDER BY rowid LIMIT 1`, Demo).Scan(&existingRow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubscribeLive(t.Context(), Demo, LiveOptions{After: encodeLiveCursor(existingRow, "different restored evidence")}, nil); !errors.Is(err, ErrLiveCursorReset) {
		t.Fatalf("content-reused row cursor did not require a reset: %v", err)
	}
}

func TestLiveObservesCommitFromSeparateStore(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "shared.db")
	reader := snapshotFixture(t, db)
	parent, child, _ := syncRows(t)
	path := filepath.Join(dir, "source.jsonl")
	if err := os.WriteFile(path, []byte(parent+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := reader.SyncFile(t.Context(), path, "sysmon", "live-cross-process", 1, true)
	if err != nil || !first.Committed {
		t.Fatalf("initial sync: %+v %v", first, err)
	}
	cursor, err := reader.LiveCursor(t.Context(), first.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub, err := reader.SubscribeLive(ctx, first.Workspace, LiveOptions{After: cursor, PollInterval: 10 * time.Millisecond, Batch: 4, Buffer: 4}, nil)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := Open(db, reader.Seed, false)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.DB.Close()
	if err := os.WriteFile(path, []byte(parent+"\n"+child+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := writer.SyncFile(t.Context(), path, "sysmon", "live-cross-process", 1, true)
	if err != nil || !second.Committed || second.Summary.Accepted != 1 {
		t.Fatalf("second-process sync: %+v %v", second, err)
	}
	event := liveNext(t, sub)
	if event.Event.ID == "" || event.Event.Workspace != first.Workspace || len(event.Alerts) != 1 || event.Alerts[0].EventID != event.Event.ID {
		t.Fatalf("separate commit did not produce live detection envelope: %+v", event)
	}
}
