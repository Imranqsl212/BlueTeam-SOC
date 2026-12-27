//go:build unix

package servicegateway_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

func TestNginxUnverifiedChangeReconcilesWithoutAnotherWrite(t *testing.T) {
	l := setup(t)
	var unavailable atomic.Bool
	var orders atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/orders" {
			orders.Add(1)
			if unavailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		l.app.ServeHTTP(w, r)
	}))
	t.Cleanup(app.Close)
	l.shopUp = strconv.Itoa(app.Listener.Addr().(*net.TCPAddr).Port)
	initial := l.start(t)
	unavailable.Store(true)
	op := gw.Request{OperationID: "lost_control", ExpectedVersion: initial.Version}
	unknown, err := l.client.Apply(t.Context(), op)
	if !errors.Is(err, gw.ErrUnconfirmed) || unknown.Mode != gw.Unconfirmed || unknown.Verified ||
		unknown.Controls.Orders != 503 || unknown.Controls.Second != 200 || unknown.OperationID != op.OperationID {
		t.Fatal(unknown, err)
	}
	if status := read(t, l.second, "/api/login"); status.code != 200 {
		t.Fatal(status)
	}
	name := filepath.Join(l.dir, "nginx.conf")
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	unavailable.Store(false)
	var verified gw.State
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		verified, err = l.client.Status(t.Context())
		if err == nil && verified.Verified {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || !verified.Verified || verified.Mode != gw.Active || verified.Version != unknown.Version ||
		!verified.ExpiresAt.Equal(unknown.ExpiresAt) || verified.Controls.Orders != 200 || orders.Load() != 2 {
		t.Fatal(verified, err)
	}
	replay, err := l.client.Apply(t.Context(), op)
	if err != nil || replay != verified || orders.Load() != 2 {
		t.Fatal("repeat executed another change", replay, err)
	}
	after, err := os.Stat(name)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("configuration rewritten during reconciliation", err)
	}
	if ended, err := l.client.Rollback(t.Context(), op.OperationID); err != nil || ended.Mode != gw.Observe || !ended.Verified {
		t.Fatal(ended, err)
	}
	t.Log("unavailable order control produced an unconfirmed result, then the same lease and file were verified")
}

func mustRefuseStart(t *testing.T, executable string, args []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	if err := cmd.Run(); err == nil || ctx.Err() != nil {
		t.Fatal("expected prompt refusal to start", err)
	}
}

func TestNginxOwnerEditPreservedAcrossExpiryAndRestart(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	args := l.cmd.Args[1:]
	mustRefuseStart(t, l.gateway, args)
	active, err := l.client.Apply(t.Context(), gw.Request{OperationID: "later_edit", ExpectedVersion: initial.Version, DurationSeconds: 2})
	if err != nil || !active.Verified || active.Mode != gw.Active {
		t.Fatal(active, err)
	}
	name := filepath.Join(l.dir, "nginx.conf")
	prior, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	edit := append(bytes.Clone(prior), []byte("# later fixture owner edit\n")...)
	if err := os.WriteFile(name, edit, 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(active.ExpiresAt) + 500*time.Millisecond)
	// A conflict prevents automatic replacement. The last loaded revision
	// can still limit requests after its nominal end, even with no panel.
	snapshotRoutes(t, l, "owner edit past expiry", gw.Active, active.Controls.SecondVersion)
	if s, err := l.client.Status(t.Context()); err != nil || s.Mode != gw.Conflict || s.Verified {
		t.Fatal("expiry did not respect operator change", s, err)
	}
	l.stop(t, false)
	mustRefuseStart(t, l.gateway, args)
	data, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(data, edit) {
		t.Fatal("owner edit replaced at restart", err)
	}
	// Only the fixture owner removes this test change.
	if err := os.WriteFile(name, prior, 0600); err != nil {
		t.Fatal(err)
	}
	state := l.start(t)
	if !state.Verified || state.Mode != gw.Observe || state.EndReason != "expired" || state.OperationID != active.OperationID {
		t.Fatal(state)
	}
	t.Log("exclusive executor, preserved operator edit on expiry and restart, expired policy restored before serving")
}

func TestNginxShutdownSpanningDeadline(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	active, err := l.client.Apply(t.Context(), gw.Request{OperationID: "offline_deadline", ExpectedVersion: initial.Version, DurationSeconds: 2})
	if err != nil || !active.Verified || active.Mode != gw.Active {
		t.Fatal(active, err)
	}
	l.stop(t, false)
	time.Sleep(time.Until(active.ExpiresAt) + 100*time.Millisecond)
	loaded := l.start(t)
	if !loaded.Verified || loaded.Mode != gw.Observe || loaded.EndReason != "expired" || !loaded.StartedAt.Equal(active.StartedAt) ||
		loaded.Controls.Login != 200 || loaded.Controls.Second != 200 {
		t.Fatal("expired limit reopened", loaded)
	}
	if p := read(t, l.shop, "/api/login"); p.mode != gw.Observe || p.code != 200 {
		t.Fatal(p)
	}
}

func snapshotRoutes(t *testing.T, l *lab, phase, mode, secondVersion string) string {
	t.Helper()
	a := read(t, l.shop, "/api/login")
	b := read(t, l.shop, "/api/login")
	order := read(t, l.shop, "/api/orders")
	other := read(t, l.second, "/api/login")
	if a.mode != mode || b.mode != mode || a.version != b.version || a.version != order.version ||
		a.code != 200 || order.code != 200 || other.code != 200 || other.mode != gw.Observe ||
		other.decision != "" || order.decision != "" || other.version == "" || secondVersion != "" && other.version != secondVersion {
		t.Fatal(phase, a, b, order, other)
	}
	if mode == gw.Active && (b.code != 429 || b.decision != "REJECTED") ||
		mode == gw.Observe && (b.code != 200 || b.decision != "REJECTED_DRY_RUN") {
		t.Fatal(phase, b)
	}
	t.Logf("%s at %s shop=%s login=(%d,%d %s) orders=%d other=%d other_revision=%s", phase,
		time.Now().UTC().Format(time.RFC3339Nano), a.version, a.code, b.code, b.decision, order.code, other.code, other.version)
	return other.version
}

func logged(t *testing.T, name string) (int, int) {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	seen := map[string]bool{}
	limited := 0
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var entry struct {
			ID              string
			Status          int
			Decision, Route string
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil || entry.ID == "" || seen[entry.ID] {
			t.Fatal("invalid receipt or duplicate ID")
		}
		seen[entry.ID] = true
		if entry.Status == 429 {
			if entry.Decision != "REJECTED" || entry.Route != gw.Route {
				t.Fatal(entry)
			}
			limited++
		} else if entry.Status != 200 {
			t.Fatal(entry)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return len(seen), limited
}

// This ten-minute test is independent of the short restart and expiry tests.
// There is no panel and no control call between Apply and the final route
// snapshot. A client status read therefore cannot trigger the tested expiry.
func TestNginxDefaultLeaseWithoutPanel(t *testing.T) {
	if os.Getenv("BLUE_TEST_GATEWAY_DEFAULT_LEASE") != "1" {
		t.Skip("set BLUE_TEST_GATEWAY_DEFAULT_LEASE=1 for a full ten-minute autonomous lease")
	}
	l := setup(t)
	v, err := exec.Command(l.nginx, "-v").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(strings.TrimSpace(string(v)))
	initial := l.start(t)
	otherVersion := snapshotRoutes(t, l, "baseline", gw.Observe, "")
	begin := time.Now()
	active, err := l.client.Apply(t.Context(), gw.Request{OperationID: "default_lease", ExpectedVersion: initial.Version})
	if err != nil || active.Mode != gw.Active || !active.Verified || active.Controls.Login != 429 || active.Controls.SecondVersion != otherVersion ||
		active.ExpiresAt.Sub(active.StartedAt) != 600*time.Second {
		t.Fatal(active, err)
	}
	t.Logf("confirmed=%v began=%s expires=%s revision=%s", time.Since(begin), active.StartedAt.Format(time.RFC3339Nano),
		active.ExpiresAt.Format(time.RFC3339Nano), active.Version)
	for _, second := range []int{300, 590} {
		time.Sleep(time.Until(active.StartedAt.Add(time.Duration(second) * time.Second)))
		snapshotRoutes(t, l, "second "+strconv.Itoa(second), gw.Active, otherVersion)
	}
	// Allow the local expiry loop to validate, reload and test both listeners.
	time.Sleep(time.Until(active.ExpiresAt) + 2*time.Second)
	beforeRead := time.Now()
	snapshotRoutes(t, l, "autonomous return", gw.Observe, otherVersion)
	ended, err := l.client.Status(t.Context())
	if err != nil || ended.Mode != gw.Observe || ended.EndReason != "expired" || !ended.Verified ||
		ended.EndedAt.Before(active.ExpiresAt) || ended.EndedAt.After(beforeRead) ||
		ended.Controls.SecondVersion != otherVersion || ended.OperationID != active.OperationID {
		t.Fatal(ended, err)
	}
	l.stop(t, false)
	shop, limited := logged(t, filepath.Join(l.dir, "shop.jsonl"))
	second, limitedOther := logged(t, filepath.Join(l.dir, "second.jsonl"))
	if shop != 18 || second != 6 || limitedOther != 0 || limited < 3 || limited > 4 {
		t.Fatal(shop, limited, second, limitedOther)
	}
	t.Logf("elapsed=%v confirmed_end=%s confirmation_delay=%v shop_rows=%d shop_429=%d other_rows=%d other_429=%d. Readiness HEADs excluded.",
		time.Since(begin), ended.EndedAt.Format(time.RFC3339Nano), ended.EndedAt.Sub(active.ExpiresAt), shop, limited, second, limitedOther)
}
