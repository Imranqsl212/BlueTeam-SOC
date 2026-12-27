//go:build cgo && unix

package serviceinbox_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceinbox"
	"bluesoc/internal/servicenotify"
	_ "github.com/mattn/go-sqlite3"
)

func sqlite(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", privatefs.SQLiteURI(path)+"?_foreign_keys=1&_busy_timeout=2000&_txlock=immediate")
	require(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func update(t *testing.T, db *sql.DB, fn func(*sql.Tx)) {
	t.Helper()
	tx, err := db.Begin()
	require(t, err)
	defer tx.Rollback()
	fn(tx)
	require(t, tx.Commit())
}
func state(t *testing.T, db *sql.DB, targets []servicenotify.Target) servicenotify.Snapshot {
	t.Helper()
	var s servicenotify.Snapshot
	update(t, db, func(tx *sql.Tx) {
		var err error
		s, err = servicenotify.Status(tx, targets, workspace, service)
		require(t, err)
	})
	return s
}

func deliver(t *testing.T, db *sql.DB, targets []servicenotify.Target) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- servicenotify.Run(ctx, db, targets) }()
	for {
		s := state(t, db, targets)
		if s.Failed+s.Dropped != 0 {
			t.Fatal("notification failed", s)
		}
		if s.Pending == 0 {
			cancel()
			require(t, <-done)
			return
		}
		select {
		case err := <-done:
			t.Fatal("worker exited with pending deliveries", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// The executable is tested without a browser or the Node receiver.
// Only the caller-supplied, freshly built inbox and private IPv4 fixtures run.
func TestLocalServiceInbox(t *testing.T) {
	executable := os.Getenv("BLUE_TEST_INBOX")
	if executable == "" {
		t.Skip("set BLUE_TEST_INBOX to the local blue-inbox executable")
	}
	if !filepath.IsAbs(executable) {
		t.Fatal("use an absolute path")
	}
	receiver := recipient{executable, filepath.Join(t.TempDir(), "mail")}
	outage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	t.Cleanup(outage.Close)
	p := outage.Listener.Addr().(*net.TCPAddr)
	if p.IP.String() != "127.0.0.1" {
		t.Fatal("expected private IPv4 listener")
	}
	var target servicenotify.Target
	receiver.command(t, &target, "init", "-workspace", workspace, "-service", service, "-receiver", "duty", "-port", strconv.Itoa(p.Port))
	if target.Workspace != workspace || target.Service != service || target.ID != "duty" || target.Port != p.Port || target.Channel != "webhook" {
		t.Fatal("unexpected application configuration")
	}
	receivers := []servicenotify.Target{target}
	path := filepath.Join(t.TempDir(), "test.db")
	db := sqlite(t, path)
	incident := servicenotify.Message{Key: strings.Repeat("1", 64), CaseID: "case-" + strings.Repeat("2", 24),
		Kind: "incident", Rule: "service_stopped", Severity: "medium"}
	update(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec("CREATE TABLE services(w TEXT,sid TEXT,PRIMARY KEY(w,sid)); INSERT INTO services VALUES('svc-site','site')")
		require(t, err)
		require(t, servicenotify.Install(tx))
		require(t, servicenotify.Configure(tx, receivers, workspace, service, "duty", "medium", true))
		require(t, servicenotify.Enqueue(tx, receivers, workspace, service, incident))
		recovery := incident
		recovery.Kind = "recovery"
		recovery.Severity = "low"
		require(t, servicenotify.Enqueue(tx, receivers, workspace, service, recovery))
	})
	// Confirm the outage and restart the sender before going back online.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- servicenotify.Run(ctx, db, receivers) }()
	timeout := time.Now().Add(4 * time.Second)
	for {
		s := state(t, db, receivers)
		if s.Pending == 2 && s.Deliveries[1].Reason == "receiver_busy" {
			if s.Deliveries[0].Attempts != 0 {
				t.Fatal("recovery overtook original incident")
			}
			break
		}
		if time.Now().After(timeout) {
			t.Fatal("missing durable retry")
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	require(t, <-done)
	require(t, db.Close())
	outage.Close()
	stop := receiver.start(t)
	db = sqlite(t, path)
	deliver(t, db, receivers)
	s := state(t, db, receivers)
	if len(s.Deliveries) != 2 || s.Deliveries[1].Attempts != 2 || s.Deliveries[0].Attempts != 1 {
		t.Fatal(s)
	}
	var list []serviceinbox.Entry
	receiver.command(t, &list, "list", "-json")
	if len(list) != 2 || list[0].Kind != "recovery" || list[1].Kind != "incident" ||
		list[0].CaseID != incident.CaseID || list[1].CaseID != incident.CaseID || list[1].ID != s.Deliveries[1].ID ||
		list[0].ID != s.Deliveries[0].ID {
		t.Fatal("recipient and sender histories diverged")
	}
	var read serviceinbox.Entry
	receiver.command(t, &read, "checkout", "-id", list[1].ID)
	if read.CheckedAt == nil || state(t, db, receivers).Deliveries[1].AcknowledgedAt != "" {
		t.Fatal("local checkout changed the panel")
	}
	// Reproduce an uncertain acknowledgement. The inbox stores the exact
	// message but the sender still has a queued job. Restart both sides.
	update(t, db, func(tx *sql.Tx) {
		_, err := servicenotify.Test(tx, receivers, workspace, service, "duty")
		require(t, err)
	})
	d := state(t, db, receivers).Deliveries[0]
	body := fmt.Sprintf(`{"version":1,"delivery_id":"%s","workspace":"svc-site","service":"site","receiver":"duty","kind":"test","case_id":"","rule":"","route":"","severity":"low","created_at":"%s","summary":"Blue SOC notification channel test. No incident or action was created."}`, d.ID, d.CreatedAt)
	postCtx, cancelPost := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelPost()
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, outage.URL+"/notify", bytes.NewBufferString(body))
	require(t, err)
	req.Header.Set("Idempotency-Key", d.ID)
	req.Header.Set("Content-Type", "application/json")
	transport := http.Transport{DisableKeepAlives: true}
	resp, err := transport.RoundTrip(req)
	require(t, err)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatal("missing first recipient commit", resp.StatusCode)
	}
	stop()
	require(t, db.Close())
	db = sqlite(t, path)
	stop = receiver.start(t)
	deliver(t, db, receivers)
	var status serviceinbox.Status
	receiver.command(t, &status, "status")
	if status.Unread != 2 || status.Retained != 3 || status.Rotated != 0 {
		t.Fatal(status)
	}
	receiver.command(t, &list, "list", "-all", "-json")
	if len(list) != 3 || list[0].ID != d.ID || list[2].CheckedAt == nil || list[2].ID != read.ID {
		t.Fatal("duplicate delivery or lost checkout")
	}
	final := state(t, db, receivers)
	if final.Deliveries[0].Status != "accepted" || final.Deliveries[2].AcknowledgedAt != "" {
		t.Fatal(final)
	}
	stop()
	t.Log("one retry, ordered incident and recovery, three unique deliveries after replay, one local checkout and zero console acknowledgements")
}
