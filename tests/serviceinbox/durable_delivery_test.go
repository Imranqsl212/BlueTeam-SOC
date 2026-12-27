//go:build cgo && unix

package serviceinbox_test

import (
	"context"
	"database/sql"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/serviceinbox"
	"bluesoc/internal/servicenotify"
)

// No browser or external process participates. The first attempt gets a
// temporary refusal. The second commits to Blue Inbox, but the connection
// closes before the sender sees the acknowledgement. Restart both stores
// with the incident and its recovery still pending.
func TestDurableDeliveryAfterLostReply(t *testing.T) {
	root := t.TempDir()
	path, mail := filepath.Join(root, "outbox.db"), filepath.Join(root, "inbox")
	peer := httptest.NewUnstartedServer(nil)
	defer peer.Close()
	addr := peer.Listener.Addr().(*net.TCPAddr)
	if addr.IP.String() != "127.0.0.1" {
		t.Fatal("expected IPv4 loopback")
	}
	target := servicenotify.Target{Workspace: workspace, Service: service, ID: "duty", Port: addr.Port, Channel: "webhook"}
	targets := []servicenotify.Target{target}
	require(t, serviceinbox.Init(mail, target))
	box, err := serviceinbox.Open(mail)
	require(t, err)
	db := sqlite(t, path)
	alert := servicenotify.Message{Key: strings.Repeat("a", 64), CaseID: "case-" + strings.Repeat("c", 24),
		Kind: "incident", Rule: "api_errors", Route: "/api/orders", Severity: "medium"}
	recovery := alert
	recovery.Kind, recovery.Severity = "recovery", "low"
	enqueue := func(tx *sql.Tx) {
		require(t, servicenotify.Enqueue(tx, targets, workspace, service, alert))
		require(t, servicenotify.Enqueue(tx, targets, workspace, service, recovery))
	}
	update(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec("CREATE TABLE services(w TEXT,sid TEXT,PRIMARY KEY(w,sid)); INSERT INTO services VALUES('svc-site','site')")
		require(t, err)
		require(t, servicenotify.Install(tx))
		require(t, servicenotify.Configure(tx, targets, workspace, service, "duty", "medium", true))
		enqueue(tx)
	})
	queued := state(t, db, targets)
	if queued.Total != 2 || queued.Pending != 2 || len(queued.Deliveries) != 2 {
		t.Fatal("expected two pending deliveries")
	}
	incidentID, recoveryID := queued.Deliveries[1].ID, queued.Deliveries[0].ID
	var calls atomic.Int32
	peer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != "/notify" || r.Header.Get("Idempotency-Key") != incidentID {
			t.Error("unexpected request or recovery overtook the incident")
			w.WriteHeader(400)
			return
		}
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
			if err != nil || len(body) > 4096 {
				t.Error("invalid delivery size")
			} else if fresh, err := box.Accept(incidentID, body); err != nil || !fresh {
				t.Error("first durable write missing")
			}
			panic(http.ErrAbortHandler)
		default:
			t.Error("unexpected extra attempt before restart")
			w.WriteHeader(503)
		}
	})
	peer.Start()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	done := make(chan error, 1)
	go func() { done <- servicenotify.Run(ctx, db, targets) }()
	func() {
		defer func() { cancel(); require(t, <-done) }()
		for _, reason := range []string{"receiver_busy", "receiver_unavailable"} {
			for {
				s := state(t, db, targets)
				if s.Pending != 2 || s.Accepted+s.Failed+s.Dropped != 0 || s.Deliveries[0].Attempts != 0 {
					t.Fatal("unexpected sender state during outage")
				}
				if d := s.Deliveries[1]; d.Status == "retrying" && d.Reason == reason && d.NextAt != "" {
					break
				}
				if ctx.Err() != nil {
					t.Fatalf("missing retry state %s after %d attempts", reason, calls.Load())
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
	}()
	peer.Close()
	require(t, db.Close())
	receipt, err := serviceinbox.LookupReceipt(mail, incidentID)
	require(t, err)
	if calls.Load() != 2 || receipt.State != "retained" || receipt.ReceivedAt == nil {
		t.Fatal("recipient must have one durable receipt while the sender is still pending")
	}
	reopened, err := serviceinbox.Open(mail)
	require(t, err)
	ready := make(chan struct{})
	server, stop := context.WithCancel(t.Context())
	closed := make(chan error, 1)
	go func() { closed <- reopened.Serve(server, func() { close(ready) }) }()
	defer func() { stop(); require(t, <-closed) }()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("recipient did not reopen")
	}
	db = sqlite(t, path)
	update(t, db, enqueue)
	deliver(t, db, targets)
	update(t, db, enqueue)
	final := state(t, db, targets)
	if final.Total != 2 || final.Accepted != 2 || final.Pending+final.Failed+final.Dropped != 0 ||
		final.Deliveries[1].Attempts != 3 || final.Deliveries[0].Attempts != 1 {
		t.Fatal("sender did not reconcile the two deliveries after restart")
	}
	status, entries, err := reopened.List(3, true)
	require(t, err)
	if status.Retained != 2 || status.Unread != 2 || len(entries) != 2 || entries[0].ID != recoveryID ||
		entries[1].ID != incidentID || !entries[1].ReceivedAt.Equal(*receipt.ReceivedAt) {
		t.Fatal("replay changed the original receipt, duplicated it or lost recovery")
	}
	for i, d := range final.Deliveries {
		if d.ID != entries[i].ID || d.Kind != entries[i].Kind || d.CaseID != alert.CaseID || d.AcceptedAt == "" ||
			d.AcknowledgedAt != "" || d.CreatedAt != queued.Deliveries[i].CreatedAt {
			t.Fatal("recipient and sender disagree on identity or acknowledgement")
		}
	}
}
