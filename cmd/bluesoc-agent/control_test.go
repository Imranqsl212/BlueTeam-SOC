package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

func TestPauseAndResumeKeepTheOriginalQueue(t *testing.T) {
	rows := syntheticRow(1, 100) + syntheticRow(4, 200)
	dir := queueFixture(t, rows, "1\n", "5\n")
	var c credentials
	c.Identity.Device = fleet.Device{ID: strings.Repeat("a", 32), Spec: fleet.Spec{OS: platform(), Arch: runtime.GOARCH, Profile: "minimal"}}
	if err := c.persist(dir); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"pause", "pause", "resume", "resume"} {
		if err := run(t.Context(), []string{action, "-state", dir}); err != nil {
			t.Fatal(action, err)
		}
		var out bytes.Buffer
		var fields map[string]any
		if err := reportQueue([]string{"-state", dir}, &out); err != nil || json.Unmarshal(out.Bytes(), &fields) != nil {
			t.Fatal("queue unavailable after", action, err)
		}
		if fields["paused"] != (action == "pause") || fields["pending_records"] != float64(1) ||
			fields["reserved_through"] != float64(5) || fields["unpublished_sequences"] != float64(3) {
			t.Fatal("wrong local state after", action)
		}
		if action == "pause" {
			// This fixture has no usable credentials and cannot reach a receiver.
			if err := run(t.Context(), []string{"flush", "-state", dir}); err == nil || !strings.Contains(err.Error(), "paused") {
				t.Fatal("flush did not honor the durable pause")
			}
		}
	}
	b, err := privatefs.ReadFile(filepath.Join(dir, "collector", "spool.jsonl"), 4096)
	if err != nil || string(b) != rows {
		t.Fatal("pause or resume modified the local evidence")
	}
}

func TestEnrollmentQueueLimitsAndLegacyDefaults(t *testing.T) {
	dir := queueFixture(t, syntheticRow(1, 100), "", "1\n")
	limitPath := filepath.Join(dir, "queue-mib")
	for value, want := range map[string]int{"1\n": 1 << 20, "64\n": 64 << 20} {
		if err := privatefs.WriteFile(limitPath, []byte(value)); err != nil {
			t.Fatal(err)
		}
		r, err := inspectQueue(dir)
		if err != nil || r.Limit != want {
			t.Fatalf("expected queue cap %d, got %d (%v)", want, r.Limit, err)
		}
	}
	for _, value := range []string{"", "0", "65", "1.5", "-2", "+1", "08", "1\n", "0x10", "synthetic-secret"} {
		if err := privatefs.WriteFile(limitPath, []byte(value+"\n")); err != nil {
			t.Fatal(err)
		}
		if _, err := inspectQueue(dir); err == nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatal("invalid queue setting must fail without exposing file contents")
		}
		target := filepath.Join(t.TempDir(), "unused")
		err := run(t.Context(), []string{"enroll", "-state", target, "-queue-mib", value})
		if err == nil || !strings.Contains(err.Error(), "queue-mib") || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatal("expected a sanitized enrollment limit error")
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatal("bad queue option created device state")
		}
	}
}

func TestExpiredGrantAndPlatformAdviceAreLocal(t *testing.T) {
	dir := queueFixture(t, "", "", "0\n")
	path := filepath.Join(dir, "grant.json")
	for _, tc := range []struct{ arch, expires, hint string }{
		{runtime.GOARCH, "2001-01-01T00:00:00Z", "new grant"},
		{"other", "", "architecture"},
	} {
		b, _ := json.Marshal(map[string]string{
			"origin": "https://127.0.0.1:1", "ca_pem": "synthetic-secret", "token": "synthetic-secret",
			"os": platform(), "arch": tc.arch, "expires_at": tc.expires,
		})
		if err := privatefs.WriteFile(path, b); err != nil {
			t.Fatal(err)
		}
		_, err := readGrant(path)
		if err == nil || !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatal("expected local guidance without grant material", tc.hint)
		}
	}
}

func TestPauseCancelsAWaitingTransportAndConfirmsBothWritersStopped(t *testing.T) {
	dir := queueFixture(t, syntheticRow(1, 100), "", "1\n")
	if err := privatefs.WriteFile(filepath.Join(dir, "identity.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	agent, err := privatefs.TryLock(filepath.Join(dir, "agent.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	child, err := privatefs.TryLock(filepath.Join(dir, "collector", "collector.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if err := setPaused(t.Context(), dir, false); err == nil {
		t.Fatal("cannot resume an active device")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	busy, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go watchPause(busy, dir, stop)
	done := make(chan error, 1)
	go func() { done <- setPaused(ctx, dir, true) }()
	<-busy.Done()
	if !errors.Is(context.Cause(busy), errPaused) {
		t.Fatal("pending delivery was not cancelled")
	}
	agent.Close()
	select {
	case <-done:
		t.Fatal("pause confirmed while the companion was still active")
	case <-time.After(150 * time.Millisecond):
	}
	child.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGuardAgainstAccidentalActivationAndForeignSettings(t *testing.T) {
	dir := queueFixture(t, "", "", "0\n")
	for _, args := range [][]string{
		{"run", "-dry-run=false"}, {"run", "-dry-run", "-dry-run=false"},
		{"pause", "-state", dir, "-state", dir},
	} {
		if err := run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "options") {
			t.Fatal("ambiguous local action", args, err)
		}
	}
	if err := privatefs.WriteFile(filepath.Join(dir, "identity.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, "collection-state")
	if err := privatefs.WriteFile(control, []byte("foreign")); err != nil {
		t.Fatal(err)
	}
	if allowActivity(dir) == nil || setPaused(t.Context(), dir, false) == nil || setPaused(t.Context(), dir, true) == nil {
		t.Fatal("cannot interpret or replace a foreign control file")
	}
	if b, err := os.ReadFile(control); err != nil || string(b) != "foreign" {
		t.Fatal("changed an unrelated file")
	}
}

func TestDryRunRejectsCredentialAndInternalFilesWithoutReadingThem(t *testing.T) {
	dir := queueFixture(t, "", "", "0\n")
	var c credentials
	c.Identity.Device = fleet.Device{ID: strings.Repeat("a", 32), Spec: fleet.Spec{OS: platform(), Arch: runtime.GOARCH, Profile: "advanced"}}
	if err := c.persist(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		filepath.Join(dir, "collector", "spool.jsonl"), filepath.Join(dir, "identity.json"),
		filepath.Join(t.TempDir(), "enroll-lab.json"), filepath.Join(t.TempDir(), ".ssh", "config"),
		filepath.Join(t.TempDir(), "lab.PEM"),
	} {
		for _, flag := range []string{"-watch-file", "-system-log", "-package-db"} {
			err := run(t.Context(), []string{"run", "-state", dir, "-process-scope", "single:42", "-dry-run", flag, name})
			if err == nil || strings.Contains(err.Error(), name) {
				t.Fatal("did not reject a restricted input with a sanitized error", flag)
			}
		}
	}
}

func TestCompanionPreflightOnlyInspectsTheSibling(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	path := filepath.Join(dir, "bluesoc-endpoint")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if _, err := companion(exe); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatal("expected a sanitized missing companion error")
	}
	if err := os.WriteFile(path, []byte("synthetic bytes, never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := companion(exe); err != nil || got != path {
		t.Fatal("did not recognize sibling")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := companion(exe); err == nil {
			t.Fatal("accepted a non-executable file")
		}
	}
}

func TestSourceSelectionExcludesDeviceLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows checks resolved handles in the companion")
	}
	dir := t.TempDir()
	device := filepath.Join(dir, "device")
	if err := os.Mkdir(device, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "link")
	if err := os.Symlink(device, alias); err != nil {
		t.Fatal(err)
	}
	c := collection{system: filepath.Join(alias, "notes.log")}
	if c.validateSources(device, false) == nil {
		t.Fatal("followed a link to private agent state")
	}
}
