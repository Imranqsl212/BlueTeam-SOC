//go:build cgo && unix

package servicenotify

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func startReceiver(t *testing.T, port int, dir string) func() {
	t.Helper()
	script, err := filepath.Abs("../../ops/protection/receiver.mjs")
	must(t, err)
	cmd := exec.Command("node", script, "--port", strconv.Itoa(port), "--dir", dir)
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Signal(syscall.SIGTERM)
		limit := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
		defer limit.Stop()
		if err := cmd.Wait(); err != nil {
			t.Error(err, stderr.String())
		}
	}
	t.Cleanup(stop)
	started := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		started <- err == nil && strings.TrimSpace(line) == "Local notification receiver ready"
	}()
	select {
	case ready := <-started:
		if !ready {
			t.Fatal("receiver failed to start")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("receiver startup timeout")
	}
	return stop
}

// An explicit opt-in keeps ordinary Go tests independent of Node or private
// listener permissions. This fixture exercises the production worker with no
// browser, a real unavailable-channel response, and a restarted Node receiver.
func TestLocalWebhookRecovery(t *testing.T) {
	if os.Getenv("BLUE_TEST_NOTIFY_RECEIVER") != "1" {
		t.Skip("set BLUE_TEST_NOTIFY_RECEIVER=1 for the local Node recipient")
	}
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unavailable.Close)
	port := unavailable.Listener.Addr().(*net.TCPAddr).Port
	dir := filepath.Join(t.TempDir(), "recipient")
	path := filepath.Join(t.TempDir(), "journal.db")
	db, targets := database(t, path), fixture(port)
	msg := incident(1)
	enable(t, db, targets, msg)
	d := newWorker(db, targets)
	step(t, d, true)
	waiting := snapshot(t, db, targets)
	if waiting.Pending != 1 || waiting.Deliveries[0].Reason != "receiver_busy" {
		t.Fatal(waiting)
	}
	unavailable.Close()
	must(t, db.Close())
	db = database(t, path)
	stop := startReceiver(t, port, dir)
	// The first incident was committed while the receiver was unavailable.
	// Queue its recovery before starting a fresh worker.
	recovery := msg
	recovery.Kind = "recovery"
	recovery.Severity = "low"
	enable(t, db, targets, recovery)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- Run(ctx, db, targets) }()
	deadline := time.Now().Add(8 * time.Second)
	for {
		s := snapshot(t, db, targets)
		if s.Pending == 0 {
			if s.Failed != 0 || len(s.Deliveries) != 2 || s.Deliveries[1].Attempts != 2 ||
				s.Deliveries[1].AcceptedAt == "" || s.Deliveries[1].AcknowledgedAt != "" ||
				s.Deliveries[0].Kind != "recovery" {
				t.Fatal(s)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(s)
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	must(t, <-finished)
	d = newWorker(db, targets)
	// Simulate a lost channel receipt by letting the receiver commit without
	// recording the response locally. Restart both sides before redelivery.
	transaction(t, db, func(tx *sql.Tx) { _, err := Test(tx, targets, ws, sid, receiverID); must(t, err) })
	j, err := d.claim(t.Context())
	must(t, err)
	if j == nil {
		t.Fatal("missing channel test")
	}
	if reason, _ := d.post(t.Context(), j); reason != "" {
		t.Fatal(reason)
	}
	stop()
	must(t, db.Close())
	db = database(t, path)
	stop = startReceiver(t, port, dir)
	d = newWorker(db, targets)
	now := time.Now().Add(leaseDuration)
	d.clock = func() time.Time { return now }
	step(t, d, true)
	if s := snapshot(t, db, targets); s.Deliveries[0].Status != "accepted" || s.Deliveries[0].Attempts != 2 {
		t.Fatal(s)
	}
	// Every rule's fixed summary must be accepted by the independent receiver.
	var rules []string
	for rule := range summaries {
		rules = append(rules, rule)
	}
	slices.Sort(rules)
	longRoute := "/api/{id}/" + strings.Repeat("x", 96-len("/api/{id}/"))
	for i, rule := range rules {
		m := incident(i + 10)
		m.Rule = rule
		m.Route = ""
		if rule == "auth_denials" {
			m.Route = longRoute
		}
		if rule == availabilityRule || rule == fileRule {
			m.Severity = "medium"
			recovered := m
			recovered.Kind, recovered.Severity = "recovery", "low"
			transaction(t, db, func(tx *sql.Tx) {
				must(t, Configure(tx, targets, ws, sid, receiverID, "medium", true))
				must(t, Enqueue(tx, targets, ws, sid, m))
				must(t, Enqueue(tx, targets, ws, sid, recovered))
			})
			step(t, d, true)
		} else {
			enable(t, db, targets, m)
		}
		step(t, d, true)
	}
	if s := snapshot(t, db, targets); s.Pending != 0 || s.Failed != 0 {
		t.Fatal(s)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	must(t, err)
	var health struct {
		Ready    bool
		Received int
	}
	must(t, json.NewDecoder(res.Body).Decode(&health))
	res.Body.Close()
	want := 5 + len(rules) // initial three, each incident and two recoveries
	if !health.Ready || health.Received != want {
		t.Fatal(health)
	}
	stop()
	file := filepath.Join(dir, "receipts.jsonl")
	must(t, privateReceiptFile(file))
	data, err := os.ReadFile(file)
	must(t, err)
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	var kinds []string
	for scanner.Scan() {
		var row receipt
		must(t, json.Unmarshal(scanner.Bytes(), &row))
		if row.Workspace != ws || row.Service != sid || seen[row.DeliveryID] || row.Receiver != receiverID {
			t.Fatal(row)
		}
		preview, err := DecodePreview(scanner.Bytes())
		must(t, err)
		if preview.DeliveryID != row.DeliveryID || row.Rule == "cloud_change" &&
			(!strings.Contains(preview.Text, "request to change") || !strings.Contains(preview.Text, "outcome is unknown")) {
			t.Fatal(preview)
		}
		if row.Rule == "auth_denials" && row.CaseID != msg.CaseID && row.Route != longRoute {
			t.Fatal("route was truncated in transit")
		}
		if row.Rule == availabilityRule && (row.Route != "" ||
			!strings.Contains(preview.Text, "Public availability is unknown.") || strings.Contains(preview.Text, "Route ")) {
			t.Fatal("unexpected local readiness notice", preview)
		}
		if row.Rule == fileRule && (row.Route != "" || strings.Contains(preview.Text, "Route ") ||
			!strings.Contains(preview.Text, summaryFor(fileRule, row.Kind))) {
			t.Fatal("unexpected file review notice", preview)
		}
		kinds = append(kinds, row.Kind)
		seen[row.DeliveryID] = true
	}
	must(t, scanner.Err())
	if len(seen) != want || !seen[j.DeliveryID] ||
		!slices.Equal(kinds[:3], []string{"incident", "recovery", "test"}) {
		t.Fatal("duplicate or missing receipt", kinds)
	}
	t.Logf("outage and restart recovered, %d unique accepted receipts, lost reply redelivered with one receiver row", len(seen))
}

func privateReceiptFile(file string) error {
	st, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("fixture receipt file must be private")
	}
	return nil
}
