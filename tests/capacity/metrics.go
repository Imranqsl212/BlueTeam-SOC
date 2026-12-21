package main

import (
	"errors"
	"slices"
	"sync"
	"time"

	"bluesoc/internal/app"
)

type pending struct {
	row
	start time.Time
}

type metrics struct {
	subscribers int
	mu          sync.Mutex
	samples     map[string][]time.Duration
	byTenant    map[int][]time.Duration
	pending     map[string]pending
	searched    [4]bool

	active, peak, attempted              int
	failed, denied, rejected             int
	reconnects, peakPending              int
	inputBytes, outputBytes, streamBytes int
}

func newMetrics() *metrics {
	return &metrics{subscribers: 3, samples: map[string][]time.Duration{}, byTenant: map[int][]time.Duration{}, pending: map[string]pending{}}
}
func (m *metrics) start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active++
	m.attempted++
	m.peak = max(m.peak, m.active)
}
func (m *metrics) finish(op string, tenant int, elapsed time.Duration, err error, in, out int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active--
	m.inputBytes += in
	m.outputBytes += out
	if err != nil {
		m.failed++
		return
	}
	if op == "deny" {
		m.denied++
		return
	}
	switch op {
	case "search", "dashboard", "open_evidence", "list_cases", "edit_case":
		m.byTenant[tenant] = append(m.byTenant[tenant], elapsed)
	}
	if op == "search" {
		name := "first_search_per_workspace"
		if m.searched[tenant] {
			name = "repeat_search"
		}
		m.searched[tenant] = true
		m.samples[name] = append(m.samples[name], elapsed)
	}
	m.samples[op] = append(m.samples[op], elapsed)
}

func (m *metrics) submit(r row) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for i := r.Tenant; i < m.subscribers; i += 4 {
		m.pending[actor(i)+"/"+r.key()] = pending{r, now}
	}
	m.peakPending = max(m.peakPending, len(m.pending))
}

func (m *metrics) deliver(subscriber int, v app.LiveEvent) error {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	key := actor(subscriber) + "/" + workspace(subscriber%4) + "/" + v.Event.ID
	item, ok := m.pending[key]
	if !ok || !item.matches(v.Event) || v.Cursor == "" ||
		(item.Match && (len(v.Alerts) != 1 || v.Alerts[0].EventID != item.ID)) || (!item.Match && len(v.Alerts) != 0) {
		return errors.New("unexpected, duplicate or cross-workspace SSE frame")
	}
	delete(m.pending, key)
	m.samples["ingress_to_sse_flush"] = append(m.samples["ingress_to_sse_flush"], now.Sub(item.start))
	return nil
}
func (m *metrics) backlog() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

type latency struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
}

func percentiles(values []time.Duration) latency {
	if len(values) == 0 {
		return latency{}
	}
	v := slices.Clone(values)
	slices.Sort(v)
	q := func(p int) float64 { return ms(v[(len(v)*p-1)/100]) }
	return latency{len(v), q(50), q(95), q(99)}
}

// Called after all workload and stream goroutines have stopped.
func (m *metrics) report() object {
	operations := map[string]latency{}
	for op, v := range m.samples {
		operations[op] = percentiles(v)
	}
	tenants := map[string]latency{}
	var worst float64
	for t, v := range m.byTenant {
		stats := percentiles(v)
		tenants[workspace(t)] = stats
		worst = max(worst, stats.P95)
	}
	var failedFraction float64
	if m.attempted > m.denied {
		failedFraction = float64(m.failed) / float64(m.attempted-m.denied)
	}
	missed := []string{}
	for _, check := range []struct {
		op   string
		goal float64
	}{{"search", 1000}, {"list_cases", 500}} {
		if x := operations[check.op]; x.N > 0 && x.P95 >= check.goal {
			missed = append(missed, check.op)
		}
	}
	if failedFraction >= 0.001 {
		missed = append(missed, "request_failures")
	}
	return object{
		"latency_nearest_rank": operations, "interactive_by_workspace": tenants, "worst_workspace_interactive_p95_ms": worst,
		"http_excluding_sse": object{"attempted": m.attempted, "intentional_denials": m.denied, "unexpected_failures": m.failed,
			"failure_fraction_excluding_denials": failedFraction, "peak_concurrent": m.peak, "unfinished": m.active,
			"request_body_bytes": m.inputBytes, "response_body_bytes": m.outputBytes},
		"sse": object{"reconnects": m.reconnects, "frames": operations["ingress_to_sse_flush"].N,
			"peak_pending_including_inflight": m.peakPending, "pending": len(m.pending), "frame_bytes": m.streamBytes},
		"rejected": m.rejected, "quarantine": "unsupported by Lite import",
		"missed_measured_objectives": missed, "event_to_screen": "UNVERIFIED",
	}
}
