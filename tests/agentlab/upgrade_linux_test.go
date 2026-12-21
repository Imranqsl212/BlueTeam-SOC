//go:build linux && bluesoc_upgrade

// Built by upgrade.py. Execute only in its disposable, networkless guest.
package agentlab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/readers"
)

func TestLinuxUpgrade(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 12000 || os.Getenv("BLUESOC_UPGRADE_LAB") != "isolated" {
		t.Fatal("use the disposable Linux harness")
	}
	const old = "./prior installation"
	const next = "./следующая версия"
	const rollback = old + "/bluesoc-agent"
	const candidate = next + "/bluesoc-agent"
	const state = "./isolated state"
	const workspace = "upgrade-lab"
	var selected atomic.Int64
	var unavailable atomic.Bool
	observed := make(chan struct{}, 1)
	var mu sync.Mutex
	receipts := make(map[string][32]byte)
	var unsent [32]byte
	var replayed bool
	deliver := func(_ context.Context, d fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
		mu.Lock()
		defer mu.Unlock()
		if d.Workspace != workspace || d.OS != "linux" || d.Arch != runtime.GOARCH {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		var receipt fleet.Receipt
		for _, raw := range rows {
			var row struct {
				Kind, Name          string
				Sequence, PID, PPID int64
				Device              string `json:"device_id"`
				Parent              string `json:"parent"`
			}
			if _, err := readers.Convert("endpoint", string(raw)+"\n"); err != nil || json.Unmarshal(raw, &row) != nil || row.Device != d.ID {
				return fleet.Receipt{}, fleet.ErrInvalid
			}
			switch row.Kind {
			case "endpoint_registration", "connection_test", "endpoint_health":
			case "process_observed":
				if row.PID != selected.Load() || row.Name != "sleep" || row.PPID != 0 || row.Parent != "" {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
				select {
				case observed <- struct{}{}:
				default:
				}
			default:
				return fleet.Receipt{}, fleet.ErrInvalid
			}
			hash := sha256.Sum256(raw)
			if unavailable.Load() {
				if row.Sequence != 2 || row.Kind != "connection_test" || d.Version != "0.1.0" {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
				unsent = hash
				return fleet.Receipt{}, fleet.ErrUnavailable
			}
			if d.Alias == "upgrade-one" && row.Sequence == 2 {
				if hash != unsent || d.Version != "0.2.0" {
					return fleet.Receipt{}, fleet.ErrConflict
				}
				replayed = true
			}
			key := fmt.Sprintf("%s/%d", d.ID, row.Sequence)
			if previous, ok := receipts[key]; ok {
				if previous != hash {
					return fleet.Receipt{}, fleet.ErrConflict
				}
				receipt.Duplicates++
			} else {
				receipts[key] = hash
				receipt.Accepted++
			}
		}
		return receipt, nil
	}
	m, err := fleet.Open("receiver", []string{"127.0.0.1", "::1"}, deliver)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(m.Handler())
	if !s.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		s.Listener.Close()
		t.Fatal("loopback required")
	}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = m.TLSConfig()
	s.StartTLS()
	defer s.Close()
	command := func(ok bool, input []byte, exe string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != ok {
			t.Fatalf("unexpected result for %s %s (expected success %v): %v", filepath.Base(exe), args[0], ok, err)
		}
		if !ok {
			exit := err.(*exec.ExitError)
			if exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGXFSZ {
				return []byte("file too large")
			}
			return exit.Stderr
		}
		return out
	}
	reject := func(reason, exe string, args ...string) {
		t.Helper()
		if !bytes.Contains(command(false, nil, exe, args...), []byte(reason)) {
			t.Fatalf("expected %s rejection for %s %s", reason, filepath.Base(exe), args[0])
		}
	}
	run := func(exe string, args ...string) []byte {
		t.Helper()
		return command(true, nil, exe, args...)
	}
	enroll := func(exe, alias, profile, dir string, extra ...string) {
		t.Helper()
		spec := fleet.Spec{Alias: alias, OS: "linux", Arch: runtime.GOARCH, Profile: profile}
		grant, err := m.Grant(workspace, spec)
		if err != nil {
			t.Fatal(err)
		}
		doc, _ := json.Marshal(map[string]string{
			"origin": s.URL, "ca_pem": m.CAPEM(), "token": grant.Token, "expires_at": grant.ExpiresAt,
			"os": spec.OS, "arch": spec.Arch, "alias": alias, "profile": profile,
		})
		command(true, doc, exe, "check", "-grant", "-")
		command(true, doc, exe, append([]string{"enroll", "-state", dir, "-grant", "-"}, extra...)...)
		denied := command(false, doc, exe, "enroll", "-state", dir+"-duplicate", "-grant", "-")
		if !bytes.Contains(denied, []byte(fleet.ErrDenied.Error())) || bytes.Contains(denied, []byte(grant.Token)) {
			t.Fatal("duplicate grant was not rejected cleanly")
		}
	}
	queue := func(exe, dir string) map[string]any {
		t.Helper()
		var q map[string]any
		if json.Unmarshal(run(exe, "queue", "-state", dir), &q) != nil || q["approximate"] != false {
			t.Fatal("expected a stable queue")
		}
		return q
	}
	check := func(path, digest string) {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(body)) != digest {
			t.Fatal("mismatched installed bytes", filepath.Base(path))
		}
	}
	run("./previous", "install", "-dir", old)
	run("./previous", "verify", "-dir", old)
	check(rollback, os.Getenv("PREVIOUS_AGENT"))
	check(old+"/bluesoc-endpoint", os.Getenv("PREVIOUS_ENDPOINT"))
	enroll(rollback, "upgrade-one", "custom", state)
	devices := m.Devices(workspace)
	if len(devices) != 1 || devices[0].Version != "0.1.0" {
		t.Fatal("expected a previous-version device on the current Fleet receiver")
	}
	unavailable.Store(true)
	reject(fleet.ErrUnavailable.Error(), rollback, "verify", "-state", state)
	unavailable.Store(false)
	if q := queue(rollback, state); q["pending_records"] != float64(1) || q["acknowledged_through"] != float64(1) {
		t.Fatal("outage did not preserve the pending marker")
	}
	before := make(map[string]string)
	for _, file := range []string{"identity.json", "collector/spool.jsonl", "collector/sequence", "collector/ack"} {
		b, err := os.ReadFile(filepath.Join(state, file))
		if err != nil {
			t.Fatal("missing enrollment or queue state")
		}
		before[file] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	t.Log("previous 0.1.0 pair enrolled, one queued marker after simulated receiver unavailability")
	// Limit only this child process. A real write fails in its staging area
	// without consuming the guest filesystem or modifying the old installation.
	reject("file too large", "/bin/sh", "-ec", `ulimit -f 128; exec ./candidate update -from "$1" -dir "$2"`, "setup", old, next)
	if _, err := os.Lstat(next); !os.IsNotExist(err) {
		t.Fatal("partial installation became visible")
	}
	run("./previous", "verify", "-dir", old)
	run("./candidate", "recover", "-from", old, "-dir", next)
	run("./candidate", "recover", "-from", old, "-dir", next)
	run("./candidate", "verify", "-dir", next)
	check(candidate, os.Getenv("CURRENT_AGENT"))
	check(next+"/bluesoc-endpoint", os.Getenv("CURRENT_ENDPOINT"))
	for _, exe := range []string{"./candidate", candidate} {
		if !bytes.Contains(run(exe, "version"), []byte("0.2.0 linux/"+runtime.GOARCH)) {
			t.Fatal("expected a 0.2.0 update")
		}
	}
	for file, hash := range before {
		check(filepath.Join(state, file), hash)
	}
	if q := queue(candidate, state); q["pending_records"] != float64(1) || q["spool_cap_bytes"] != float64(8<<20) {
		t.Fatal("legacy queue was not preserved")
	}
	run(candidate, "verify", "-state", state)
	mu.Lock()
	same := replayed && len(receipts) == 3
	mu.Unlock()
	if !same || queue(candidate, state)["acknowledged_through"] != float64(3) {
		t.Fatal("expected byte-identical replay followed by the new marker")
	}
	t.Log("failed write preserved the old installation, recovery was repeatable, 0.2.0 replayed identical bytes and acknowledged through 3")

	child := exec.CommandContext(t.Context(), "/bin/sleep", "45")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { child.Process.Kill(); child.Wait() }()
	selected.Store(int64(child.Process.Pid))
	scope := fmt.Sprintf("single:%d", child.Process.Pid)
	preview := run(candidate, "run", "-state", state, "-dry-run", "-process-scope", scope)
	if !strings.Contains(string(preview), "8 MiB") {
		t.Fatal("legacy capacity missing from dry run")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	active := exec.CommandContext(ctx, candidate, "run", "-state", state, "-interval", "500ms", "-process-scope", scope)
	if err := active.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-observed:
	case <-time.After(10 * time.Second):
		cancel()
		active.Wait()
		t.Fatal("missing explicitly selected guest sleep process")
	}
	run(candidate, "pause", "-state", state)
	if err := active.Wait(); err != nil {
		t.Fatal("foreground agent did not stop gracefully")
	}
	if queue(candidate, state)["paused"] != true {
		t.Fatal("pause did not persist")
	}
	reject("paused locally", candidate, "verify", "-state", state)
	run(candidate, "resume", "-state", state)
	run(candidate, "flush", "-state", state)
	if q := queue(candidate, state); q["pending_records"] != float64(0) || q["paused"] != false {
		t.Fatal("queue did not drain")
	}
	t.Log("guest single-PID delivery, persistent pause, blocked verify, explicit resume and flush passed")
	run(candidate, "rotate", "-state", state)
	id, err := os.ReadFile(filepath.Join(state, "identity.json"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(id)) == before["identity.json"] {
		t.Fatal("identity did not rotate")
	}
	run("./candidate", "remove", "-dir", next)
	run("./previous", "verify", "-dir", old)
	run(rollback, "verify", "-state", state)
	back := m.Devices(workspace)
	if len(back) != 1 || back[0].ID != devices[0].ID || back[0].Version != "0.1.0" {
		t.Fatal("rollback did not retain the original device identity")
	}
	if err := m.Revoke(workspace, back[0].ID); err != nil {
		t.Fatal(err)
	}
	reject(fleet.ErrRevoked.Error(), rollback, "verify", "-state", state)
	if queue(rollback, state)["pending_records"] != float64(1) {
		t.Fatal("revocation should retain the pending marker")
	}
	run("./previous", "remove", "-dir", old)
	run("./candidate", "install", "-dir", next)
	enroll(candidate, "upgrade-two", "minimal", "fresh", "-queue-mib", "1")
	if queue(candidate, "fresh")["spool_cap_bytes"] != float64(1<<20) {
		t.Fatal("new queue limit did not persist")
	}
	run("./candidate", "remove", "-dir", next)
	t.Log("duplicate grants refused, rollback kept rotated identity, revocation denied delivery, both pairs removed, fresh 1 MiB enrollment passed")
}
