package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bluesoc/internal/team"
)

type cancelStreamWriter struct {
	header http.Header
	status int
	cancel context.CancelFunc
	once   sync.Once
	mu     sync.Mutex
	body   bytes.Buffer
}

func (w *cancelStreamWriter) Header() http.Header { return w.header }
func (w *cancelStreamWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *cancelStreamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.body.Write(p)
	if bytes.Contains(p, []byte("event: telemetry")) {
		w.once.Do(w.cancel)
	}
	return n, err
}
func (w *cancelStreamWriter) Flush() {}
func (w *cancelStreamWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

func TestLiveHTTPResumeFrame(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))
	rows, err := store.DB.Query("SELECT rowid,id,data FROM events WHERE w=? ORDER BY rowid LIMIT 2", Demo)
	if err != nil {
		t.Fatal(err)
	}
	var cursors []string
	var ids []string
	for rows.Next() {
		var rowID int64
		var id string
		var raw string
		if err = rows.Scan(&rowID, &id, &raw); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		cursors = append(cursors, encodeLiveCursor(rowID, raw))
		ids = append(ids, id)
	}
	if err = rows.Close(); err != nil || len(cursors) != 2 {
		t.Fatal("expected two persisted events", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	w := &cancelStreamWriter{header: make(http.Header), cancel: cancel}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8124/api/v1/live", nil).WithContext(ctx)
	req.Header.Set("X-Workspace", Demo)
	req.Header.Set("Last-Event-ID", cursors[0])
	done := make(chan struct{})
	go func() {
		store.Handler("127.0.0.1:8124", http.NotFoundHandler()).ServeHTTP(w, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("live handler did not stop after client cancellation")
	}
	if w.status != http.StatusOK || !strings.HasPrefix(w.header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected stream response: %d %q", w.status, w.header.Get("Content-Type"))
	}
	text := w.String()
	wantID := "id: " + cursors[1]
	if !strings.Contains(text, "retry: 1000") || !strings.Contains(text, wantID) {
		t.Fatalf("missing resumable SSE metadata: %q", text)
	}
	var payload LiveEvent
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "data: {") {
			if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if payload.Cursor != cursors[1] || payload.Event.ID != ids[1] {
		t.Fatalf("stream resumed at the wrong event: %+v", payload)
	}
}

func TestLiveHTTPRejectsInvalidCursorBeforeStreaming(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))
	for _, test := range []struct {
		name, after, header string
	}{
		{name: "non canonical", after: "01"},
		{name: "negative", after: "-1"},
		{name: "conflicting", after: "1", header: "2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8124/api/v1/live?after="+test.after, nil)
			req.Header.Set("X-Workspace", Demo)
			if test.header != "" {
				req.Header.Set("Last-Event-ID", test.header)
			}
			out := httptest.NewRecorder()
			store.Handler("127.0.0.1:8124", http.NotFoundHandler()).ServeHTTP(out, req)
			if out.Code != http.StatusBadRequest || !json.Valid(out.Body.Bytes()) || strings.Contains(out.Header().Get("Content-Type"), "text/event-stream") {
				t.Fatalf("invalid cursor reached stream: %d %q %s", out.Code, out.Header().Get("Content-Type"), out.Body.String())
			}
		})
	}
}

func TestLiveHTTPRequiresExplicitResyncForExpiredCursor(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8124/api/v1/live?after="+encodeLiveCursor(999999, "missing"), nil)
	req.Header.Set("X-Workspace", Demo)
	out := httptest.NewRecorder()
	store.Handler("127.0.0.1:8124", http.NotFoundHandler()).ServeHTTP(out, req)
	if out.Code != http.StatusConflict || !json.Valid(out.Body.Bytes()) {
		t.Fatalf("expired cursor did not require resynchronization: %d %s", out.Code, out.Body.String())
	}
	if strings.Contains(out.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(out.Body.String(), "reconnect without it after review") {
		t.Fatalf("expired cursor response is not actionable: %q %s", out.Header().Get("Content-Type"), out.Body.String())
	}
}

func TestStreamLiveFramesDoesNotLoseTerminalErrorsWhenEventsClose(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		event string
	}{
		{name: "unavailable", err: errors.New("fixture storage unavailable"), event: "event: unavailable"},
		{name: "revoked", err: team.ErrDenied, event: "event: access-revoked"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Repeat with both channels already ready. The select order is not a
			// protocol guarantee, so every ordering must retain the error.
			for attempt := 0; attempt < 64; attempt++ {
				events := make(chan LiveEvent)
				errorsOut := make(chan error, 1)
				errorsOut <- test.err
				close(events)
				close(errorsOut)

				out := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, "http://blue.test/api/v1/live", nil)
				authorize := func(context.Context, string) error { return nil }
				err := streamLiveFrames(out, request, Demo, LiveSubscription{Events: events, Errors: errorsOut}, authorize)
				if err != nil {
					t.Fatal(err)
				}
				if body := out.Body.String(); !strings.Contains(body, test.event) {
					t.Fatalf("attempt %d lost terminal stream state %q: %q", attempt, test.event, body)
				}
			}
		})
	}
}

type deadlineStreamRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	flushes   int
	failAt    int
}

func (r *deadlineStreamRecorder) SetWriteDeadline(t time.Time) error {
	r.deadlines = append(r.deadlines, t)
	return nil
}
func (r *deadlineStreamRecorder) FlushError() error {
	r.flushes++
	if r.flushes == r.failAt {
		return context.DeadlineExceeded
	}
	r.Flush()
	return nil
}
func TestStreamWritesRenewIndividualDeadlinesAndStopOnFailedFlush(t *testing.T) {
	out := &deadlineStreamRecorder{ResponseRecorder: httptest.NewRecorder(), failAt: 3}
	if err := writeStreamPart(out, ": keep-alive\n\n"); err != nil {
		t.Fatal(err)
	}
	first := time.Now()
	events := make(chan LiveEvent, 3)
	for _, id := range []string{"one", "two", "three"} {
		events <- LiveEvent{Cursor: id}
	}
	close(events)
	var delivered []string
	req := httptest.NewRequest("GET", "/api/v1/live", nil)
	err := streamLiveFrames(out, req, Demo, LiveSubscription{Events: events}, func(context.Context, string) error { return nil }, func(e LiveEvent) { delivered = append(delivered, e.Cursor) })
	if err != nil || len(delivered) != 1 || delivered[0] != "one" || len(out.deadlines) != 3 || out.flushes != 3 {
		t.Fatal("failed flush was treated as delivery", err, delivered, out.flushes, len(out.deadlines))
	}
	if liveWriteLimit <= liveHeartbeat || liveWriteLimit >= 50*time.Second {
		t.Fatal("stream must check in before the bounded write window closes")
	}
	for _, deadline := range out.deadlines[1:] {
		if deadline.Before(first.Add(liveWriteLimit)) || deadline.After(time.Now().Add(liveWriteLimit)) {
			t.Fatal("missing per-frame deadline")
		}
	}
}
