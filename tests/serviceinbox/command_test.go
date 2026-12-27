//go:build unix

package serviceinbox_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/serviceinbox"
)

const workspace = "svc-site"
const service = "site"

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type recipient struct {
	binary, dir string
}

func (r recipient) command(t *testing.T, dst any, command string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	params := append([]string{command, "-dir", r.dir}, args...)
	child := exec.CommandContext(ctx, r.binary, params...)
	child.Env = []string{"LC_ALL=C", "GOMAXPROCS=1"}
	out, err := child.Output()
	require(t, err)
	require(t, json.Unmarshal(out, dst))
}

func (r recipient) start(t *testing.T) func() {
	t.Helper()
	proc := exec.Command(r.binary, "serve", "-dir", r.dir)
	proc.Env = []string{"LC_ALL=C", "GOMAXPROCS=1"}
	out, err := proc.StdoutPipe()
	require(t, err)
	require(t, proc.Start())
	closed := false
	stop := func() {
		if closed {
			return
		}
		closed = true
		_ = proc.Process.Signal(syscall.SIGTERM)
		timer := time.AfterFunc(8*time.Second, func() { _ = proc.Process.Kill() })
		defer timer.Stop()
		if err := proc.Wait(); err != nil {
			t.Error("inbox shutdown", err)
		}
	}
	t.Cleanup(stop)
	ready := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(out).ReadString('\n')
		ready <- err == nil && strings.TrimSpace(line) == "Blue Inbox ready on local loopback"
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("inbox failed to start")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("inbox startup timeout")
	}
	return stop
}

func (r recipient) testError(t *testing.T, expected error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, r.binary, "test", "-dir", r.dir)
	child.Env = []string{"LC_ALL=C", "GOMAXPROCS=1"}
	out, err := child.CombinedOutput()
	if err == nil || strings.TrimSpace(string(out)) != expected.Error() {
		t.Fatal("expected an explicit local check refusal", expected)
	}
}

func (r recipient) checkReceipt(t *testing.T, item serviceinbox.Entry) {
	t.Helper()
	var status serviceinbox.ReceiptStatus
	r.command(t, &status, "receipt", "-id", item.ID)
	if status.ID != item.ID || status.State != "retained" || status.ReceivedAt == nil ||
		!status.ReceivedAt.Equal(item.ReceivedAt) || status.RotatedAt != nil || status.EarliestExpiry != nil ||
		(status.CheckedAt == nil) != (item.CheckedAt == nil) ||
		(item.CheckedAt != nil && !item.CheckedAt.Equal(*status.CheckedAt)) {
		t.Fatal("receipt metadata differs from the selected entry")
	}
}

func standaloneChecks(t *testing.T, binary string) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require(t, listener.Close())
	r := recipient{binary, filepath.Join(t.TempDir(), "standalone")}
	var target serviceinbox.Target
	r.command(t, &target, "init", "-workspace", workspace, "-service", service, "-receiver", "duty", "-port", strconv.Itoa(port))
	if target.Port != port {
		t.Fatal("different listener port")
	}
	r.testError(t, serviceinbox.ErrNotRunning)
	stop := r.start(t)
	var first, second serviceinbox.Entry
	r.command(t, &first, "test")
	r.command(t, &second, "test")
	if first.ID == second.ID {
		t.Fatal("new explicit checks shared an ID")
	}
	var status serviceinbox.Status
	r.command(t, &status, "status")
	if status.Retained != 2 || status.Unread != 2 {
		t.Fatal("checks were not retained as unread entries")
	}
	for _, v := range []serviceinbox.Entry{first, second} {
		if v.Kind != "test" || v.Severity != "low" || v.CaseID != "" || v.CheckedAt != nil || v.ReceivedAt.IsZero() ||
			len(v.ID) != 64 || !strings.Contains(v.Text, "No incident or action was created.") {
			t.Fatal("unexpected standalone test receipt")
		}
	}
	r.checkReceipt(t, first)
	var marks []serviceinbox.Entry
	r.command(t, &marks, "checkout", "-id", second.ID, "-id", first.ID)
	if len(marks) != 2 || marks[0].ID != second.ID || marks[1].ID != first.ID ||
		marks[0].CheckedAt == nil || marks[1].CheckedAt == nil || !marks[1].CheckedAt.Equal(*marks[0].CheckedAt) {
		t.Fatal("batch checkout was split or reordered")
	}
	stop()
	r.testError(t, serviceinbox.ErrNotRunning)
	r.checkReceipt(t, marks[0])
	var again []serviceinbox.Entry
	r.command(t, &again, "checkout", "-id", first.ID, "-id", second.ID)
	if len(again) != 2 || again[0].ID != first.ID || again[1].ID != second.ID ||
		again[0].CheckedAt == nil || again[1].CheckedAt == nil || !again[0].CheckedAt.Equal(*marks[0].CheckedAt) ||
		!again[1].CheckedAt.Equal(*marks[0].CheckedAt) {
		t.Fatal("repeated batch checkout changed the original read marks")
	}
	stop = r.start(t)
	r.checkReceipt(t, marks[1])
	r.command(t, &status, "status")
	if status.Retained != 2 || status.Unread != 0 {
		t.Fatal("marks did not persist")
	}
	stop()
	t.Log("standalone_checks=2 selected=2 replayed=2 unread=0 rejected_offline=2 receipt_lookups=3")
}

func inboxTestBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("BLUE_TEST_INBOX")
	if binary == "" {
		t.Skip("set BLUE_TEST_INBOX to the local blue-inbox executable")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("use an absolute path")
	}
	return binary
}

func TestStandaloneInbox(t *testing.T) {
	standaloneChecks(t, inboxTestBinary(t))
}
