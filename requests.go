package main

import (
	"net/http"
	"sync"
)

// requestTracker keeps the receiver lease until both HTTP servers have
// finished all handlers, even if a graceful shutdown reaches its deadline.
type requestTracker struct {
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
}

func (t *requestTracker) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			http.Error(w, "server shutting down", http.StatusServiceUnavailable)
			return
		}
		t.active.Add(1)
		t.mu.Unlock()
		defer t.active.Done()
		next.ServeHTTP(w, r)
	})
}

func (t *requestTracker) closeAndWait() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.active.Wait()
}
