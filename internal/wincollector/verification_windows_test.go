package wincollector

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
	"golang.org/x/sys/windows"
)

// Init and verify must not call even a single Host method. This host has
// no native data sources and fails immediately on any sampling attempt.
type noSampling struct{ t *testing.T }

func (n noSampling) Open(uint32) (Probe, error) {
	n.t.Fatal("a one-shot command tried to open a process")
	return nil, nil
}
func (n noSampling) Metrics(bool, string) Metrics {
	n.t.Fatal("a one-shot command tried to read host metrics")
	return Metrics{}
}

func TestWindowsOneShotMarkersWithoutSampling(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "synthetic device state")
	id := strings.Repeat("b", 32)
	host := noSampling{t}
	init := []string{"--init", "--state", dir, "--device-id", id, "--device-alias", "fixture", "--max-bytes", "8388608"}
	verify := []string{"--verify", "--reliable", "--state", dir, "--max-bytes", "8388608"}
	if err := Run(t.Context(), init, host); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := privatefs.ReadFile(filepath.Join(dir, name), 4096)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	original := read("spool.jsonl")
	held, err := privatefs.TryLock(filepath.Join(dir, "collector.lock"))
	if err != nil {
		t.Fatal(err)
	}
	err = Run(t.Context(), verify, host)
	if closeErr := held.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatal("expected contention on the collector lock", err)
	}
	if !bytes.Equal(original, read("spool.jsonl")) || string(read("sequence")) != "1\n" {
		t.Fatal("a rejected invocation changed private state")
	}
	if err := Run(t.Context(), verify, host); err != nil {
		t.Fatal(err)
	}
	spool := read("spool.jsonl")
	lines := bytes.Split(spool, []byte("\n"))
	if len(lines) != 3 || len(lines[2]) != 0 || !bytes.HasPrefix(spool, original) || string(read("sequence")) != "2\n" {
		t.Fatal("expected exactly two markers")
	}
	for i, kind := range []string{"endpoint_registration", "connection_test"} {
		var row map[string]any
		if json.Unmarshal(lines[i], &row) != nil || row["kind"] != kind || row["sequence"] != float64(i+1) || row["device_id"] != id || row["host_alias"] != "fixture" || row["schema"] != float64(1) {
			t.Fatalf("invalid marker %d", i)
		}
		if i == 0 {
			if row["os"] != "windows" || row["arch"] != runtime.GOARCH || row["collector_version"] == nil {
				t.Fatal("registration platform mismatch")
			}
			for _, k := range []string{"os", "arch", "collector_version"} {
				delete(row, k)
			}
		}
		if _, ok := row["observed_unix_ms"].(float64); !ok || len(row) != 6 {
			t.Fatalf("unexpected telemetry fields on marker %d", i)
		}
	}
}
