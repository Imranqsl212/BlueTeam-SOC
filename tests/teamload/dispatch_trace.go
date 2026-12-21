package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// The dispatcher issues at most rate starts per second. Room for all
// pending worker releases at the left edge keeps the last minute intact.
const (
	traceWindow = time.Minute
	traceSlots  = 60*rate + workers + 1
)

type batchStamp struct {
	Index     int    `json:"batch_index"`
	Workspace int    `json:"workspace_index"`
	Kind      string `json:"kind"`
	Rows      int    `json:"rows"`
	Phase     string `json:"phase"`
	Plan      int64  `json:"planned_us"`
	Issue     int64  `json:"issued_us,omitempty"`
	Prepare   int64  `json:"prepare_start_us,omitempty"`
	Prepared  int64  `json:"prepare_end_us,omitempty"`
	Send      int64  `json:"send_start_us,omitempty"`
	Response  int64  `json:"send_return_us,omitempty"`
	Release   int64  `json:"workspace_release_us,omitempty"`
}

type analystStamp struct {
	Workspace int    `json:"workspace_index"`
	Action    string `json:"action"`
	Plan      int64  `json:"planned_us"`
	Start     int64  `json:"start_us"`
	End       int64  `json:"end_us,omitempty"`
}

// Only the schedule, aggregate timing data and fixed labels can enter the
// report. In particular, do not serialize the errors or device identifiers.
type dispatchTrace struct {
	mu        sync.Mutex
	start     time.Time
	plan      []batch
	base      int
	offset    time.Duration
	onStop    func()
	active    [spaces]batchStamp
	last      [spaces]batchStamp
	completed []batchStamp
	releases  int
	actions   [4 * spaces * sessionsPerSpace]analystStamp
	first     error
	failure   object
	stopAt    time.Duration
}

func newDispatchTrace(start time.Time, batches []batch) *dispatchTrace {
	return &dispatchTrace{start: start, plan: batches, completed: make([]batchStamp, min(len(batches), traceSlots))}
}

func (t *dispatchTrace) planned(j int) batchStamp {
	b := t.plan[j]
	kind := "events"
	if b.health {
		kind = "heartbeat"
	}
	return batchStamp{Index: t.base + j, Workspace: b.space, Rows: b.rows, Kind: kind,
		Plan: b.at.Microseconds(), Phase: "queued"}
}

// Grant and mark the worker slot as one transition. Only the dispatcher
// sends, and only when at least one worker is free. A worker cannot begin
// preparing a newly issued batch before its handoff has been recorded.
func (t *dispatchTrace) issue(ctx context.Context, jobs chan<- int, j int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.first != nil {
		return t.first
	}
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case jobs <- j:
		b := t.planned(j)
		b.Issue, b.Phase = time.Since(t.start).Microseconds(), "issued"
		t.active[b.Workspace] = b
		return nil
	}
}

func (t *dispatchTrace) mark(j int, phase string, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.first != nil {
		return
	}
	b := &t.active[t.plan[j].space]
	us := at.Sub(t.start).Microseconds()
	b.Phase = phase
	switch phase {
	case "preparing":
		b.Prepare = max(us, b.Issue)
	case "prepared":
		b.Prepared = us
	case "sending":
		b.Send = us
	case "rejected":
		b.Response = us
	case "confirmed":
		b.Response = us
		t.last[b.Workspace] = *b
	case "released":
		b.Release = us
		t.last[b.Workspace] = *b
		t.completed[t.releases%len(t.completed)] = *b
		t.releases++
		*b = batchStamp{}
	}
}

func (t *dispatchTrace) analyst(slot, cycle int, planned, start time.Time, done bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.first != nil {
		return
	}
	i := (cycle*spaces*sessionsPerSpace + slot) % len(t.actions)
	if done {
		t.actions[i].End = time.Since(t.start).Microseconds()
		return
	}
	t.actions[i] = analystStamp{Workspace: slot % spaces, Action: assignment(slot, cycle),
		Plan: planned.Sub(t.start).Microseconds(), Start: start.Sub(t.start).Microseconds()}
}

// Freeze only cheap, fixed-size state before signaling the workers. Build
// the queue views and distributions after every worker has returned.
func (t *dispatchTrace) fail(ctx context.Context, site string, j, space int, cause error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.first != nil {
		return t.first
	}
	if prior := context.Cause(ctx); prior != nil {
		site, j, space, cause = "context_stop", -1, -1, prior
	}
	t.first, t.stopAt = cause, time.Since(t.start)
	t.failure = object{"site": site, "at_us": t.stopAt.Microseconds()}
	if j >= 0 {
		t.failure["batch_index"] = t.base + j
		t.failure["lag_us"] = (t.stopAt - t.plan[j].at).Microseconds()
		space = t.plan[j].space
	}
	if space >= 0 {
		t.failure["workspace_index"] = space
	}
	if t.onStop != nil {
		t.onStop()
	}
	return cause
}

func (t *dispatchTrace) prepared(ctx context.Context, j int, at time.Time, lag time.Duration) error {
	t.mark(j, "prepared", at)
	if lag > dispatchLimit {
		return t.deadline(ctx, "worker_deadline", j)
	}
	return nil
}

func (t *dispatchTrace) deadline(ctx context.Context, site string, j int) error {
	return t.fail(ctx, site, j, -1, fmt.Errorf("mTLS schedule delay exceeded limit at batch %d in workspace %d (%s)", t.base+j, t.plan[j].space, site))
}

func (t *dispatchTrace) report() object {
	end := time.Since(t.start)
	if t.first != nil {
		end = t.stopAt
	}
	from := max(0, end-traceWindow).Microseconds()
	var busy, reserved int
	var records []batchStamp
	for _, b := range t.completed {
		if b.Phase != "" && b.Release >= from {
			records = append(records, b)
		}
	}
	for _, b := range t.active {
		if b.Phase != "" {
			reserved++
			if b.Phase != "confirmed" && b.Phase != "rejected" {
				busy++
			}
			records = append(records, b)
		}
	}
	slices.SortFunc(records, func(a, b batchStamp) int { return a.Index - b.Index })
	var actions []analystStamp
	for _, a := range t.actions {
		if a.Action != "" && (a.End == 0 || a.End >= from) {
			actions = append(actions, a)
		}
	}
	slices.SortFunc(actions, func(a, b analystStamp) int { return int(a.Start - b.Start) })

	// Reconstruct untouched queue tails from the immutable schedule and
	// the contiguous issued prefix of each independent FIFO.
	var waiting [spaces]batchStamp
	var due, expired [spaces]int
	var totalDue, totalExpired int
	if t.first != nil {
		for i, b := range t.plan {
			w := b.space
			if (t.active[w].Phase != "" && t.base+i <= t.active[w].Index) ||
				(t.last[w].Phase != "" && t.base+i <= t.last[w].Index) {
				continue
			}
			if waiting[w].Phase == "" {
				waiting[w] = t.planned(i)
			}
			if b.at <= end {
				due[w]++
				totalDue++
			}
			if b.at+dispatchLimit <= end {
				expired[w]++
				totalExpired++
			}
		}
	}

	var scopes []object
	for i := range spaces {
		row := object{"workspace_index": i, "waiting_due": due[i], "waiting_past_limit": expired[i]}
		if t.last[i].Phase != "" {
			row["last_confirmed"] = t.last[i]
		}
		if t.active[i].Phase != "" {
			row["active"] = t.active[i]
		}
		if waiting[i].Phase != "" {
			row["first_waiting"] = waiting[i]
			switch {
			case due[i] == 0:
				row["waiting_on"] = "future_schedule"
			case t.active[i].Phase == "confirmed":
				row["waiting_on"] = "workspace_release"
			case t.active[i].Phase != "":
				row["waiting_on"] = "previous_batch"
			case reserved == workers:
				row["waiting_on"] = "worker_slots"
			default:
				row["waiting_on"] = "dispatcher"
			}
		}
		var gaps, delays []time.Duration
		var previous int64
		for _, b := range records {
			if b.Workspace != i || b.Response < from || b.Phase != "released" && b.Phase != "confirmed" {
				continue
			}
			if len(delays) > 0 {
				gaps = append(gaps, time.Duration(b.Response-previous)*time.Microsecond)
			}
			previous = b.Response
			delays = append(delays, time.Duration(b.Send-b.Plan)*time.Microsecond)
		}
		if len(delays) > 0 {
			row["first_start_lag_ms"] = milliseconds(delays[0])
			row["last_start_lag_ms"] = milliseconds(delays[len(delays)-1])
			row["max_start_lag_ms"] = milliseconds(slices.Max(delays))
		}
		if len(gaps) > 0 {
			var sum time.Duration
			for _, gap := range gaps {
				sum += gap
			}
			row["mean_receipt_gap_ms"] = milliseconds(sum / time.Duration(len(gaps)))
			row["max_receipt_gap_ms"] = milliseconds(slices.Max(gaps))
		}
		row["receipt_gaps_ms"] = distribution(gaps)
		scopes = append(scopes, row)
	}
	result := object{
		"clock":              "Monotonic microseconds since steady start. Batch indices refer to the original schedule. Send return includes response validation.",
		"schedule_offset_us": t.offset.Microseconds(), "from_us": from, "through_us": end.Microseconds(),
		"busy_workers": busy, "reserved_slots": reserved, "worker_limit": workers,
		"waiting_due": totalDue, "waiting_past_limit": totalExpired,
		"workspaces": scopes, "batches": records, "analyst_actions": actions,
	}
	if t.failure != nil {
		result["first_failure"] = t.failure
	}
	return result
}
