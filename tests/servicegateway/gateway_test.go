//go:build unix

// Package servicegateway_test checks the external control contract and real
// loopback Nginx. These tests have no panel, database, browser or cloud account.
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
	"sync"
	"syscall"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

type application struct {
	sync.Mutex
	rows map[string]string
}

func (a *application) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-Request-ID")
	if len(id) != 32 || r.URL.RawQuery != "" || r.ContentLength > 0 || r.Header.Get("X-Example") != "" {
		w.WriteHeader(400)
		return
	}
	a.Lock()
	a.rows[id] = r.Host + r.URL.Path
	a.Unlock()
	w.WriteHeader(200)
}
func (a *application) seen(id string) string {
	a.Lock()
	defer a.Unlock()
	return a.rows[id]
}

type lab struct {
	gateway, nginx, dir            string
	shop, second, shopUp, secondUp string
	client                         *gw.Client
	cmd                            *exec.Cmd
	output                         bytes.Buffer
	done                           chan error
	app                            *application
}

// Assign the two listener ports only after the final upstream fixtures
// are running. Hold the first reservation while selecting the second.
func frontPorts(t *testing.T) (string, string) {
	t.Helper()
	var pair [2]string
	for i := range pair {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		pair[i] = strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	}
	return pair[0], pair[1]
}

func setup(t *testing.T) *lab {
	t.Helper()
	gateway, nginx := os.Getenv("BLUE_TEST_GATEWAY"), os.Getenv("BLUE_TEST_NGINX")
	if gateway == "" && nginx == "" {
		t.Skip("set BLUE_TEST_GATEWAY and BLUE_TEST_NGINX for the real local gateway")
	}
	if !filepath.IsAbs(gateway) || !filepath.IsAbs(nginx) {
		t.Fatal("both executables must have absolute paths")
	}
	dir, err := os.MkdirTemp("/tmp", "blue-gw-") // Keep Unix socket paths short on Darwin.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	a := &application{rows: make(map[string]string)}
	upstream := func() string {
		srv := httptest.NewServer(a)
		t.Cleanup(srv.Close)
		return strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	}
	l := &lab{dir: dir, gateway: gateway, nginx: nginx, client: gw.NewClient(filepath.Join(dir, gw.Socket)),
		shopUp: upstream(), secondUp: upstream(), app: a}
	t.Cleanup(func() {
		if l.cmd != nil {
			l.stop(t, false)
		}
	})
	return l
}

func (l *lab) start(t *testing.T) gw.State {
	t.Helper()
	if l.shop == "" {
		l.shop, l.second = frontPorts(t)
	}
	l.output.Reset()
	l.cmd = exec.Command(l.gateway, "serve", "-lab", "-dir", l.dir, "-nginx", l.nginx, "-shop-port", l.shop,
		"-second-port", l.second, "-shop-upstream", l.shopUp, "-second-upstream", l.secondUp)
	l.cmd.Stderr = &l.output
	l.cmd.Stdout = &l.output
	if err := l.cmd.Start(); err != nil {
		l.cmd = nil
		t.Fatal(err)
	}
	l.done = make(chan error, 1)
	go func() { l.done <- l.cmd.Wait() }()
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) {
		select {
		case err := <-l.done:
			l.cmd = nil
			t.Fatalf("gateway startup failed: %v %s", err, l.output.String())
		default:
		}
		s, err := l.client.Status(t.Context())
		if err == nil && s.Verified {
			return s
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("gateway did not become ready")
	return gw.State{}
}

func (l *lab) stop(t *testing.T, abrupt bool) {
	t.Helper()
	sig := os.Signal(syscall.SIGTERM)
	if abrupt {
		sig = os.Kill
	}
	_ = l.cmd.Process.Signal(sig)
	select {
	case err := <-l.done:
		if !abrupt && err != nil {
			t.Errorf("gateway exit: %v %s", err, l.output.String())
		}
	case <-time.After(8 * time.Second):
		_ = l.cmd.Process.Kill()
		<-l.done
		t.Error("executor exceeded stop deadline")
	}
	l.cmd = nil
	// Check only the two private listeners assigned by this fixture.
	for _, port := range []string{l.shop, l.second} {
		deadline := time.Now().Add(4 * time.Second)
		for {
			conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, 100*time.Millisecond)
			if err != nil {
				break
			}
			conn.Close()
			if time.Now().After(deadline) {
				t.Fatal("nginx listener survived executor shutdown")
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
}

type probe struct {
	code                        int
	decision, mode, version, id string
}

func read(t *testing.T, port, route string) probe {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:"+port+route, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Request-ID", "synthetic-client-id")
	req.Header.Set("X-Example", "synthetic-header")
	tr := &http.Transport{DisableKeepAlives: true}
	r, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	return probe{r.StatusCode, r.Header.Get("X-Blue-Decision"), r.Header.Get("X-Blue-Mode"),
		r.Header.Get("X-Blue-Version"), r.Header.Get("X-Request-ID")}
}

func TestNginxConfirmedControlAndRollback(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	if initial.Mode != gw.Observe || initial.OperationID != "" {
		t.Fatal("expected fresh observation", initial)
	}
	raw, err := exec.Command(l.gateway, "status", "-dir", l.dir).Output()
	var cli gw.State
	if err != nil || json.Unmarshal(raw, &cli) != nil || cli.Version != initial.Version || !cli.Verified {
		t.Fatal("status command failed", err)
	}
	first := read(t, l.shop, "/api/login?example=color")
	second := read(t, l.shop, "/api/login")
	other := read(t, l.second, "/api/login")
	if first.code != 200 || first.decision != "PASSED" || second.code != 200 || second.decision != "REJECTED_DRY_RUN" ||
		first.id == second.id || first.version != initial.Version || other.decision != "" || other.code != 200 {
		t.Fatal(first, second, other)
	}
	if l.app.seen(first.id) != "shop.test/api/login" || l.app.seen(other.id) != "second.test/api/login" {
		t.Fatal("missing request join")
	}
	request := gw.Request{OperationID: "shop_review_1", ExpectedVersion: initial.Version}
	start := time.Now()
	active, err := l.client.Apply(t.Context(), request)
	if err != nil || active.Mode != gw.Active || !active.Verified || active.Controls.Login != 429 || active.Controls.Orders != 200 ||
		active.Controls.Second != 200 || active.Controls.SecondVersion != other.version ||
		active.ExpiresAt.Sub(active.StartedAt) != 10*time.Minute {
		t.Fatal("apply", active, err)
	}
	t.Logf("apply to verified response %v, login %d %s, orders %d, second %d", time.Since(start), active.Controls.Login,
		active.Controls.Decision, active.Controls.Orders, active.Controls.Second)
	// The controls may have left the one-per-second key occupied. The second
	// read must be limited regardless of where the first read landed.
	read(t, l.shop, "/api/login")
	limited := read(t, l.shop, "/api/login")
	if limited.code != 429 || limited.decision != "REJECTED" || limited.version != active.Version ||
		l.app.seen(limited.id) != "" {
		t.Fatal("gateway proof missing", limited)
	}
	if order := read(t, l.shop, "/api/orders"); order.code != 200 || order.decision != "" {
		t.Fatal(order)
	}
	if r := read(t, l.second, "/api/login"); r.code != 200 || r.version != other.version || r.decision != "" {
		t.Fatal(r)
	}
	repeated, err := l.client.Apply(t.Context(), request)
	if err != nil || repeated != active {
		t.Fatal("retry changed lease", repeated, err)
	}
	if _, err := l.client.Rollback(t.Context(), "another_review"); !errors.Is(err, gw.ErrConflict) {
		t.Fatal(err)
	}
	start = time.Now()
	ended, err := l.client.Rollback(t.Context(), request.OperationID)
	if err != nil || !ended.Verified || ended.Mode != gw.Observe || ended.EndReason != "manual" || ended.EndedAt.IsZero() ||
		ended.Controls.Login != 200 || ended.Controls.Decision != "REJECTED_DRY_RUN" || ended.Controls.SecondVersion != other.version {
		t.Fatal(ended, err)
	}
	t.Logf("manual rollback to verified response %v, login %d %s", time.Since(start), ended.Controls.Login, ended.Controls.Decision)
	if r := read(t, l.shop, "/api/login"); r.code != 200 || r.version != ended.Version || r.mode != gw.Observe {
		t.Fatal(r)
	}
	if replay, err := l.client.Apply(t.Context(), request); err != nil || replay != ended {
		t.Fatal("late delivery revived action", replay, err)
	}
	verifyLog(t, l, first, limited)
	l.stop(t, false)
	if s, err := l.client.Status(t.Context()); !errors.Is(err, gw.ErrUnconfirmed) || s.Verified || s.Mode != gw.Unconfirmed {
		t.Fatal(s, err)
	}
}

func verifyLog(t *testing.T, l *lab, first, limited probe) {
	t.Helper()
	rows, err := os.ReadFile(filepath.Join(l.dir, "shop.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"example=color", "synthetic-header", "synthetic-client-id", "127.0.0.1", "_blue_gateway_ready"} {
		if strings.Contains(string(rows), v) {
			t.Fatal("log contained excluded data")
		}
	}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(rows))
	for scanner.Scan() {
		var row struct {
			ID        string `json:"id"`
			RequestID string `json:"request_id"`
			Decision  string `json:"decision"`
			Status    int    `json:"status"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row.ID == "" || row.RequestID != row.ID || seen[row.ID] {
			t.Fatal("invalid web record")
		}
		seen[row.ID] = true
		if row.ID == limited.id && (row.Status != 429 || row.Decision != "REJECTED") {
			t.Fatal("missing 429 decision")
		}
	}
	if scanner.Err() != nil || !seen[first.id] || !seen[limited.id] {
		t.Fatal("incomplete log")
	}
}

func TestNginxLocalExpiryAndExecutorRestart(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	op := gw.Request{OperationID: "temporary_login", ExpectedVersion: initial.Version, DurationSeconds: 4}
	active, err := l.client.Apply(t.Context(), op)
	if err != nil || active.Mode != gw.Active {
		t.Fatal(active, err)
	}
	l.stop(t, true)
	loaded := l.start(t)
	if loaded.Mode != gw.Active || loaded.Version != active.Version || !loaded.ExpiresAt.Equal(active.ExpiresAt) {
		t.Fatal("lease changed at restart", loaded)
	}
	// There is no panel and there are no control calls during expiry. First
	// observe a changed policy through nginx alone, then reconcile the journal.
	sampled := sampleExpiry(t, l, active, initial.Version, 3*time.Second)
	t.Logf("restart expiry last_active=%v first_observe=%v settled=%v prior_after_first=%d samples=%d",
		sampled.lastActive.Sub(sampled.due), sampled.first.Sub(sampled.due), sampled.settled.Sub(sampled.due),
		sampled.overlap, sampled.samples)
	if p := read(t, l.shop, "/api/login"); p.code != 200 || p.mode != gw.Observe || p.version != sampled.version {
		t.Fatal(p)
	}
	ended, err := l.client.Status(t.Context())
	if err != nil || !ended.Verified || ended.Version != sampled.version || ended.EndReason != "expired" || ended.EndedAt.Before(active.ExpiresAt) ||
		ended.Controls.Decision != "REJECTED_DRY_RUN" {
		t.Fatal(ended, err)
	}
	t.Logf("autonomous expiry, confirmed %v after scheduled time", ended.EndedAt.Sub(active.ExpiresAt))
	l.stop(t, false)
	reloaded := l.start(t)
	if reloaded.Mode != gw.Observe || reloaded.EndReason != "expired" || !reloaded.EndedAt.Equal(ended.EndedAt) {
		t.Fatal(reloaded)
	}
}

func TestNginxPreservesOperatorRevision(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	active, err := l.client.Apply(t.Context(), gw.Request{OperationID: "review_2", ExpectedVersion: initial.Version})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(l.dir, "nginx.conf")
	current, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := append(bytes.Clone(current), []byte("# local operator revision\n")...)
	if err := os.WriteFile(file, changed, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := l.client.Rollback(t.Context(), active.OperationID)
	if !errors.Is(err, gw.ErrConflict) || s.Mode != gw.Conflict || s.Verified {
		t.Fatal(s, err)
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(after, changed) {
		t.Fatal("operator revision overwritten")
	}
	if s, err = l.client.Status(t.Context()); err != nil || s.Mode != gw.Conflict || s.Verified {
		t.Fatal("conflict not visible", s, err)
	}
	// The fixture owner explicitly restores its test edit.
	if err := os.WriteFile(file, current, 0600); err != nil {
		t.Fatal(err)
	}
	if s, err = l.client.Rollback(t.Context(), active.OperationID); err != nil || s.Mode != gw.Observe || !s.Verified {
		t.Fatal(s, err)
	}
}
