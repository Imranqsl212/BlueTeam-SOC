//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// Interleave an independent operator action or a deadline with a specific
// observation. Neither real sleeps nor a particular goroutine order are needed.
type controlledReadback struct {
	*stand
	onLive     func(gw.State, bool) bool
	onControls func(gw.State)
}

func (o controlledReadback) live(s gw.State, wait bool) bool {
	if o.onLive != nil {
		return o.onLive(s, wait)
	}
	return o.stand.live(s, wait)
}

func (o controlledReadback) controls(s gw.State) (gw.Controls, bool) {
	if o.onControls != nil {
		o.onControls(s)
	}
	return o.stand.controls(s)
}

func markConfig(t *testing.T, e *engine) []byte {
	t.Helper()
	name := filepath.Join(e.dir, configName)
	changed := append(read(t, name), []byte("# independent operator revision\n")...)
	if err := os.WriteFile(name, changed, 0600); err != nil {
		t.Fatal(err)
	}
	return changed
}

func TestReadbackCannotHideOperatorEdit(t *testing.T) {
	for _, phase := range []string{"live", "offline", "controls", "failed_controls"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			f.controlsDown = phase == "controls" || phase == "failed_controls"
			e.execute(c)
			f.clock = f.clock.Add(2 * time.Second)
			f.controlsDown = phase == "failed_controls"
			var changed []byte
			e.observer = controlledReadback{stand: f, onLive: func(s gw.State, wait bool) bool {
				if phase == "live" || phase == "offline" {
					changed = markConfig(t, e)
				}
				return phase != "offline"
			}, onControls: func(gw.State) {
				changed = markConfig(t, e)
			}}
			state := e.execute(gw.Command{Action: "status"}).State
			if state.Mode != gw.Conflict || state.Verified || state.Reason != "file_changed" ||
				f.reloads != 1 || !bytes.Equal(changed, read(t, filepath.Join(e.dir, configName))) {
				t.Fatalf("mode=%s verified=%v reason=%s reloads=%d", state.Mode, state.Verified, state.Reason, f.reloads)
			}
		})
	}
}

func TestRestartRejectsOperatorEditDuringValidation(t *testing.T) {
	e, f, c := setup(t)
	e.execute(c)
	var changed []byte
	f.onCheck = func() { changed = markConfig(t, e) }
	if err := e.open(); !errors.Is(err, gw.ErrConflict) {
		t.Fatalf("startup after validation-time edit returned %v", err)
	}
	if f.reloads != 1 || !bytes.Equal(changed, read(t, filepath.Join(e.dir, configName))) {
		t.Fatal("operator configuration changed on startup")
	}
}

func TestExpiryCrossingDuringReadback(t *testing.T) {
	for _, phase := range []string{"live", "offline", "controls", "failed_controls"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			f.controlsDown = phase == "controls" || phase == "failed_controls"
			active := e.execute(c).State
			f.clock = active.ExpiresAt.Add(-time.Millisecond)
			f.controlsDown = false
			e.observer = controlledReadback{stand: f, onLive: func(s gw.State, wait bool) bool {
				if s.Mode == gw.Active && (phase == "live" || phase == "offline") {
					f.clock = active.ExpiresAt
					return phase == "live"
				}
				return true
			}, onControls: func(s gw.State) {
				if s.Mode == gw.Active {
					f.clock = active.ExpiresAt
				}
				f.controlsDown = s.Mode == gw.Active && phase == "failed_controls"
			}}
			state := e.execute(gw.Command{Action: "status"}).State
			if !state.Verified || state.Mode != gw.Observe || state.EndReason != "expired" ||
				!state.EndedAt.Equal(active.ExpiresAt) || f.reloads != 2 {
				t.Fatalf("mode=%s verified=%v end=%s reloads=%d", state.Mode, state.Verified, state.EndReason, f.reloads)
			}
		})
	}
}

func TestUnconfirmedRestoreFinishesWithoutPanel(t *testing.T) {
	for _, phase := range []string{"manual", "expired", "restart"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			active := e.execute(c).State
			f.controlsDown = true
			if phase == "manual" {
				if r := e.execute(rollback(c)); r.Error != "unconfirmed" || r.State.Reason != "controls_unobserved" {
					t.Fatal(r)
				}
			} else {
				f.clock = active.ExpiresAt
				e.expire()
			}
			if phase == "restart" {
				e = boot(t, e.dir, f)
				if s := e.verify(true); s.Mode != gw.Unconfirmed {
					t.Fatal(s)
				}
			}
			pending := e.j.State
			if pending.Verified || pending.Mode != gw.Observe || !pending.EndedAt.IsZero() {
				t.Fatal(pending)
			}
			before, err := os.Stat(filepath.Join(e.dir, configName))
			if err != nil {
				t.Fatal(err)
			}
			f.controlsDown = false
			f.clock = f.clock.Add(2 * time.Second)
			e.expire()
			closed := e.j.State
			if !closed.Verified || closed.Version != pending.Version || closed.EndReason != pending.EndReason ||
				!closed.EndedAt.Equal(f.clock) || !closed.ExpiresAt.Equal(active.ExpiresAt) {
				t.Fatalf("verified=%v end=%s ended_at=%v", closed.Verified, closed.EndReason, closed.EndedAt)
			}
			observations := f.observations
			for range 10 {
				f.clock = f.clock.Add(time.Minute)
				e.expire()
			}
			after, err := os.Stat(filepath.Join(e.dir, configName))
			if err != nil || !os.SameFile(before, after) || f.reloads != 2 || f.observations != observations || e.j.State != closed {
				t.Fatal("reissued changes or controls after confirmation", err)
			}
		})
	}
}

func TestRestoreSignalRequiresProvenPreviousRevision(t *testing.T) {
	for _, phase := range []string{"recovered", "still_old", "unknown", "edit_during_readback", "edit_during_check", "check_failed"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			active := e.execute(c).State
			var previousProbes int
			var changed []byte
			e.observer = controlledReadback{stand: f, onLive: func(s gw.State, wait bool) bool {
				if s.Mode == gw.Observe {
					return f.reloads == 3 && phase == "recovered"
				}
				if s.Version != active.Version || s.Mode != gw.Active || !wait {
					t.Fatal("retry did not require the settled previous active revision")
				}
				previousProbes++
				if phase == "edit_during_readback" {
					changed = markConfig(t, e)
				}
				return phase != "unknown"
			}}
			f.clock = active.ExpiresAt
			e.expire()
			pending := e.j.State
			if pending.Mode != gw.Observe || pending.Verified || f.reloads != 2 {
				t.Fatal("closure was not pending readback")
			}
			filename := filepath.Join(e.dir, configName)
			before, err := os.Stat(filename)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "edit_during_check" {
				f.onCheck = func() { changed = markConfig(t, e) }
			}
			f.invalid = phase == "check_failed"
			for range 10 {
				f.clock = f.clock.Add(time.Minute)
				e.expire()
			}
			after, err := os.Stat(filename)
			if err != nil || !os.SameFile(before, after) || e.j.State.Version != pending.Version ||
				!e.j.State.ExpiresAt.Equal(active.ExpiresAt) || e.j.State.OperationID != active.OperationID {
				t.Fatal("closure must preserve identity, policy file and deadline", err)
			}
			if previousProbes == 0 || previousProbes > 5 {
				t.Fatalf("settled prior revision checks=%d", previousProbes)
			}
			expected := 2
			if phase == "recovered" || phase == "still_old" {
				expected++
			}
			if f.reloads != expected || e.j.State.Verified != (phase == "recovered") {
				t.Fatalf("reloads=%d verified=%v", f.reloads, e.j.State.Verified)
			}
			if changed != nil && !bytes.Equal(changed, read(t, filename)) {
				t.Fatal("worker discarded a later edit")
			}
		})
	}
}

func TestStartupChecksAfterOpeningControlListener(t *testing.T) {
	for _, phase := range []string{"operator", "expired"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			active := e.execute(c).State
			f.clock = active.ExpiresAt.Add(-time.Millisecond)
			e = boot(t, e.dir, f)
			f.clock = active.ExpiresAt
			if phase == "operator" {
				changed := markConfig(t, e)
				err := e.readyToStart()
				if !errors.Is(err, gw.ErrConflict) || !bytes.Equal(changed, read(t, filepath.Join(e.dir, configName))) {
					t.Fatal("launch did not protect the latest edit", err)
				}
				return
			}
			if err := e.readyToStart(); err != nil || e.j.State.Mode != gw.Observe ||
				e.j.State.EndReason != "expired" || !e.j.State.ExpiresAt.Equal(active.ExpiresAt) || f.reloads != 1 {
				t.Fatal("lease elapsed while the control listener was opening", err, e.j.State)
			}
		})
	}
}

func TestRestoreDoesNotSignalAfterRestartOrObservedTarget(t *testing.T) {
	for _, phase := range []string{"restart", "observed", "journal_edit", "conflict"} {
		t.Run(phase, func(t *testing.T) {
			e, f, c := setup(t)
			active := e.execute(c).State
			f.clock = active.ExpiresAt
			f.controlsDown = true
			f.offline = phase != "observed"
			e.expire()
			if e.j.State.Verified || e.j.State.Mode != gw.Observe {
				t.Fatal("test requires unconfirmed closure")
			}
			name := filepath.Join(e.dir, configName)
			switch phase {
			case "restart":
				e = boot(t, e.dir, f)
			case "journal_edit":
				if err := os.WriteFile(filepath.Join(e.dir, journalName), []byte("operator review"), 0600); err != nil {
					t.Fatal(err)
				}
			case "conflict":
				data := read(t, name)
				markConfig(t, e)
				if state := e.execute(gw.Command{Action: "status"}).State; state.Mode != gw.Conflict {
					t.Fatal(state)
				}
				if err := os.WriteFile(name, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			e.observer = controlledReadback{stand: f, onLive: func(s gw.State, wait bool) bool {
				return s.Mode == gw.Active && s.Version == active.Version
			}}
			for range 8 {
				f.clock = f.clock.Add(time.Minute)
				e.expire()
			}
			if f.reloads != 2 || e.j.State.Verified || !e.j.State.EndedAt.IsZero() {
				t.Fatal("a stale receipt triggered a reload or confirmation", f.reloads, e.j.State)
			}
		})
	}
}

func TestRestoreReviewBackoffAndLateExplicitReconciliation(t *testing.T) {
	e, f, c := setup(t)
	active := e.execute(c).State
	f.clock = active.ExpiresAt
	f.controlsDown = true
	e.expire()
	if f.observations != 2 {
		t.Fatal("expected one active and one rollback control set")
	}
	for i, interval := range []int{1, 2, 4, 8, 16} {
		f.clock = f.clock.Add(time.Duration(interval)*time.Second - time.Nanosecond)
		e.expire()
		if f.observations != 2+i {
			t.Fatal("review happened too early", i, f.observations)
		}
		f.clock = f.clock.Add(time.Nanosecond)
		e.expire()
		if f.observations != 3+i {
			t.Fatal("review did not run at its deadline", i, f.observations)
		}
	}
	f.controlsDown = false
	for range 5 {
		f.clock = f.clock.Add(time.Hour)
		e.expire()
	}
	if f.observations != 7 || e.j.State.Verified || f.reloads != 2 {
		t.Fatal("automatic review did not stop at its cap")
	}
	reconciled := e.execute(gw.Command{Action: "status"}).State
	if !reconciled.Verified || reconciled.Mode != gw.Observe || reconciled.EndReason != "expired" ||
		!reconciled.EndedAt.Equal(f.clock) || f.reloads != 2 || f.observations != 8 {
		t.Fatal("later explicit confirmation lost the rollback", reconciled)
	}
}

// The one-second key window must elapse after the actual pair. Starting
// this timer before a delayed first request lets a retry straddle refill.
func TestControlRetrySpacingUsesCompletedObservation(t *testing.T) {
	e, f, c := setup(t)
	f.controlsDown = true
	e.observer = controlledReadback{stand: f, onControls: func(gw.State) {
		f.clock = f.clock.Add(650 * time.Millisecond)
	}}
	unknown := e.execute(c).State
	if unknown.Verified || unknown.Mode != gw.Unconfirmed || f.observations != 1 {
		t.Fatal("first control failure missing")
	}
	f.controlsDown = false
	e.observer = f
	f.clock = f.clock.Add(time.Second - time.Nanosecond)
	status := gw.Command{Action: "status"}
	if s := e.execute(status).State; s.Verified || s.Reason != "controls_unobserved" || f.observations != 1 {
		t.Fatal("second pair began within the previous observation window", f.observations)
	}
	f.clock = f.clock.Add(time.Nanosecond)
	s := e.execute(status).State
	if !s.Verified || s.Mode != gw.Active || s.Version != unknown.Version || s.ExpiresAt != unknown.ExpiresAt ||
		f.observations != 2 || f.reloads != 1 {
		t.Fatal("exactly one new observation expected after the full interval", f.observations, f.reloads)
	}
}
