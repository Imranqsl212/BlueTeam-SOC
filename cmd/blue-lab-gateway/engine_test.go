//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	gw "bluesoc/internal/servicegateway"
)

type stand struct {
	clock                                time.Time
	checks, reloads, observations        int
	invalid, lost, offline, controlsDown bool
	onCheck                              func()
}

func (f *stand) check([]byte) error {
	f.checks++
	if f.onCheck != nil {
		f.onCheck()
	}
	if f.invalid {
		return errProcess
	}
	return nil
}
func (f *stand) reload() error {
	f.reloads++
	if f.lost {
		return errProcess
	}
	return nil
}
func (f *stand) live(gw.State, bool) bool { return !f.offline }
func (f *stand) controls(gw.State) (gw.Controls, bool) {
	f.observations++
	return gw.Controls{Orders: 200, Second: 200}, !f.controlsDown
}
func boot(t *testing.T, dir string, f *stand) *engine {
	t.Helper()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	e := &engine{dir: dir, ports: ports{4010, 4011, 9010, 9011}, proc: f, observer: f, now: func() time.Time { return f.clock }}
	if err := e.open(); err != nil {
		t.Fatal(err)
	}
	return e
}
func setup(t *testing.T) (*engine, *stand, gw.Command) {
	t.Helper()
	f := &stand{clock: time.Date(2026, 1, 4, 2, 3, 4, 0, time.UTC)}
	e := boot(t, t.TempDir(), f)
	state := e.execute(gw.Command{Action: "status"}).State
	if !state.Verified || state.Mode != gw.Observe || f.observations != 0 {
		t.Fatal(state)
	}
	return e, f, gw.Command{Action: "apply", Request: gw.Request{OperationID: "review_11", ExpectedVersion: state.Version}}
}
func rollback(c gw.Command) gw.Command {
	return gw.Command{Action: "rollback", Request: gw.Request{OperationID: c.Request.OperationID}}
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestApplyRollbackRestartsAndRedelivery(t *testing.T) {
	e, f, c := setup(t)
	active := e.execute(c)
	if active.Error != "" || !active.State.Verified || active.State.Mode != gw.Active ||
		active.State.ExpiresAt.Sub(f.clock) != 10*time.Minute || f.reloads != 1 || f.observations != 1 {
		t.Fatal(active)
	}
	f.clock = f.clock.Add(time.Minute)
	e = boot(t, e.dir, f)
	replay := e.execute(c)
	if replay.Error != "" || replay.State.Version != active.State.Version ||
		!replay.State.ExpiresAt.Equal(active.State.ExpiresAt) || f.reloads != 1 {
		t.Fatal(replay)
	}
	changed := c
	changed.Request.DurationSeconds = 30
	if r := e.execute(changed); r.Error != "conflict" {
		t.Fatal("duration changed", r)
	}
	other := c
	other.Request.OperationID = "review_12"
	if r := e.execute(rollback(other)); r.Error != "conflict" {
		t.Fatal("wrong owner", r)
	}
	closed := e.execute(rollback(c))
	if closed.Error != "" || closed.State.EndReason != "manual" || closed.State.EndedAt != f.clock ||
		closed.State.Mode != gw.Observe || closed.State.Version == c.Request.ExpectedVersion ||
		!closed.State.Verified || f.reloads != 2 {
		t.Fatal(closed)
	}
	for _, repeat := range []gw.Command{c, rollback(c)} {
		if r := e.execute(repeat); r != closed || f.reloads != 2 {
			t.Fatal("closed delivery repeated", r)
		}
	}
	if r := e.execute(other); r.Error != "conflict" {
		t.Fatal("stale version", r)
	}
	other.Request.ExpectedVersion = closed.State.Version
	if r := e.execute(other); r.State.Mode != gw.Active || r.Error != "" {
		t.Fatal(r)
	}
	if r := e.execute(rollback(c)); r.Error != "conflict" {
		t.Fatal("late rollback", r)
	}
	next := e.execute(rollback(other))
	c.Request.ExpectedVersion = next.State.Version
	if r := e.execute(c); r.Error != "conflict" || f.reloads != 4 {
		t.Fatal("reused ID", r)
	}
}

func TestDeadlineWithAndWithoutRestart(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e, f, c := setup(t)
		c.Request.DurationSeconds = 15
		expiry := e.execute(c).State.ExpiresAt
		f.clock = expiry.Add(-time.Nanosecond)
		e.expire()
		if f.reloads != 1 {
			t.Fatal("expired early")
		}
		f.clock = expiry
		if restart {
			e = boot(t, e.dir, f)
		} else {
			e.expire()
		}
		if e.j.State.Mode != gw.Observe || e.j.State.EndReason != "expired" {
			t.Fatal("timer required the console")
		}
		state := e.execute(gw.Command{Action: "status"}).State
		if !state.Verified || state.EndReason != "expired" || !state.EndedAt.Equal(expiry) {
			t.Fatal(state)
		}
		before := f.reloads
		if r := e.execute(c); r.State != state || r.Error != "" || f.reloads != before {
			t.Fatal(r)
		}
	}
}

func TestUnknownResultUsesObservationsAndNeverReplaysReload(t *testing.T) {
	e, f, c := setup(t)
	f.lost = true
	r := e.execute(c)
	if r.State.Mode != gw.Unconfirmed || r.Error != "unconfirmed" || r.State.Verified {
		t.Fatal(r)
	}
	f.lost = false
	f.offline = true
	if r = e.execute(c); r.State.Mode != gw.Unconfirmed || r.State.Verified {
		t.Fatal(r)
	}
	f.offline = false
	f.controlsDown = true
	if r = e.execute(c); r.State.Verified || r.State.Reason != "controls_unobserved" {
		t.Fatal(r)
	}
	f.controlsDown = false
	f.clock = f.clock.Add(2 * time.Second)
	r = e.execute(c)
	if !r.State.Verified || r.State.Mode != gw.Active || f.reloads != 1 || f.observations != 2 {
		t.Fatal(r)
	}
	f.offline = true
	r = e.execute(gw.Command{Action: "status"})
	if r.State.Mode != gw.Unconfirmed || r.State.Verified || r.State.LastVerifiedAt.IsZero() {
		t.Fatal(r)
	}
	f.offline = false
	f.clock = r.State.ExpiresAt
	e.expire()
	if e.j.State.EndReason != "expired" || !e.j.State.Verified {
		t.Fatal(e.j.State)
	}
}

func TestExternalEditBlocksManualAndAutomaticReplacement(t *testing.T) {
	for _, editDuringCheck := range []bool{true, false} {
		e, f, c := setup(t)
		active := e.execute(c)
		name := filepath.Join(e.dir, configName)
		changed := append(read(t, name), []byte("# local operator revision\n")...)
		edit := func() {
			if err := os.WriteFile(name, changed, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if editDuringCheck {
			f.onCheck = edit
		} else {
			edit()
		}
		r := e.execute(rollback(c))
		f.onCheck = nil
		if r.State.Mode != gw.Conflict || r.State.Verified || r.Error != "conflict" {
			t.Fatal(r)
		}
		f.clock = active.State.ExpiresAt
		e.expire()
		if r = e.execute(gw.Command{Action: "status"}); r.State.Mode != gw.Conflict {
			t.Fatal(r)
		}
		if !bytes.Equal(read(t, name), changed) || f.reloads != 1 {
			t.Fatal("later edit overwritten")
		}
		if err := e.open(); !errors.Is(err, gw.ErrConflict) {
			t.Fatal("restart must preserve file", err)
		}
	}
}

func TestRejectedInputAndValidationLeaveConfigurationIntact(t *testing.T) {
	e, f, c := setup(t)
	prior := read(t, filepath.Join(e.dir, configName))
	for _, q := range []gw.Command{
		{Action: "unknown"},
		{Action: "status", Request: c.Request},
		{Action: "rollback", Request: c.Request},
		{Action: "apply", Request: gw.Request{OperationID: "x", ExpectedVersion: "bad"}},
		{Action: "apply", Request: gw.Request{OperationID: "", ExpectedVersion: c.Request.ExpectedVersion}},
		{Action: "apply", Request: gw.Request{OperationID: "x", ExpectedVersion: c.Request.ExpectedVersion, DurationSeconds: -1}},
		{Action: "apply", Request: gw.Request{OperationID: "x", ExpectedVersion: c.Request.ExpectedVersion, DurationSeconds: 601}},
	} {
		if r := e.execute(q); r.Error != "invalid" {
			t.Fatal(r)
		}
	}
	f.invalid = true
	if r := e.execute(c); r.Error != "unconfirmed" || r.State.Reason != "configuration_rejected" {
		t.Fatal(r)
	}
	if !bytes.Equal(prior, read(t, filepath.Join(e.dir, configName))) || f.reloads != 0 || len(e.j.Used) != 0 {
		t.Fatal("failed check modified policy")
	}
}

func TestInterruptedTransitionConvergesOnlyFromKnownBytes(t *testing.T) {
	for _, disk := range []string{"prior", "next", "other"} {
		e, f, c := setup(t)
		name := filepath.Join(e.dir, configName)
		prior := read(t, name)
		after := e.execute(c).State
		pending := e.j
		pending.PendingFrom = digest(prior)
		if err := e.save(pending); err != nil {
			t.Fatal(err)
		}
		if disk == "other" {
			prior = []byte("local operator revision")
		}
		if disk != "next" {
			if err := privatefs.WriteFile(name, prior); err != nil {
				t.Fatal(err)
			}
		}
		if disk == "other" {
			if err := e.open(); !errors.Is(err, gw.ErrConflict) || !bytes.Equal(read(t, name), prior) {
				t.Fatal(err)
			}
			continue
		}
		e = boot(t, e.dir, f)
		if e.j.PendingFrom != "" || e.j.State.Version != after.Version || !bytes.Equal(read(t, name), e.ports.config(after)) {
			t.Fatal(e.j.State)
		}
	}
}

func TestSimultaneousApprovalsAllowOnlyOneRevision(t *testing.T) {
	e, f, c := setup(t)
	var wg sync.WaitGroup
	replies := make(chan gw.Reply, 2)
	for _, id := range []string{"one", "two"} {
		op := c
		op.Request.OperationID = id
		wg.Add(1)
		go func() { defer wg.Done(); replies <- e.execute(op) }()
	}
	wg.Wait()
	close(replies)
	counts := map[string]int{}
	for r := range replies {
		counts[r.Error]++
	}
	if f.reloads != 1 || counts[""] != 1 || counts["conflict"] != 1 {
		t.Fatal(counts)
	}
}

func TestFixedScopeAndMinimizedLogs(t *testing.T) {
	e, _, c := setup(t)
	active := e.execute(c)
	data := string(e.ports.config(active.State))
	pieces := strings.Split(data, "    server {")
	if len(pieces) != 3 || strings.Count(data, "limit_req zone=") != 1 ||
		!strings.Contains(pieces[1], "location = /api/login {\n            limit_req zone=shop_login;") ||
		!strings.Contains(pieces[1], "limit_req_dry_run off;") || strings.Contains(pieces[2], "limit_req ") {
		t.Fatal("unexpected scope")
	}
	for _, key := range []string{"$request_uri", "$args", "$http_", "$request_body", "$remote_addr", "$cookie_", "$upstream_http_"} {
		if strings.Contains(data, key) {
			t.Fatalf("unexpected log or forwarding field %s", key)
		}
	}
	if !strings.Contains(data, "proxy_set_header X-Request-ID $request_id;") ||
		strings.Count(data, "listen 127.0.0.1:") != 2 {
		t.Fatal("missing source or binding")
	}
}

func TestWallTimeAndElapsedTimeEachBoundTheLease(t *testing.T) {
	for _, mode := range []string{"wall", "elapsed", "future_start"} {
		t.Run(mode, func(t *testing.T) {
			e, f, c := setup(t)
			active := e.execute(c).State
			if e.deadline.IsZero() || !e.deadline.Equal(active.ExpiresAt) {
				t.Fatal("no running deadline")
			}
			switch mode {
			case "wall":
				// A suspended monotonic clock can lag the stored UTC expiry.
				e.deadline = e.deadline.Add(time.Minute)
				f.clock = active.ExpiresAt
			case "elapsed":
				// The clock moved back within the lease. The independent
				// running deadline still fires before the stored UTC end.
				f.clock = f.clock.Add(8 * time.Minute)
				e.deadline = f.clock
			case "future_start":
				f.clock = f.clock.Add(-time.Minute)
				e = boot(t, e.dir, f)
			}
			e.expire()
			state := e.execute(gw.Command{Action: "status"}).State
			if !state.Verified || state.Mode != gw.Observe || state.EndReason != "expired" {
				t.Fatal(state)
			}
		})
	}
}

func TestSlowValidationDoesNotEnableAnExpiredLease(t *testing.T) {
	e, f, c := setup(t)
	c.Request.DurationSeconds = 1
	f.onCheck = func() { f.clock = f.clock.Add(2 * time.Second) }
	r := e.execute(c)
	if r.Error != "unconfirmed" || r.State.Reason != "expired_before_reload" || f.reloads != 0 || e.j.State.Mode != gw.Observe {
		t.Fatal(r)
	}
}

func TestRestartUsesRemainingTimeAndChecksAgainAfterValidation(t *testing.T) {
	e, f, c := setup(t)
	active := e.execute(c).State
	f.clock = active.ExpiresAt.Add(-2 * time.Second)
	e = boot(t, e.dir, f)
	if e.deadline.Sub(f.clock) != 2*time.Second {
		t.Fatal("restart extended a lease")
	}
	f.onCheck = func() { f.clock = f.clock.Add(3 * time.Second) }
	e = boot(t, e.dir, f)
	if e.j.State.Mode != gw.Observe || e.j.State.EndReason != "expired" {
		t.Fatal("startup promoted an expired action")
	}
}

func TestLeaseThatEndsDuringJournalSyncIsNeverLoaded(t *testing.T) {
	e, f, c := setup(t)
	c.Request.DurationSeconds = 1
	start := f.clock
	// Advance the injected wall clock only when the write-ahead intent has
	// been installed. The single reload must be of the restored dry run.
	e.now = func() time.Time {
		if e.j.State.Mode == gw.Active {
			f.clock = start.Add(2 * time.Second)
		}
		return f.clock
	}
	reply := e.execute(c)
	if f.reloads != 1 || reply.Error != "unconfirmed" || reply.State.Reason != "expired_before_reload" ||
		e.j.State.EndReason != "expired" || e.j.State.Mode != gw.Observe {
		t.Fatal(f.reloads, reply)
	}
}
