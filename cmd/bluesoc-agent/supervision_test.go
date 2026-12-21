package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Only re-execute this test. The middle process exits without cancellation,
// Wait or deferred cleanup. Its synthetic child reports EOF directly to the
// test runner, which never has to look up or signal a PID.
func TestAgentPipeClosesOnAbruptOwnerExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	spawn := func(role string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgentPipeClosesOnAbruptOwnerExit$", "--", role)
	}
	switch flag.Arg(0) {
	case "pipe-reader":
		if slices.Contains(flag.Args(), "--agent-pipe") != (runtime.GOOS != "windows") {
			t.Fatal("wrong foreground pipe contract")
		}
		result := make(chan error, 1)
		go func() {
			var one [1]byte
			_, err := io.ReadFull(os.Stdin, one[:])
			result <- err
		}()
		select {
		case <-result:
			t.Fatal("the pipe must be empty and open while the owner lives")
		case <-time.After(50 * time.Millisecond):
			fmt.Println("ready")
		}
		select {
		case err := <-result:
			if err == io.EOF {
				fmt.Fprintln(os.Stderr, "owner closed")
				os.Exit(0)
			}
		case <-time.After(8 * time.Second):
		}
		fmt.Fprintln(os.Stderr, "missing EOF")
		os.Exit(1)
	case "pipe-owner":
		probe := spawn("pipe-reader")
		probe.Stderr = os.Stderr
		if err := superviseCollector(probe, true); err != nil {
			t.Fatal(err)
		}
		out, err := probe.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = probe.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
			t.Fatal("the synthetic child did not confirm an open pipe")
		}
		os.Exit(0)
	default:
		owner := spawn("pipe-owner")
		owner.WaitDelay = 10 * time.Second
		if out, err := owner.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "owner closed" {
			t.Fatalf("synthetic supervision failed: %v, %q", err, out)
		}
	}
}

func TestAgentPipeDoesNotChangeOneShotCommands(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	if err := superviseCollector(cmd, false); err != nil {
		t.Fatal(err)
	}
	if cmd.Stdin != nil || len(cmd.Args) != 1 || cmd.WaitDelay != 4*time.Second {
		t.Fatal("one-shot command inherited foreground supervision")
	}
}
