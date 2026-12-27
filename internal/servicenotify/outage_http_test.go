//go:build cgo && unix

package servicenotify

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type outageAttempt struct {
	receipt
	at     time.Time
	status int
	digest string
}

// These three loopback sites only accept the fixed synthetic scope. The
// first one will be replaced with the actual Node receiver after exhaustion.
type outageSite struct {
	mu        sync.Mutex
	target    Target
	temporary int
	failures  int
	calls     []outageAttempt
	server    *httptest.Server
}

func (s *outageSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var m receipt
	data, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &m) != nil || m.Workspace != s.target.Workspace ||
		m.Service != s.target.Service || m.Receiver != s.target.ID || r.Method != "POST" || r.URL.RequestURI() != "/notify" ||
		m.DeliveryID != r.Header.Get("Idempotency-Key") || !hexID.MatchString(m.DeliveryID) {
		w.WriteHeader(400)
		return
	}
	code := http.StatusAccepted
	if len(s.calls) < s.failures {
		code = s.temporary
	}
	s.calls = append(s.calls, outageAttempt{m, time.Now(), code, fingerprint(string(data))})
	w.WriteHeader(code)
}

func (s *outageSite) callsCopy() []outageAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]outageAttempt(nil), s.calls...)
}

func runDispatch(t *testing.T, db *sql.DB, targets []Target) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, db, targets) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error("notification worker failed", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("outbox did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func awaitOutbox(t *testing.T, db *sql.DB, limit time.Duration, count int, where string, args ...any) {
	t.Helper()
	until := time.Now().Add(limit)
	for {
		var got int
		must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM service_notify_outbox WHERE "+where, args...).Scan(&got))
		if got == count {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("notification stage timed out, observed %d of %d", got, count)
		}
		select {
		case <-t.Context().Done():
			t.Fatal("exercise cancelled")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (s *outageSite) verifyBackoff(t *testing.T, start time.Time) {
	t.Helper()
	calls := s.callsCopy()
	if len(calls) < maxAttempts {
		t.Fatal("incomplete attempt history", len(calls))
	}
	var intervals []time.Duration
	for i, call := range calls[:maxAttempts] {
		want := http.StatusAccepted
		if i < s.failures {
			want = s.temporary
		}
		if call.status != want || call.Kind != "incident" || call.receipt != calls[0].receipt || call.digest != calls[0].digest {
			t.Fatal("attempt changed notification or status", i+1)
		}
		if i > 0 {
			interval := call.at.Sub(calls[i-1].at)
			pause := min(time.Second<<min(i-1, 6), time.Minute)
			if interval < pause {
				t.Fatal("retry began before backoff elapsed", i+1, interval, pause)
			}
			intervals = append(intervals, interval.Round(time.Millisecond))
		}
	}
	t.Logf("HTTP %d for %d attempts, last incident attempt after %v, arrival gaps %v", s.temporary, s.failures,
		calls[maxAttempts-1].at.Sub(start).Round(time.Millisecond), intervals)
}

// This opt-in test spends the production retry intervals on the wall clock.
// It uses a new private SQLite database and no browser, provider or external
// endpoint. The HTTP failures are deliberate local fixture responses.
func TestLongLocalWebhookOutage(t *testing.T) {
	if os.Getenv("BLUE_TEST_NOTIFY_LONG") != "1" {
		t.Skip("set BLUE_TEST_NOTIFY_LONG=1 for the six-minute exercise")
	}
	var sites = []*outageSite{
		{temporary: 507, failures: maxAttempts},
		{temporary: 503, failures: maxAttempts - 1},
		{},
	}
	targets := fixture(0)
	for i, s := range sites {
		s.target = targets[i]
		s.server = httptest.NewServer(s)
		t.Cleanup(s.server.Close)
		addr := s.server.Listener.Addr().(*net.TCPAddr)
		if addr.IP.String() != "127.0.0.1" {
			t.Fatal("expected IPv4 loopback")
		}
		targets[i].Port = addr.Port
	}
	path := filepath.Join(t.TempDir(), "outage.db")
	db := database(t, path)
	first := incident(1)
	back := first
	back.Severity, back.Kind = "low", "recovery"
	transaction(t, db, func(tx *sql.Tx) {
		saveEpisode(t, tx, first, "shop-login", "open", "investigating", false)
		for i, dest := range targets {
			must(t, Configure(tx, targets, dest.Workspace, dest.Service, dest.ID, "high", true))
			must(t, Enqueue(tx, targets, dest.Workspace, dest.Service, first))
			if i != 0 {
				must(t, Enqueue(tx, targets, dest.Workspace, dest.Service, back))
			}
		}
	})
	start := time.Now()
	stop := runDispatch(t, db, targets)
	awaitOutbox(t, db, 10*time.Second, 2, "sid='second' AND status='accepted' AND attempts=1")
	healthy := sites[2].callsCopy()
	if len(healthy) != 2 || healthy[0].Kind != "incident" || healthy[1].Kind != "recovery" {
		t.Fatal("unrelated recipient delayed or reordered")
	}
	t.Logf("healthy binding accepted its pair in %v", healthy[1].at.Sub(start).Round(time.Millisecond))
	awaitOutbox(t, db, 35*time.Second, 2, "sid='shop' AND status='retrying' AND attempts=5")
	stop()
	waiting := snapshot(t, db, targets).Deliveries[0]
	must(t, db.Close())
	db = database(t, path)
	if snapshot(t, db, targets).Deliveries[0] != waiting || waiting.Reason != "receiver_storage_unavailable" ||
		waiting.Attempts != 5 || waiting.NextAt == "" {
		t.Fatal("restart changed the scheduled delivery")
	}
	t.Logf("worker stopped and SQLite reopened at attempt five after %v", time.Since(start).Round(time.Millisecond))
	stop = runDispatch(t, db, targets)
	for _, n := range []int{8, 9, 10, 11} {
		limit := 90 * time.Second
		if n == 8 {
			limit = 140 * time.Second
		}
		awaitOutbox(t, db, limit, 2, "sid='shop' AND status='retrying' AND attempts=?", n)
		t.Logf("both delayed recipients completed attempt %d after %v", n, time.Since(start).Round(time.Millisecond))
	}
	awaitOutbox(t, db, 90*time.Second, 1, "w=? AND sid=? AND status='failed' AND attempts=?", ws, sid, maxAttempts)
	awaitOutbox(t, db, 10*time.Second, 2, "w='svc-two' AND sid='shop' AND status='accepted'")
	stop()
	for _, s := range sites[:2] {
		s.verifyBackoff(t, start)
	}
	auto := sites[1].callsCopy()
	rejected := sites[0].callsCopy()
	if len(rejected) != maxAttempts || len(auto) != maxAttempts+1 || auto[maxAttempts].Kind != "recovery" ||
		auto[maxAttempts].CaseID != auto[0].CaseID || auto[maxAttempts].status != 202 || auto[0].DeliveryID == rejected[0].DeliveryID {
		t.Fatal("wrong acceptance, recovery order or tenant")
	}
	failed := snapshot(t, db, targets).Deliveries[0]
	if !failed.Retryable || failed.AcceptedAt != "" || failed.Reason != "receiver_storage_unavailable" ||
		failed.ID != rejected[0].DeliveryID || failed.Attempts != maxAttempts {
		t.Fatal("unverified delivery reached accepted state")
	}
	sites[0].server.Close()
	dir := filepath.Join(t.TempDir(), "recipient")
	shutdown := startReceiver(t, targets[0].Port, dir)
	transaction(t, db, func(tx *sql.Tx) {
		must(t, Retry(tx, targets, ws, sid, failed.ID, failed.Attempts))
		reject(t, Retry(tx, targets, ws, sid, failed.ID, failed.Attempts))
	})
	stop = runDispatch(t, db, targets)
	awaitOutbox(t, db, 10*time.Second, 1, "id=? AND status='accepted' AND attempts=?", failed.ID, maxAttempts+1)
	transaction(t, db, func(tx *sql.Tx) {
		saveEpisode(t, tx, back, "shop-login", "recovered", "investigating", false)
		must(t, Enqueue(tx, targets, ws, sid, back))
	})
	awaitOutbox(t, db, 10*time.Second, 6, "status='accepted' AND accepted_ns>0 AND ack_ns=0")
	stop()
	shutdown()
	final := snapshot(t, db, targets)
	if final.Total != 2 || final.Accepted != 2 || final.Pending+final.Dropped+final.Failed != 0 ||
		final.Deliveries[1].ID != failed.ID || final.Deliveries[1].RetryCount != 1 || final.Deliveries[0].Attempts != 1 {
		t.Fatal("bad final delivery state")
	}
	file := filepath.Join(dir, "receipts.jsonl")
	must(t, privateReceiptFile(file))
	f, err := os.Open(file)
	must(t, err)
	defer f.Close()
	lines := bufio.NewScanner(f)
	n := 0
	for lines.Scan() {
		var m receipt
		must(t, json.Unmarshal(lines.Bytes(), &m))
		if n >= 2 || m.DeliveryID != final.Deliveries[1-n].ID || m.Kind != final.Deliveries[1-n].Kind ||
			m.Workspace != ws || m.Service != sid || m.CaseID != first.CaseID || n == 0 && m != rejected[0].receipt {
			t.Fatal("receiver journal differs from accepted pair")
		}
		n++
	}
	must(t, lines.Err())
	if n != 2 {
		t.Fatal("wrong final Node receipt count", n)
	}
	t.Logf("elapsed %v, automatic and manual recovery complete, six unique acceptances, no human acknowledgements",
		time.Since(start).Round(time.Millisecond))
}
