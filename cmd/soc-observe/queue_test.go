//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQueueRetryIsIdempotentAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.jsonl")
	at := clock.UTC().Round(0)
	observe := func() (time.Time, metrics) { return at, fixture }
	first, err := enqueue(path, "station-9", observe)
	if err != nil || !first.Appended || first.Records != 1 {
		t.Fatalf("first append: %+v, %v", first, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// This simulates a process restart: the second call must derive its result
	// from the persisted queue, not in-memory state.
	retry, err := enqueue(path, "station-9", observe)
	if err != nil || !retry.Duplicate || retry.Appended || retry.Records != 1 {
		t.Fatalf("replayed append: %+v, %v", retry, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("duplicate retry changed queue: %v", err)
	}
}

func TestQueueRejectsPartialCheckpointWithoutMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.jsonl")
	valid, err := line("station-9", clock, fixture)
	if err != nil {
		t.Fatal(err)
	}
	// A torn final record must remain visible for operator recovery. Never
	// truncate it or silently turn the queue into an empty checkpoint.
	partial := append(bytes.TrimSuffix(valid, []byte{'\n'}), []byte(`{"id":"incomplete`)...)
	if err := os.WriteFile(path, partial, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readQueue(path); err == nil {
		t.Fatal("accepted partial queue record")
	}
	if _, err := enqueue(path, "station-9", func() (time.Time, metrics) { return clock.Add(time.Hour), fixture }); err == nil {
		t.Fatal("appended onto partial checkpoint")
	}
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(current, partial) {
		t.Fatalf("partial checkpoint was modified: %v", err)
	}
}

func TestEmptyCheckpointAndDirectorySync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "health.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	data, status, err := readQueue(path)
	if err != nil || len(data) != 0 || status.Records != 0 {
		t.Fatalf("empty queue: %d bytes, %+v, %v", len(data), status, err)
	}
	if err := syncDirectory(dir); err != nil {
		t.Fatalf("sync parent directory: %v", err)
	}
	if _, err := enqueue(path, "station-9", func() (time.Time, metrics) { return clock, fixture }); err != nil {
		t.Fatal(err)
	}
}
