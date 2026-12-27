package serviceinbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"bluesoc/internal/privatefs"
)

var ErrServe = errors.New("local inbox unavailable, check the configured port and service status")

func (b *Inbox) address() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(b.target.Port))
}

type reply struct {
	Accepted  bool   `json:"accepted"`
	Duplicate bool   `json:"duplicate"`
	Reason    string `json:"reason,omitempty"`
}

func respond(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(reply{status == http.StatusOK || status == http.StatusAccepted, status == http.StatusOK, reason})
}

// Serve only the one application-generated message shape. Listing and
// checkout use the private files and have no HTTP route.
func (b *Inbox) receive(w http.ResponseWriter, r *http.Request) {
	from, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || from != "127.0.0.1" || r.Host != b.address() || r.RequestURI != "/notify" || r.Method != http.MethodPost {
		respond(w, http.StatusNotFound, "unavailable")
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || r.Header.Get("Content-Type") != "application/json" || r.ContentLength < 1 || r.ContentLength > maxMessage {
		respond(w, http.StatusBadRequest, "invalid_message")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMessage+1))
	if err != nil || int64(len(body)) != r.ContentLength {
		respond(w, http.StatusBadRequest, "invalid_message")
		return
	}
	created, err := b.acceptRequest(r.Context(), keys[0], body)
	switch err {
	case nil:
		if created {
			respond(w, http.StatusAccepted, "")
		} else {
			respond(w, http.StatusOK, "")
		}
	case ErrRecipient:
		respond(w, http.StatusForbidden, "wrong_recipient")
	case ErrConflict:
		respond(w, http.StatusConflict, "delivery_conflict")
	case ErrMessage:
		respond(w, http.StatusBadRequest, "invalid_message")
	case ErrBusy:
		respond(w, http.StatusServiceUnavailable, "busy")
	default:
		respond(w, http.StatusInsufficientStorage, storageReason(err))
	}
}

// A concurrent list or receipt lookup holds a shared journal lock. Avoid
// consuming an entire sender retry for a brief read. ErrBusy is only returned
// before journal access, so a retry cannot repeat a partially completed write.
// Leave most of the sender's two-second budget for storage and the response.
func (b *Inbox) acceptRequest(ctx context.Context, key string, body []byte) (bool, error) {
	deadline := time.Now().Add(500 * time.Millisecond)
	pause := 5 * time.Millisecond
	for ctx.Err() == nil && time.Now().Before(deadline) {
		created, err := b.Accept(key, body)
		if err != ErrBusy {
			return created, err
		}
		if time.Until(deadline) <= pause {
			break
		}
		select {
		case <-ctx.Done():
			return false, ErrBusy
		case <-time.After(pause):
		}
		pause = min(2*pause, 40*time.Millisecond)
	}
	return false, ErrBusy
}

// Serve binds only the configured IPv4 loopback port. The server never
// dials out. The caller owns the context and any process supervision.
func (b *Inbox) Serve(ctx context.Context, ready func()) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !validTarget(b.target) {
		return ErrConfig
	}
	lock, err := privatefs.TryLock(filepath.Join(b.dir, "serve.lock"))
	if err != nil {
		return ErrServe
	}
	defer lock.Close()
	if _, _, err = b.List(0, false); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", b.address())
	if err != nil {
		return ErrServe
	}
	defer listener.Close()
	server := &http.Server{Handler: http.HandlerFunc(b.receive), ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 8192,
		ErrorLog: log.New(io.Discard, "", 0)}
	server.SetKeepAlivesEnabled(false)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	if ready != nil {
		ready()
	}
	select {
	case <-done:
		return ErrServe
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(deadline) != nil {
			_ = server.Close()
			return ErrServe
		}
		if !errors.Is(<-done, http.ErrServerClosed) {
			return ErrServe
		}
		return nil
	}
}
