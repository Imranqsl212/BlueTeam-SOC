//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"time"

	"bluesoc/internal/privatefs"
	gw "bluesoc/internal/servicegateway"
)

// A failed readback must not leave a completed rollback waiting for the
// panel to come back. Only this executor can remember the exact previous
// active revision. A restart drops that evidence and starts in the mode on
// disk. The new process can confirm the result, never resend the signal.
type restoreReview struct {
	previous gw.State
	next     time.Time
	attempts int
}

const maxRestoreReviews = 5

// A signal may only ask the worker to load our existing, unmodified
// observation configuration. Check both files again after every slow step.
func (e *engine) ownsRestore() bool {
	expected, err := json.Marshal(e.j)
	if err != nil {
		return false
	}
	actual, err := privatefs.ReadFile(filepath.Join(e.dir, journalName), 1<<20)
	return err == nil && bytes.Equal(actual, expected) && e.ownsConfig()
}

func (e *engine) reviewRestore() {
	s := e.j.State
	r := &e.review
	if s.Mode != gw.Observe || s.EndReason == "" || s.Verified || e.j.PendingFrom != "" ||
		r.attempts >= maxRestoreReviews || e.now().Before(r.next) {
		return
	}
	r.attempts++
	// At most five background observations, with 1, 2, 4, 8, 16 seconds
	// between attempts. A later explicit read can still confirm the result.
	defer func() { r.next = e.now().Add(time.Second << r.attempts) }()
	out := e.verify(false)
	if out.Mode == gw.Conflict {
		r.attempts = maxRestoreReviews
		return
	}
	old := r.previous
	if out.Reason != "revision_unobserved" || old.Mode != gw.Active ||
		old.OperationID != s.OperationID || !old.ExpiresAt.Equal(s.ExpiresAt) {
		return
	}
	// No response, a different worker revision or a change at the second
	// site is never permission to reload. Require the settled previous
	// revision on fresh connections, then validate the unchanged candidate.
	if !e.ownsRestore() || !e.observer.live(old, true) {
		return
	}
	r.previous = gw.State{} // consume the single retry even on failure
	if !e.ownsRestore() || e.proc.check(e.ports.config(s)) != nil || !e.ownsRestore() {
		return
	}
	if e.proc.reload() == nil {
		e.verify(true)
	}
}
