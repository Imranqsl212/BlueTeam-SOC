package serviceinbox

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
)

// Exercise the HTTP contract without opening a listener. A live sender and
// receiver run separately in the explicitly enabled integration test.
func TestRecipientReplies(t *testing.T) {
	b := fixture(t)
	request := func(raw []byte) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/notify", bytes.NewReader(raw))
		r.RemoteAddr = "127.0.0.1:12349"
		r.Host = b.address()
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key(1))
		return r
	}
	send := func(r *http.Request, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		b.receive(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
			t.Fatal(code, w.Code)
		}
		if strings.Contains(w.Body.String(), key(1)) {
			t.Fatal("replied with message content")
		}
	}
	raw := body(1)
	send(request(raw), 202)
	send(request(raw), 200)
	send(request(bytes.Replace(raw, []byte("2026-01-02"), []byte("2026-01-03"), 1)), 409)
	send(request(bytes.Replace(raw, []byte("duty"), []byte("backup"), 1)), 403)
	send(request(body(2)), 400)
	send(request(bytes.Repeat([]byte("x"), maxMessage+1)), 400)
	r := request(raw)
	r.Method = http.MethodGet
	send(r, 404)
	lock, err := privatefs.TryLock(filepath.Join(b.dir, "state.lock"))
	must(t, err)
	send(request(raw), 503)
	must(t, lock.Close())
	status, _, err := b.List(0, false)
	must(t, err)
	if status.Retained != 1 || status.Unread != 1 {
		t.Fatal(status)
	}
}

func TestUnavailableExecutorAndCancellation(t *testing.T) {
	b := fixture(t)
	lock, err := privatefs.TryLock(filepath.Join(b.dir, "serve.lock"))
	must(t, err)
	defer lock.Close()
	unexpected := func() { t.Fatal("unexpected listener") }
	if err = b.Serve(t.Context(), unexpected); !errors.Is(err, ErrServe) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = b.Serve(ctx, unexpected); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
