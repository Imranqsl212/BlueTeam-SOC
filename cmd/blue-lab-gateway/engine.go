//go:build unix

package main

import (
	"errors"
	"slices"
	"sync"
	"time"

	gw "bluesoc/internal/servicegateway"
)

type runner interface {
	check([]byte) error
	reload() error
}
type verifier interface {
	live(gw.State, bool) bool
	controls(gw.State) (gw.Controls, bool)
}

// Keep the clock, disk checks and gateway observation together under the
// executor lock. The panel cannot suspend expiration by going offline.
type engine struct {
	sync.Mutex
	dir         string
	ports       ports
	proc        runner
	observer    verifier
	now         func() time.Time
	j           journal
	lastAttempt time.Time
	deadline    time.Time
	review      restoreReview
}

// UTC covers a sleeping host and survives restarts. While running, retain
// Go's monotonic reading as an independent upper bound if wall time moves
// backwards. An implausible future start cannot justify keeping a lease.
func (e *engine) elapsed(s gw.State) bool {
	if s.Mode != gw.Active {
		return false
	}
	now := e.now()
	return now.Before(s.StartedAt) || !now.Before(s.ExpiresAt) ||
		!e.deadline.IsZero() && !now.Before(e.deadline)
}

func (e *engine) due() bool { return e.elapsed(e.j.State) }

func (e *engine) uncertain(mode, reason string) gw.State {
	state := e.j.State
	state.Mode = mode
	state.Verified = false
	state.Reason = reason
	return state
}

// Readback can block while another editor works or a lease ends. A cached
// receipt is valid only while we still own this revision and its time window.
func (e *engine) changed() (gw.State, bool) {
	if !e.ownsConfig() {
		e.review.previous = gw.State{}
		return e.uncertain(gw.Conflict, "file_changed"), true
	}
	if e.due() {
		return e.change(e.ending("expired")), true
	}
	return gw.State{}, false
}

func (e *engine) verify(wait bool) gw.State {
	if out, changed := e.changed(); changed {
		return out
	}
	s := e.j.State
	live := e.observer.live(s, wait || !s.Verified)
	if out, changed := e.changed(); changed {
		return out
	}
	if !live {
		return e.uncertain(gw.Unconfirmed, "revision_unobserved")
	}
	if s.Mode == gw.Observe {
		// The target has been witnessed. A failed order control below may
		// require fresh observations, never another reload.
		e.review.previous = gw.State{}
	}
	if s.Verified {
		return s
	}
	if s.OperationID != "" {
		// Reconcile missing acknowledgements without another reload.
		if !wait && e.now().Sub(e.lastAttempt) < time.Second {
			return e.uncertain(gw.Unconfirmed, "controls_unobserved")
		}
		controls, ok := e.observer.controls(s)
		// Start the one-second spacing after the actual requests. Time
		// waiting for the first request cannot refill a key it has yet to use.
		e.lastAttempt = e.now()
		if out, changed := e.changed(); changed {
			return out
		}
		if !ok {
			out := e.uncertain(gw.Unconfirmed, "controls_unobserved")
			out.Controls = controls
			return out
		}
		s.Controls = controls
	}
	s.Verified = true
	s.LastVerifiedAt = e.now().UTC()
	if s.EndReason != "" && s.EndedAt.IsZero() {
		s.EndedAt = s.LastVerifiedAt
	}
	next := e.j
	next.State = s
	if e.save(next) != nil {
		return e.uncertain(gw.Unconfirmed, "journal_unavailable")
	}
	if out, changed := e.changed(); changed {
		return out
	}
	return s
}

func (e *engine) change(next journal) gw.State {
	previous := e.j.State
	if !e.ownsConfig() {
		return e.uncertain(gw.Conflict, "file_changed")
	}
	if err := e.install(next); err != nil {
		switch {
		case errors.Is(err, gw.ErrConflict):
			return e.uncertain(gw.Conflict, "file_changed")
		case errors.Is(err, errElapsed):
			return e.uncertain(gw.Unconfirmed, "expired_before_reload")
		case errors.Is(err, errProcess):
			return e.uncertain(gw.Unconfirmed, "configuration_rejected")
		default:
			return e.uncertain(gw.Unconfirmed, "journal_unavailable")
		}
	}
	e.review = restoreReview{}
	if !e.ownsConfig() {
		return e.uncertain(gw.Conflict, "file_changed")
	}
	if next.State.Mode == gw.Observe {
		e.review.previous = previous
		defer func() { e.review.next = e.now().Add(time.Second) }()
	}
	// A slow journal sync may have consumed the rest of a short lease
	// after validation. Never signal nginx to load that expired revision.
	if next.State.Mode == gw.Active && e.due() {
		restored := e.change(e.ending("expired"))
		if restored.Mode == gw.Observe {
			return e.uncertain(gw.Unconfirmed, "expired_before_reload")
		}
		return restored
	}
	if e.proc.reload() != nil {
		return e.uncertain(gw.Unconfirmed, "reload_unobserved")
	}
	return e.verify(true)
}

func (e *engine) expire() {
	e.Lock()
	defer e.Unlock()
	if e.due() {
		e.change(e.ending("expired"))
		return
	}
	e.reviewRestore()
}

func outcome(s gw.State) gw.Reply {
	switch s.Mode {
	case gw.Conflict:
		return gw.Reply{State: s, Error: "conflict"}
	case gw.Unconfirmed:
		return gw.Reply{State: s, Error: "unconfirmed"}
	}
	return gw.Reply{State: s}
}

func invalid() gw.Reply {
	return gw.Reply{State: gw.State{Mode: gw.Unconfirmed, Reason: "invalid_request"}, Error: "invalid"}
}

func (e *engine) execute(c gw.Command) gw.Reply {
	e.Lock()
	defer e.Unlock()
	q := c.Request
	switch c.Action {
	case "status":
		if q != (gw.Request{}) {
			return invalid()
		}
	case "apply":
		if q.DurationSeconds == 0 {
			q.DurationSeconds = gw.DefaultSeconds
		}
		if !validID.MatchString(q.OperationID) || !validVersion.MatchString(q.ExpectedVersion) ||
			q.DurationSeconds < 1 || q.DurationSeconds > gw.DefaultSeconds {
			return invalid()
		}
	case "rollback":
		if !validID.MatchString(q.OperationID) || q.ExpectedVersion != "" || q.DurationSeconds != 0 {
			return invalid()
		}
	default:
		return invalid()
	}

	s := e.verify(false)
	if c.Action == "status" {
		return gw.Reply{State: s}
	}
	if s.Mode == gw.Conflict {
		return outcome(s)
	}
	if c.Action == "rollback" {
		if q.OperationID != s.OperationID {
			return gw.Reply{State: s, Error: "conflict"}
		}
		// A lost probe must not disable an otherwise safe rollback of the
		// same operation. The on-disk digest is checked again before writing.
		if e.j.State.Mode == gw.Observe {
			return outcome(s)
		}
		return outcome(e.change(e.ending("manual")))
	}

	// Repeated delivery does not extend the lease or reapply a closed action.
	if q == e.j.Request {
		return outcome(s)
	}
	if !s.Verified {
		return outcome(s)
	}
	if s.Mode != gw.Observe || s.Version != q.ExpectedVersion || slices.Contains(e.j.Used, q.OperationID) {
		return gw.Reply{State: s, Error: "conflict"}
	}
	if len(e.j.Used) == maxOperations {
		return outcome(e.uncertain(gw.Conflict, "lab_capacity_reached"))
	}
	start := e.now()
	e.deadline = start.Add(time.Duration(q.DurationSeconds) * time.Second)
	next := journal{
		State: gw.State{Mode: gw.Active, OperationID: q.OperationID, StartedAt: start.UTC(),
			ExpiresAt: e.deadline.UTC()},
		Request: q,
		Used:    append(slices.Clone(e.j.Used), q.OperationID),
	}
	return outcome(e.change(next))
}
