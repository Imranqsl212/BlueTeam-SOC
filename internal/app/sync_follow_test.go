package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFollowFileResumesWhenSourceAppears(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "incoming.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	parent, child, _ := syncRows(t)
	input := parent + "\n" + child + "\n"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	committed := make(chan SyncFollowStatus, 1)
	var created bool
	err := s.FollowFile(ctx, path, "sysmon", "follow-appears", 2, 100*time.Millisecond, func(status SyncFollowStatus) {
		if status.State == "unavailable" && !created {
			created = true
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Errorf("create followed source: %v", err)
			}
		}
		if status.Report.Committed {
			select {
			case committed <- status:
			default:
			}
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after committed source, got %v", err)
	}
	if !created {
		t.Fatal("missing path was not reported unavailable")
	}
	select {
	case status := <-committed:
		if !status.Report.Committed || status.Report.Before != 0 || status.Report.Through != 2 || status.Report.Summary.Accepted != 2 {
			t.Fatalf("unexpected committed report: %+v", status)
		}
		checkSync(t, s, status.Report.Workspace, input, 2, 1, 1)
	default:
		t.Fatal("source appearance did not resume ingestion")
	}
}

func TestFollowFileCancellationDoesNotCommitNextPage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "incoming.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	parent, child, _ := syncRows(t)
	prefix := parent + "\n"
	input := prefix + child + "\n"
	syncWrite(t, path, input)
	ctx, cancel := context.WithCancel(t.Context())
	commits := 0
	err := s.FollowFile(ctx, path, "sysmon", "follow-cancel", 1, 100*time.Millisecond, func(status SyncFollowStatus) {
		if status.Report.Committed {
			commits++
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if commits != 1 {
		t.Fatalf("expected exactly one committed page before cancellation, got %d", commits)
	}
	w := "stream-" + hash(encode([]any{"sysmon", 1, "follow-cancel"}))[:16]
	checkSync(t, s, w, prefix, 1, 0, 1)
}

func TestFollowFilePrefixResetIsNotRetried(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "incoming.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	parent, child, _ := syncRows(t)
	prefix := parent + "\n"
	syncWrite(t, path, prefix+child+"\n")
	ctx, cancel := context.WithCancel(t.Context())
	err := s.FollowFile(ctx, path, "sysmon", "follow-reset", 1, 100*time.Millisecond, func(status SyncFollowStatus) {
		if status.Report.Committed {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected initial cancellation, got %v", err)
	}

	reset := strings.Replace(prefix+child+"\n", "LAB-WIN-09", "LAB-WIN-10", 1)
	syncWrite(t, path, reset)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	var unavailable int
	err = s.FollowFile(ctx, path, "sysmon", "follow-reset", 1, 100*time.Millisecond, func(status SyncFollowStatus) {
		if status.State == "unavailable" {
			unavailable++
		}
	})
	if err == nil || !strings.Contains(err.Error(), "prefix") {
		t.Fatalf("prefix reset should fail immediately without retry: %v", err)
	}
	if unavailable != 0 {
		t.Fatalf("prefix reset was misclassified as temporary unavailability %d times", unavailable)
	}
	w := "stream-" + hash(encode([]any{"sysmon", 1, "follow-reset"}))[:16]
	checkSync(t, s, w, prefix, 1, 0, 1)
}
