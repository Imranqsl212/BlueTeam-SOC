//go:build darwin || linux || windows

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
)

// This fixture never asks the runtime for a host sample.
func windowsFixture() (time.Time, metrics) {
	return time.Unix(1_800_000_000, 123456789).UTC(), metrics{
		OS: "windows", Arch: "amd64", CPUs: 2, Goroutines: 1, Heap: 8192,
	}
}

func TestWindowsFixturePrivateQueueAndLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "health.jsonl")
	noSample := func() (time.Time, metrics) {
		t.Fatal("unexpected observation")
		return time.Time{}, metrics{}
	}
	if err := run([]string{"-queue", path, "-status"}, io.Discard, io.Discard, noSample); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("status created a state directory")
	}
	if err := run([]string{"-queue", path, "-collect", "-host-alias", "training"}, io.Discard, io.Discard, windowsFixture); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + ".lock"} {
		if err := privatefs.CheckFile(name); err != nil {
			t.Fatalf("expected private file: %v", err)
		}
	}
	first, report, err := readQueue(path)
	if err != nil || report.Records != 1 || !bytes.Contains(first, []byte(`"os":"windows"`)) {
		t.Fatalf("invalid queue: %+v, %v", report, err)
	}
	lock, err := lockQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := enqueue(path, "training", noSample); err == nil {
		t.Fatal("concurrent writer was allowed")
	}
	if err := run([]string{"-queue", path, "-status"}, io.Discard, io.Discard, noSample); err != nil {
		t.Fatalf("read-only status blocked by writer: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if retry, err := enqueue(path, "training", windowsFixture); err != nil || !retry.Duplicate || retry.Appended {
		t.Fatalf("retry changed queue: %+v, %v", retry, err)
	}
	if next, err := enqueue(path, "training", func() (time.Time, metrics) {
		at, m := windowsFixture()
		return at.Add(time.Minute), m
	}); err != nil || !next.Appended || next.Records != 2 {
		t.Fatalf("replacement failed: %+v, %v", next, err)
	}
	if records, _, err := readQueue(path); err != nil || !bytes.HasPrefix(records, first) {
		t.Fatalf("replacement lost prior bytes: %v", err)
	}
}

func TestQueueRefusesOversizedPartialAndLinkedFilesBeforeSampling(t *testing.T) {
	for _, kind := range []string{"oversized", "partial", "queue link", "lock link"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state", "health.jsonl")
			if err := privatefs.Mkdir(filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
			var data []byte
			switch kind {
			case "oversized":
				data = make([]byte, maxBytes+1)
			case "partial":
				data = []byte(`{"id":"unfinished"`)
			case "lock link":
				path += ".lock"
			}
			if err := privatefs.WriteFile(path, data); err != nil {
				t.Fatal(err)
			}
			if kind == "queue link" || kind == "lock link" {
				if err := os.Link(path, path+".other"); err != nil {
					t.Fatal(err)
				}
			}
			_, err := enqueue(filepath.Join(filepath.Dir(path), "health.jsonl"), "training", func() (time.Time, metrics) {
				t.Fatal("observed before validating state")
				return time.Time{}, metrics{}
			})
			if err == nil {
				t.Fatal("accepted unsafe queue state")
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("unsafe state was changed: %v", err)
			}
		})
	}
}
