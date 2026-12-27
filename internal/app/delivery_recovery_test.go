//go:build cgo && unix

package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/serviceinbox"
	"bluesoc/internal/servicenotify"
)

// Leave the committed lease in place when the sender dies between a real
// Blue Inbox write and the HTTP response. The UI must report uncertainty
// until the restarted sender receives the duplicate receipt.
func TestServiceDeliveryRecoveryAfterInboxCommit(t *testing.T) {
	const (
		selector = "-test.run=^TestServiceDeliveryRecoveryAfterInboxCommit$"
		exitCode = 83
		w        = serviceTestSpace
	)
	open := func(dir string) *serviceTest {
		t.Helper()
		s, err := Open(filepath.Join(dir, "sender.db"), Seed{}, false)
		projectionCheck(t, err)
		t.Cleanup(func() { s.DB.Close() })
		projectionCheck(t, s.ConfigureServices(t.Context(), filepath.Join(dir, "services.json"), "lite", false, nil))
		return &serviceTest{t, s, s.Handler("127.0.0.1", http.NotFoundHandler())}
	}
	if len(os.Args) == 4 && os.Args[1] == selector && os.Args[2] == "--" && os.Args[3] == "sender" {
		dir, err := os.Getwd()
		projectionCheck(t, err)
		if dir != os.Getenv("BLUE_SOC_TEST_SENDER") {
			t.Fatal("unexpected child invocation")
		}
		f := open(dir)
		defer f.s.StartServiceWorkers(t.Context())()
		var signal [1]byte
		if _, err := io.ReadFull(os.Stdin, signal[:]); err != nil || signal[0] != 1 {
			t.Fatal("no durable receipt signal")
		}
		os.Exit(exitCode) // no graceful worker drain, database close or acknowledgement
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	projectionCheck(t, err)
	relay := httptest.NewUnstartedServer(nil)
	defer relay.Close()
	addr := relay.Listener.Addr().(*net.TCPAddr)
	if addr.IP.String() != "127.0.0.1" {
		t.Fatal("expected IPv4 loopback")
	}
	target := serviceReceiver{Workspace: w, Service: "shop", ID: "duty", Channel: "webhook", Port: addr.Port}
	config := serviceConfig{Workspaces: []string{w}, Receivers: []serviceReceiver{target}}
	projectionCheck(t, os.WriteFile(filepath.Join(dir, "services.json"), []byte(encode(config)), 0600))
	f := open(dir)
	f.call(w, "services", shopDefinition(), 200, nil)
	f.call(w, "services/shop/sources", sourceDefinition{ID: "nginx", Format: "nginx", Mode: "import", Resource: "gateway"}, 200, nil)
	f.call(w, dutyPath+"/configure", f.planNotice(true, "medium").saveRequest(), 200, nil)
	f.importSamples(w, "shop", apiMinuteRows(time.Now().UTC().Add(-time.Second), 6, 3, false, 200), "nginx")
	var detail serviceDetail
	f.call(w, "services/shop", nil, 200, &detail)
	if len(detail.Cases) != 1 || detail.Cases[0].Rule != "api_errors" {
		t.Fatal("missing synthetic API incident")
	}
	incident := detail.Cases[0]
	trace := "services/shop/trace?id=" + incident.Case.Alerts[0].EventID
	var initial eventPath
	f.call(w, trace, nil, 200, &initial)
	if initial.Position < 1 || len(initial.Cases) != 1 || len(initial.Cases[0].Notices) != 1 {
		t.Fatal("missing opening notice")
	}
	queued := initial.Cases[0].Notices[0]
	if queued.State != "queued" || queued.Accepted != "" || queued.Attempts != 0 {
		t.Fatal("unexpected initial delivery")
	}
	projectionCheck(t, f.s.DB.Close())

	// The relay forwards only this one delivery to an actual local receiver.
	// Its first 202 is withheld until the sending process has exited.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	projectionCheck(t, err)
	address := listener.Addr().String()
	target.Port = listener.Addr().(*net.TCPAddr).Port
	projectionCheck(t, listener.Close())
	mail := filepath.Join(dir, "inbox")
	projectionCheck(t, serviceinbox.Init(mail, target))
	box, err := serviceinbox.Open(mail)
	projectionCheck(t, err)
	server, cancel := context.WithCancel(t.Context())
	ready, closed := make(chan struct{}), make(chan error, 1)
	go func() { closed <- box.Serve(server, func() { close(ready) }) }()
	defer func() { cancel(); projectionCheck(t, <-closed) }()
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("recipient did not start")
	}

	reader, signal, err := os.Pipe()
	projectionCheck(t, err)
	defer reader.Close()
	defer signal.Close()
	var calls atomic.Int32
	repeated := make(chan time.Time, 1)
	transport := &http.Transport{DisableKeepAlives: true}
	relay.Config.Handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		at := time.Now()
		n := calls.Add(1)
		if n > 2 || r.Method != "POST" || r.RequestURI != "/notify" || r.Header.Get("Idempotency-Key") != queued.ID {
			t.Error("unexpected delivery or changed idempotency key")
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		req := r.Clone(r.Context())
		req.URL.Scheme, req.URL.Host, req.Host, req.RequestURI = "http", address, address, ""
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Error("local recipient unreachable")
			out.WriteHeader(http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		var reply struct{ Accepted, Duplicate bool }
		if json.NewDecoder(response.Body).Decode(&reply) != nil || !reply.Accepted || reply.Duplicate != (n == 2) {
			t.Error("incorrect recipient reply")
			out.WriteHeader(http.StatusBadGateway)
			return
		}
		if n == 1 {
			if response.StatusCode != http.StatusAccepted {
				t.Error("missing durable receipt")
				return
			}
			if _, err := signal.Write([]byte{1}); err != nil {
				t.Error("sender exited too soon")
				return
			}
			<-r.Context().Done()
			return
		}
		if response.StatusCode != http.StatusOK {
			t.Error("expected duplicate receipt")
		}
		repeated <- at
		out.WriteHeader(response.StatusCode)
	})
	relay.Start()
	exe, err := os.Executable()
	projectionCheck(t, err)
	ctx, end := context.WithTimeout(t.Context(), 4*time.Second)
	defer end()
	child := exec.CommandContext(ctx, exe, selector, "--", "sender")
	child.Dir, child.Stdin = dir, reader
	child.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "BLUE_SOC_TEST_SENDER=" + dir, "GORACE=atexit_sleep_ms=0"}
	output, err := child.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != exitCode {
		t.Fatalf("expected sender exit %d, got %v: %s", exitCode, err, output)
	}

	receipt := func() serviceinbox.Entry {
		t.Helper()
		status, entries, err := box.List(2, true)
		projectionCheck(t, err)
		if status.Retained != 1 || status.Unread != 1 || len(entries) != 1 || entries[0].ID != queued.ID ||
			entries[0].CaseID != incident.ID || entries[0].CheckedAt != nil || entries[0].ReceivedAt.IsZero() {
			t.Fatal("expected one unread receipt for the original incident")
		}
		return entries[0]
	}
	first := receipt()
	f = open(dir)
	check := func(state string, attempts, accepted int) servicenotify.Delivery {
		t.Helper()
		var queue servicenotify.Snapshot
		f.call(w, dutyPath, nil, 200, &queue)
		if queue.Total != 1 || len(queue.Deliveries) != 1 || queue.Pending != 1-accepted || queue.Accepted != accepted ||
			queue.Failed+queue.Dropped != 0 {
			t.Fatal("unexpected delivery counters", queue)
		}
		d := queue.Deliveries[0]
		var path eventPath
		f.call(w, trace, nil, 200, &path)
		if path.Position != initial.Position || path.Stored != initial.Stored || path.Projected != initial.Projected ||
			len(path.Cases) != 1 || path.Cases[0].ID != incident.ID || !path.Cases[0].Trigger ||
			path.Cases[0].Opened != initial.Cases[0].Opened || len(path.Cases[0].Notices) != 1 {
			t.Fatal("reopening changed the event or its incident")
		}
		n := path.Cases[0].Notices[0]
		if d.ID != queued.ID || d.CaseID != incident.ID || d.Status != state || d.Attempts != attempts ||
			d.AcknowledgedAt != "" || d.AcknowledgedBy != "" || d.RetryCount != 0 ||
			n.ID != queued.ID || n.Queued != queued.Queued || n.State != state || n.Attempts != attempts ||
			(n.Accepted != "") != (accepted == 1) || (d.AcceptedAt != "") != (accepted == 1) {
			t.Fatal("trace and sender disagree on delivery or human acknowledgement")
		}
		if accepted == 1 {
			at, err := time.Parse(time.RFC3339Nano, d.AcceptedAt)
			if err != nil || serviceStamp(at) != n.Accepted {
				t.Fatal("inconsistent channel acceptance time")
			}
		}
		return d
	}
	lease := check("sending", 1, 0)
	due, err := time.Parse(time.RFC3339Nano, lease.NextAt)
	if err != nil || !due.After(time.Now()) || calls.Load() != 1 {
		t.Fatal("expected an outstanding delivery lease")
	}
	stop := f.s.StartServiceWorkers(t.Context())
	defer stop()
	// Wait for the real lease. Do not edit the queue or advance a test clock.
	deadline := time.After(time.Until(due) + 2*time.Second)
	select {
	case at := <-repeated:
		if at.Before(due) {
			t.Fatal("sender retried before the lease expired")
		}
	case <-deadline:
		t.Fatal("sender did not recover the outstanding delivery")
	}
	for {
		var queue servicenotify.Snapshot
		f.call(w, dutyPath, nil, 200, &queue)
		if queue.Accepted == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("duplicate receipt did not reach the queue")
		case <-time.After(10 * time.Millisecond):
		}
	}
	stop()
	accepted := check("accepted", 2, 1)
	projectionCheck(t, f.s.DB.Close())
	f = open(dir)
	if got := check("accepted", 2, 1); got != accepted || got.CreatedAt != lease.CreatedAt ||
		got.NextAt != "" || calls.Load() != 2 || receipt() != first {
		t.Fatal("recovery changed the first receipt or repeated its acceptance")
	}
}
