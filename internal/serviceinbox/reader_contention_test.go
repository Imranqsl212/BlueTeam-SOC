package serviceinbox

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Let the concurrent List finish when the receiver first waits for the
// journal. This forces overlap without guessing how long a read takes.
type readerWaitContext struct {
	context.Context
	onWait func()
}

func (c readerWaitContext) Done() <-chan struct{} {
	c.onWait()
	return c.Context.Done()
}

func pauseList(t *testing.T, box *Inbox) func() {
	t.Helper()
	reader, err := Open(box.dir)
	must(t, err)
	reading, release := make(chan struct{}), make(chan struct{})
	reader.available = func(dir string) (uint64, error) {
		close(reading) // List holds the shared state lock here.
		<-release
		return availableBytes(dir)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := reader.List(MaxEntries, true)
		done <- err
	}()
	select {
	case <-reading:
	case err := <-done:
		t.Fatalf("list returned before checking storage: %v", err)
	}
	finishRead := sync.OnceFunc(func() {
		close(release)
		must(t, <-done)
	})
	t.Cleanup(finishRead)
	return finishRead
}

func sendIncident(t *testing.T, box *Inbox, ctx context.Context, want int) {
	t.Helper()
	id := key(2)
	raw, err := json.Marshal(map[string]any{
		"version": 1, "delivery_id": id, "workspace": "svc-site", "service": "site", "receiver": "duty",
		"kind": "incident", "case_id": "case-aaaaaaaaaaaaaaaaaaaaaaaa", "severity": "medium",
		"rule": "api_errors", "route": "/api/orders", "created_at": epoch,
		"summary": "The service recorded an availability or latency change. Check deployment and gateway evidence.",
	})
	must(t, err)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/notify", bytes.NewReader(raw))
	r.RemoteAddr = "127.0.0.1:12349"
	r.Host = box.address()
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", id)
	w := httptest.NewRecorder()
	box.receive(w, r)
	if w.Code != want {
		t.Fatalf("delivery returned HTTP %d, want %d", w.Code, want)
	}
}

func TestIncidentDeliveredDuringBriefList(t *testing.T) {
	box := fixture(t)
	_, err := box.Accept(key(1), body(1))
	must(t, err)
	sendIncident(t, box, readerWaitContext{t.Context(), pauseList(t, box)}, http.StatusAccepted)
	sendIncident(t, box, t.Context(), http.StatusOK)
	reopened, err := Open(box.dir)
	must(t, err)
	status, entries, err := reopened.List(MaxEntries, true)
	must(t, err)
	if status.Unread != 2 || len(entries) != 2 || entries[0].ID != key(2) || entries[0].Kind != "incident" || entries[1].ID != key(1) {
		t.Fatal("expected exactly the incident and the earlier test receipt")
	}
}

func TestIncidentCanceledDuringBriefList(t *testing.T) {
	box := fixture(t)
	_, err := box.Accept(key(1), body(1))
	must(t, err)
	path := filepath.Join(box.dir, stateName)
	before, err := os.ReadFile(path)
	must(t, err)
	finishRead := pauseList(t, box)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sendIncident(t, box, readerWaitContext{ctx, func() {
		cancel()
		finishRead()
	}}, http.StatusServiceUnavailable)
	if ctx.Err() != context.Canceled {
		t.Fatal("request returned before cancellation")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	status, entries, err := box.List(MaxEntries, true)
	must(t, err)
	if !bytes.Equal(before, after) || status.Unread != 1 || len(entries) != 1 || entries[0].ID != key(1) {
		t.Fatal("canceled request changed the inbox journal")
	}
}
