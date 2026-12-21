package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

// Use a real loopback receiver and the production delivery path. The synthetic
// sink pauses during the first receipt and loses the next reply after commit.
func TestLifecyclePauseAndReplayAtReceiptBoundary(t *testing.T) {
	dir := queueFixture(t, "", "0\n", "131\n")
	sink := filepath.Join(dir, "synthetic-commit")
	var calls atomic.Int32
	interrupted, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, _, c := renewalFixture(t, filepath.Join(t.TempDir(), "receiver"),
		func(_ context.Context, _ fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
			switch calls.Add(1) {
			case 1:
				if len(rows) != 128 {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
				// Publish exactly the durable marker written by pause while
				// waiting for the agent lock. This receipt is still valid.
				err := privatefs.WriteFile(filepath.Join(dir, "collection-state"), []byte("paused\n"))
				return fleet.Receipt{Accepted: len(rows)}, err
			case 2:
				if len(rows) != 1 {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
				if err := privatefs.WriteFile(sink, rows[0]); err != nil {
					return fleet.Receipt{}, err
				}
				cancel()
				return fleet.Receipt{}, fleet.ErrUnavailable
			case 3:
				first, err := privatefs.ReadFile(sink, 4096)
				if err == nil && len(rows) == 1 && bytes.Equal(first, rows[0]) {
					return fleet.Receipt{Duplicates: 1}, nil
				}
			}
			return fleet.Receipt{}, fleet.ErrInvalid
		})
	if err := c.persist(dir); err != nil {
		t.Fatal(err)
	}
	d := c.Identity.Device
	row := func(seq int) string {
		return fmt.Sprintf(`{"schema":1, "sequence":%d,"observed_unix_ms":1,"device_id":%q,"host_alias":%q,"kind":"connection_test"}`, seq, d.ID, d.Alias)
	}
	var spool strings.Builder
	for seq := 1; seq <= 128; seq++ {
		fmt.Fprintln(&spool, row(seq))
	}
	// Two numbers reserved but never published before a synthetic restart.
	fmt.Fprintln(&spool, row(131))
	path := filepath.Join(dir, "collector", "spool.jsonl")
	if err := privatefs.WriteFile(path, []byte(spool.String())); err != nil {
		t.Fatal(err)
	}
	// Reopen the saved credentials and queue on every attempt. No process
	// or collector is started, including on a failed or cancelled attempt.
	flush := func(ctx context.Context) error {
		t.Helper()
		lock, err := privatefs.TryLock(filepath.Join(dir, "agent.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		var fresh credentials
		saved, err := privatefs.ReadFile(filepath.Join(dir, "identity.json"), 65536)
		if err != nil || json.Unmarshal(saved, &fresh) != nil {
			t.Fatal("could not reopen synthetic identity")
		}
		return fresh.drain(ctx, dir, spoolLimit)
	}
	check := func(wantCalls int32, ack uint64, pending int, gaps uint64, paused bool) {
		t.Helper()
		report, err := inspectQueue(dir)
		if err != nil || calls.Load() != wantCalls || report.Ack != ack || report.Pending != pending ||
			report.Unpublished != gaps || report.Paused != paused || report.Approximate {
			t.Fatalf("unexpected delivery state, calls=%d report=%+v error=%v", calls.Load(), report, err)
		}
	}
	if err := flush(t.Context()); !errors.Is(err, errPaused) {
		t.Fatalf("expected pause before the next batch, got %v after %d deliveries", err, calls.Load())
	}
	check(1, 128, 1, 2, true)
	if err := setPaused(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := flush(interrupted); err == nil || interrupted.Err() == nil {
		t.Fatal("expected an interrupted delivery after the simulated commit")
	}
	check(2, 128, 1, 2, false)
	if err := flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(3, 131, 0, 0, false)
	saved, err := privatefs.ReadFile(sink, 4096)
	if err != nil || string(saved) != row(131) {
		t.Fatal("wrong or altered row in replay")
	}
	after, err := privatefs.ReadFile(path, spoolLimit)
	if err != nil || string(after) != spool.String() {
		t.Fatal("delivery changed the collector's spool")
	}
}

// Re-execute only this test in place of a companion. Cancelling the owning
// context must send SIGTERM and close the dedicated empty pipe on Unix.
func TestLifecycleSIGTERMStopsSyntheticCompanion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses pipe EOF without SIGTERM")
	}
	if flag.Arg(0) == "synthetic-child" {
		if !slices.Contains(flag.Args(), "--agent-pipe") {
			t.Fatal("missing supervision flag")
		}
		ctx, stop := signal.NotifyContext(t.Context(), syscall.SIGTERM)
		defer stop()
		fmt.Println("ready")
		select {
		case <-ctx.Done():
		case <-time.After(8 * time.Second):
			t.Fatal("missing SIGTERM")
		}
		var b [1]byte
		if n, err := os.Stdin.Read(b[:]); n != 0 || err != io.EOF {
			t.Fatal("missing pipe EOF")
		}
		fmt.Fprintln(os.Stderr, "SIGTERM and EOF")
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLifecycleSIGTERMStopsSyntheticCompanion$", "--", "synthetic-child")
	if err := superviseCollector(cmd, true); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var result bytes.Buffer
	cmd.Stderr = &result
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, readyErr := bufio.NewReader(out).ReadString('\n')
	cancel()
	err = cmd.Wait()
	if readyErr != nil || strings.TrimSpace(line) != "ready" || !errors.Is(err, context.Canceled) ||
		!cmd.ProcessState.Success() || strings.TrimSpace(result.String()) != "SIGTERM and EOF" {
		t.Fatalf("synthetic shutdown failed, ready=%v wait=%v result=%q", readyErr, err, result.String())
	}
}
