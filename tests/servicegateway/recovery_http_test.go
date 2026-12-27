//go:build unix

package servicegateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// Reading the executor's atomically replaced journal never enters the
// command handler. A status request here could perform the reconciliation
// being tested and give a false impression of autonomous recovery.
func recordedState(t *testing.T, l *lab) gw.State {
	t.Helper()
	var j struct {
		State gw.State `json:"state"`
	}
	b, err := os.ReadFile(filepath.Join(l.dir, "policy.json"))
	if err != nil || json.Unmarshal(b, &j) != nil || j.State.Version == "" {
		t.Fatal("could not inspect private journal", err)
	}
	return j.State
}

func readiness(t *testing.T, port string) probe {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://127.0.0.1:"+port+"/_blue_gateway_ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{DisableKeepAlives: true}
	r, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 || r.Header.Get("X-Blue-Version") == "" || r.Header.Get("X-Blue-Decision") != "" {
		t.Fatal("unexpected readiness result", r.StatusCode)
	}
	return probe{code: r.StatusCode, mode: r.Header.Get("X-Blue-Mode"), version: r.Header.Get("X-Blue-Version")}
}

func TestNginxAutonomousOrderRecovery(t *testing.T) {
	for _, cause := range []string{"manual", "expired"} {
		t.Run(cause, func(t *testing.T) {
			l := setup(t)
			var unavailable atomic.Bool
			var orders atomic.Int32
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/orders" {
					orders.Add(1)
					if unavailable.Load() {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
				}
				l.app.ServeHTTP(w, r)
			}))
			t.Cleanup(app.Close)
			l.shopUp = strconv.Itoa(app.Listener.Addr().(*net.TCPAddr).Port)
			initial := l.start(t)
			request := gw.Request{OperationID: "order_recovery_" + cause, ExpectedVersion: initial.Version}
			if cause == "expired" {
				request.DurationSeconds = 2
			}
			active, err := l.client.Apply(t.Context(), request)
			if err != nil || !active.Verified || active.Mode != gw.Active || orders.Load() != 1 {
				t.Fatal(active, err)
			}
			unavailable.Store(true)
			if cause == "manual" {
				missing, err := l.client.Rollback(t.Context(), active.OperationID)
				if !errors.Is(err, gw.ErrUnconfirmed) || missing.Verified || missing.Mode != gw.Unconfirmed ||
					missing.Controls.Orders != 503 || missing.Controls.Second != 200 || missing.Reason != "controls_unobserved" {
					t.Fatal(missing, err)
				}
			} else {
				time.Sleep(time.Until(active.ExpiresAt))
				end := time.Now().Add(4 * time.Second)
				for orders.Load() < 2 && time.Now().Before(end) {
					time.Sleep(25 * time.Millisecond)
				}
			}
			pending := recordedState(t, l)
			if pending.Mode != gw.Observe || pending.Verified || !pending.EndedAt.IsZero() || pending.EndReason != cause ||
				pending.OperationID != active.OperationID || !pending.ExpiresAt.Equal(active.ExpiresAt) || orders.Load() != 2 {
				t.Fatal("lost order check must leave an unconfirmed observation revision", pending, orders.Load())
			}
			shop, second := readiness(t, l.shop), readiness(t, l.second)
			if shop.mode != gw.Observe || shop.version != pending.Version ||
				second.mode != gw.Observe || second.version != active.Controls.SecondVersion {
				t.Fatal("readiness disagrees with pending restoration", shop, second)
			}
			name := filepath.Join(l.dir, "nginx.conf")
			before, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			unavailable.Store(false)
			confirmed := pending
			for !confirmed.Verified && time.Since(start) < 5*time.Second {
				time.Sleep(25 * time.Millisecond)
				confirmed = recordedState(t, l)
			}
			elapsed := time.Since(start)
			after, err := os.Stat(name)
			if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) ||
				!confirmed.Verified || confirmed.Version != pending.Version || confirmed.OperationID != active.OperationID ||
				confirmed.Mode != gw.Observe || confirmed.EndReason != cause || confirmed.EndedAt.Before(start.UTC()) ||
				!confirmed.EndedAt.Equal(confirmed.LastVerifiedAt) || !confirmed.ExpiresAt.Equal(active.ExpiresAt) ||
				confirmed.Controls.Orders != 200 || confirmed.Controls.Second != 200 ||
				confirmed.Controls.SecondVersion != active.Controls.SecondVersion || orders.Load() != 3 {
				t.Fatal("autonomous control recovery changed policy or did not finish", confirmed, orders.Load(), err)
			}
			if probe := read(t, l.shop, "/api/orders"); probe.code != 200 || probe.version != confirmed.Version {
				t.Fatal("application did not recover", probe)
			}
			replay, err := l.client.Rollback(t.Context(), active.OperationID)
			if err != nil || replay != confirmed || orders.Load() != 4 {
				t.Fatal("late rollback replay altered the result", replay, err)
			}
			t.Logf("%s return, HTTP 503 then HTTP 200, recovery to durable confirmation %v, unchanged version and file", cause, elapsed)
		})
	}
}

type expiryObservation struct {
	due, lastActive, first, settled time.Time
	version                         string
	samples, overlap                int
}

// Sample actual fresh connections across the deadline without asking the
// executor to check or change its policy. A brief worker overlap can expose
// either revision. Report the first and the settled return independently.
func sampleExpiry(t *testing.T, l *lab, active gw.State, initialVersion string, budget time.Duration) expiryObservation {
	t.Helper()
	// Anchor the stored UTC deadline once to the driver's monotonic clock.
	// Executor-side confirmation uses two timestamps from its own journal.
	now := time.Now()
	due := now.Add(active.ExpiresAt.Sub(now.UTC()))
	time.Sleep(time.Until(due.Add(-250 * time.Millisecond)))
	var lastActive, first, stable, settled time.Time
	var version string
	var samples, overlap int
	for time.Now().Before(due.Add(budget)) {
		shop := readiness(t, l.shop)
		at := time.Now()
		other := readiness(t, l.second)
		samples++
		if other.mode != gw.Observe || other.version != active.Controls.SecondVersion {
			t.Fatal("second site changed", other)
		}
		switch shop.mode {
		case gw.Active:
			if shop.version != active.Version {
				t.Fatal("unexpected active revision", shop)
			}
			if !first.IsZero() {
				overlap++
			}
			lastActive, stable = at, time.Time{}
		case gw.Observe:
			if shop.version == active.Version || shop.version == initialVersion || (version != "" && version != shop.version) || at.Before(due) {
				t.Fatal("unexpected observation revision or early transition", shop)
			}
			version = shop.version
			if first.IsZero() {
				first = at
			}
			if stable.IsZero() {
				stable = at
			} else if at.Sub(stable) >= 150*time.Millisecond {
				settled = at
			}
		default:
			t.Fatal("unexpected worker mode", shop)
		}
		if !settled.IsZero() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lastActive.IsZero() || first.IsZero() || settled.IsZero() {
		t.Fatal("incomplete expiry transition samples", samples)
	}
	return expiryObservation{due, lastActive, first, settled, version, samples, overlap}
}

func TestNginxIndependentExpiryTimeline(t *testing.T) {
	l := setup(t)
	initial := l.start(t)
	active, err := l.client.Apply(t.Context(), gw.Request{OperationID: "expiry_timeline", ExpectedVersion: initial.Version, DurationSeconds: 2})
	if err != nil || !active.Verified || active.Mode != gw.Active || active.Controls.SecondVersion == "" {
		t.Fatal(active, err)
	}
	sampled := sampleExpiry(t, l, active, initial.Version, 4*time.Second)
	due, version := sampled.due, sampled.version
	snapshotRoutes(t, l, "independent expiry", gw.Observe, active.Controls.SecondVersion)
	controls := time.Now()
	state := recordedState(t, l)
	for !state.Verified && time.Now().Before(due.Add(5*time.Second)) {
		time.Sleep(25 * time.Millisecond)
		state = recordedState(t, l)
	}
	if !state.Verified || state.Mode != gw.Observe || state.Version != version || state.EndReason != "expired" ||
		state.OperationID != active.OperationID || state.EndedAt.Before(active.ExpiresAt) ||
		!state.EndedAt.Equal(state.LastVerifiedAt) || !state.ExpiresAt.Equal(active.ExpiresAt) ||
		state.Controls.Login != 200 || state.Controls.Decision != "REJECTED_DRY_RUN" ||
		state.Controls.SecondVersion != active.Controls.SecondVersion || state.Controls.Orders != 200 {
		t.Fatal("unconfirmed or changed autonomous expiry", state)
	}
	t.Logf("expiry last_active=%v first_observe=%v settled=%v controls=%v confirmed=%v samples=%d prior_after_first=%d",
		sampled.lastActive.Sub(due), sampled.first.Sub(due), sampled.settled.Sub(due), controls.Sub(due), state.EndedAt.Sub(state.ExpiresAt), sampled.samples, sampled.overlap)
}
