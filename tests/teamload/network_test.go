package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

func TestNetworkCaseEditRefreshesAndRetriesOneConflict(t *testing.T) {
	const workspace = "fleet-load-00"
	const device = "synthetic-device"
	stateReads, patches := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace") != workspace || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			http.Error(w, "unexpected synthetic request scope", http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/state":
			stateReads++
			version := 1
			if stateReads == 2 {
				version = 2
			}
			_ = json.NewEncoder(w).Encode(struct {
				Workspace string       `json:"workspace"`
				Cases     []model.Case `json:"cases"`
			}{workspace, []model.Case{{ID: "synthetic-case", Version: version, Notes: []string{"earlier"}, Alerts: []model.Alert{{EventID: device + ":1"}}}}})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/cases/synthetic-case":
			patches++
			var body struct {
				Version int    `json:"version"`
				Note    string `json:"note"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid synthetic case patch")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if patches == 1 {
				if body.Version != 1 || body.Note != "Synthetic team review" {
					t.Errorf("first patch = %+v", body)
				}
				w.WriteHeader(http.StatusConflict)
				return
			}
			if patches != 2 || body.Version != 2 || body.Note != "Synthetic team review" {
				t.Errorf("retry patch = %+v", body)
			}
			_ = json.NewEncoder(w).Encode(model.Case{ID: "synthetic-case", Version: 3, Notes: []string{"earlier", body.Note}, Alerts: []model.Alert{{EventID: device + ":1"}}})
		default:
			t.Errorf("unexpected synthetic route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := server.Client()
	node := &partition{lab: lab{
		scope: workspace, accounts: usersPerSpace, ui: server, client: client,
		tokens: map[string]string{"one": "synthetic-token"},
	}}
	node.devices[0] = fleet.Identity{Device: fleet.Device{ID: device, Spec: fleet.Spec{Alias: "synthetic-host"}}}
	if err := node.interact(t.Context(), "one", "edit_case", true); err != nil {
		t.Fatal(err)
	}
	if stateReads != 2 || patches != 2 || node.editConflicts.Load() != 1 {
		t.Fatalf("unexpected bounded retry: state reads=%d patches=%d conflicts=%d", stateReads, patches, node.editConflicts.Load())
	}
}

func TestNetworkCaseEditRefusesConflictWithoutNewerScopedVersion(t *testing.T) {
	const workspace = "fleet-load-00"
	stateReads, patches := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Workspace") != workspace || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			http.Error(w, "unexpected synthetic request scope", http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/state":
			stateReads++
			_ = json.NewEncoder(w).Encode(struct {
				Workspace string       `json:"workspace"`
				Cases     []model.Case `json:"cases"`
			}{workspace, []model.Case{{ID: "synthetic-case", Version: 1, Alerts: []model.Alert{{EventID: "synthetic-device:1"}}}}})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/cases/synthetic-case":
			patches++
			w.WriteHeader(http.StatusConflict)
		default:
			t.Errorf("unexpected synthetic route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	node := &partition{lab: lab{
		scope: workspace, accounts: usersPerSpace, ui: server, client: server.Client(),
		tokens: map[string]string{"one": "synthetic-token"},
	}}
	node.devices[0] = fleet.Identity{Device: fleet.Device{ID: "synthetic-device", Spec: fleet.Spec{Alias: "synthetic-host"}}}
	if err := node.interact(t.Context(), "one", "edit_case", true); err == nil {
		t.Fatal("unchanged conflicting case version was retried as success")
	}
	if stateReads != 2 || patches != 1 || node.editConflicts.Load() != 1 {
		t.Fatalf("unexpected stale conflict handling: state reads=%d patches=%d conflicts=%d", stateReads, patches, node.editConflicts.Load())
	}
}

func TestDispatchIsolatesSlowWorkspaceAndBoundsInflight(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	// All three of these workspaces used to share a single unbuffered lane.
	batches := []batch{{space: 0}, {space: 0}, {space: 3}, {space: 6}, {space: 3}, {space: 6}, {space: 0}}
	var lock sync.Mutex
	var running [spaces]bool
	var order [spaces][]int
	var active, peak int
	release := make(chan struct{})
	var once sync.Once
	start := time.Now()
	err := dispatch(ctx, start, batches, func(ctx context.Context, i int) error {
		w := batches[i].space
		lock.Lock()
		if running[w] {
			lock.Unlock()
			return errors.New("out of order request")
		}
		running[w] = true
		active++
		peak = max(peak, active)
		order[w] = append(order[w], i)
		if active == workers {
			once.Do(func() { close(release) })
		}
		lock.Unlock()
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		lock.Lock()
		active--
		running[w] = false
		lock.Unlock()
		return nil
	})
	if err != nil || active != 0 || peak != 3 || !reflect.DeepEqual(order[0], []int{0, 1, 6}) ||
		!reflect.DeepEqual(order[3], []int{2, 4}) || !reflect.DeepEqual(order[6], []int{3, 5}) ||
		time.Since(start) < time.Duration(len(batches)-1)*time.Second/rate {
		t.Fatal("incorrect dispatch pacing, concurrency or sequencing", peak, err, order)
	}
}

func TestDispatchStopsAtDeadlineAndCancelsOutstanding(t *testing.T) {
	batches := []batch{{space: 0}, {space: 1}, {space: 0}}
	err := dispatch(t.Context(), time.Now().Add(-dispatchLimit-time.Second), batches, func(context.Context, int) error {
		t.Error("late batch started")
		return nil
	})
	if err == nil {
		t.Fatal("missed schedule cap")
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	sentinel := errors.New("receiver failed")
	started := make(chan struct{})
	done := make(chan struct{})
	err = dispatch(ctx, time.Now(), batches, func(ctx context.Context, i int) error {
		switch i {
		case 0:
			close(started)
			defer close(done)
			<-ctx.Done()
			return ctx.Err()
		case 1:
			select {
			case <-started:
				return sentinel
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			t.Error("started a batch after cancellation")
			return nil
		}
	})
	if !errors.Is(err, sentinel) {
		t.Fatal("lost first failure", err)
	}
	select {
	case <-done:
	default:
		t.Fatal("dispatch returned before stopping remaining worker")
	}
}

func TestInterruptedNetworkReport(t *testing.T) {
	out := object{}
	batches := []batch{{rows: 5}, {health: true, rows: 1}, {rows: 5}}
	lags := []time.Duration{time.Millisecond, 2 * time.Millisecond, 0}
	latencies := []time.Duration{2 * time.Millisecond, 4 * time.Millisecond, 0}
	actions := []time.Duration{time.Millisecond, 0}
	err := networkResult(out, 60, batches, lags, latencies, actions, 2*time.Second, context.Canceled)
	if !errors.Is(err, context.Canceled) || out["accepted_events"] != 5 || out["accepted_health_records"] != 1 ||
		out["expected_frames_from_receipts"] != 18 || out["throughput_window_ms"] != float64(2000) ||
		out["delivery_target_met"] != false || out["completed_interactions"] != 1 || out["accepted_events_per_delivery_second"] != 2.5 ||
		out["max_completed_batch_dispatch_lag_ms"] != float64(2) || out["max_batch_receipt_ms"] != float64(4) {
		t.Fatal("incomplete or misleading interruption report", err, out)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	err = networkPass(ctx, 60, make([]*partition, spaces), batches, out)
	if !errors.Is(err, context.Canceled) || out["accepted_events"] != 0 || out["delivery_target_met"] != false ||
		out["max_batch_receipt_ms"] != nil || out["max_completed_batch_dispatch_lag_ms"] != nil ||
		out["completed_interactions"] != 0 || out["mtls_batch_receipt"].(object)["samples"] != 0 {
		t.Fatal("previous report leaked into cancelled run", err, out)
	}
	if _, err := json.Marshal(out); err != nil {
		t.Fatal("cancelled report must be serializable", err)
	}
}

func TestNetworkExecutionRequiresIndependentOptIn(t *testing.T) {
	for _, plan := range []struct {
		name    string
		p       stage
		seconds int
	}{{probeName, probeTeam(), 60}, {networkName, networkTeam(), 600}, {soakName, soakTeam(), 3600}} {
		args := []string{"-profile=" + plan.name}
		dry, code := command(t.Context(), args)
		if code != 0 || dry["status"] != "DRY_RUN" || dry["official_team_profile"] != "NOT_RUN" ||
			dry["stage"] != plan.p || !reflect.DeepEqual(dry["workload"], deployment(plan.seconds)) {
			t.Fatal("profile changed")
		}
		args = append(args, "-execute")
		t.Setenv("BLUE_SOC_TEAMLOAD_ALLOW", plan.name)
		for _, invalid := range []string{"", "0", "*", "0600", "30", "1800", strconv.Itoa(660 - plan.seconds)} {
			t.Setenv("BLUE_SOC_TEAMLOAD_SECONDS", invalid)
			if state, code := command(t.Context(), args); code != 2 || state["status"] != "BLOCKED" || state["start_utc"] != nil {
				t.Fatal("unexpected network execution", invalid)
			}
		}
		t.Setenv("BLUE_SOC_TEAMLOAD_SECONDS", strconv.Itoa(plan.seconds))
		free := plan.p.Disk + diskReserve
		if plan.p.permit(true, plan.name, free) != nil || plan.p.permit(false, plan.name, free) == nil ||
			plan.p.permit(true, plan.name, free-1) == nil || plan.p.permit(true, "team", free) == nil ||
			plan.p.permit(true, shortName, free) == nil || plan.p.permit(true, "500", free) == nil {
			t.Fatal("invalid independent network gate")
		}
		mutated := plan.p
		mutated.Seconds++
		if mutated.permit(true, plan.name, free) == nil {
			t.Fatal("accepted changed cap")
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if until(ctx, time.Now().Add(time.Minute)) || until(ctx, time.Now().Add(-time.Minute)) {
		t.Fatal("accepted cancelled dispatch")
	}
}

func TestNetworkSequenceAndAllocation(t *testing.T) {
	for _, seconds := range []int{60, 600, 3600} {
		batches := networkSchedule(seconds)
		var counts [spaces]int
		var prior time.Duration
		var seq, status [spaces][devicesPerSpace]int
		var last [spaces][devicesPerSpace]time.Duration
		events := make([]int, seconds)
		for _, b := range batches {
			if b.at < prior || b.at >= time.Duration(seconds)*time.Second || b.rows < 1 || b.rows > hotBatch ||
				b.first != seq[b.space][b.device]+1 {
				t.Fatal("incorrect schedule", b)
			}
			prior = b.at
			seq[b.space][b.device] += b.rows
			if b.health {
				if b.rows != 1 || b.device == 0 && b.first == 1 ||
					status[b.space][b.device] != 0 && b.at-last[b.space][b.device] != time.Minute {
					t.Fatal("invalid heartbeat spacing", b)
				}
				status[b.space][b.device]++
				last[b.space][b.device] = b.at
			} else {
				events[b.at/time.Second] += b.rows
				counts[b.space] += b.rows
			}
		}
		for _, n := range events {
			if n != rate {
				t.Fatal("incorrect per-second count", n)
			}
		}
		for i, plan := range deployment(seconds)["assignment"].([]object) {
			if plan["events"] != counts[i] {
				t.Fatal("workspace share mismatch")
			}
			for j := range devicesPerSpace {
				if status[i][j] != seconds/60 || seq[i][j] <= seconds/60 {
					t.Fatal("missing active sender", i, j)
				}
			}
		}
		var edits [spaces]int
		mix := map[string]int{}
		for cycle := range seconds / 30 {
			for i := range spaces * sessionsPerSpace {
				name := assignment(i, cycle)
				mix[name]++
				if name == "edit_case" {
					edits[i%spaces]++
				}
			}
		}
		if !reflect.DeepEqual(mix, deployment(seconds)["interaction_mix_counts"]) {
			t.Fatal("action mix mismatch")
		}
		if seconds%600 == 0 {
			for _, n := range edits {
				if n != seconds/120 {
					t.Fatal("case edits not rotated evenly")
				}
			}
		}
	}
}

func TestNetworkDeterministicEvidence(t *testing.T) {
	nodes := make([]*partition, spaces)
	for i := range nodes {
		n := &partition{expected: map[string]string{}}
		nodes[i] = n
		for j := range n.devices {
			n.devices[j].Device = fleet.Device{
				ID:   fmt.Sprintf("%032x", i*devicesPerSpace+j),
				Spec: fleet.Spec{Alias: fmt.Sprintf("load-%05d", j)},
			}
		}
	}
	batches := networkSchedule(60)
	if err := prepareRows(nodes, batches, 6500); err != nil {
		t.Fatal(err)
	}
	matches := 0
	for _, b := range batches {
		n := nodes[b.space]
		d := n.devices[b.device].Device
		for j, row := range b.payload(d) {
			var event struct {
				ID         string `json:"device_id"`
				Sequence   int
				Kind, Name string
			}
			if err := json.Unmarshal(row, &event); err != nil || event.ID != d.ID || event.Sequence != b.first+j ||
				n.expected[d.ID+":"+strconv.Itoa(event.Sequence)] != hash(row) || !b.health && len(row) != 1024 ||
				b.health != (event.Kind == "endpoint_health") {
				t.Fatal("changed fixture", b)
			}
			if event.Kind == "process_start" {
				if b.device != 0 || event.Sequence != 1 || event.Name != "sleep" {
					t.Fatal("unexpected process", b)
				}
				matches++
			}
		}
	}
	if matches != spaces || prepareRows(nodes, batches, 6500) == nil {
		t.Fatal("unexpected rule count or duplicate accepted")
	}
}
