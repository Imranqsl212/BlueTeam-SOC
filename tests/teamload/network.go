package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"bluesoc/internal/fleet"
)

const (
	hotBatch      = 5
	dispatchLimit = 5 * time.Second
)

// Store only the recipe for each batch. The full run never retains 65,000
// bodies in memory. All rows sent in one request belong to one identity.
type batch struct {
	at                  time.Duration
	space, device, rows int
	first               int
	health              bool
}

func networkSchedule(seconds int) []batch {
	var batches []batch
	for second := range seconds {
		var counts [spaces]int
		for i := range rate {
			counts[target(second*rate+i)]++
		}
		base := time.Duration(second) * time.Second
		// Eight small, evenly spaced batches make up the hot 40 events.
		for i := range counts[0] / hotBatch {
			batches = append(batches, batch{at: base + time.Duration(i)*125*time.Millisecond,
				device: (8*second + i) % devicesPerSpace, rows: hotBatch})
		}
		for i := 1; i < spaces; i++ {
			batches = append(batches, batch{at: base + time.Duration(i)*time.Second/spaces,
				space: i, device: second % devicesPerSpace, rows: counts[i]})
		}
	}
	// Stagger exactly one health row per device per minute. Device zero
	// receives its first scheduled event before its first health row.
	for i := range seconds / 60 * spaces * devicesPerSpace {
		batches = append(batches, batch{at: time.Duration(i) * time.Minute / (spaces * devicesPerSpace),
			space: i % spaces, device: (i/spaces + 1) % devicesPerSpace, rows: 1, health: true})
	}
	slices.SortStableFunc(batches, func(a, b batch) int { return int((a.at - b.at) / time.Millisecond) })
	var high [spaces][devicesPerSpace]int
	for i := range batches {
		b := &batches[i]
		b.first = high[b.space][b.device] + 1
		high[b.space][b.device] += b.rows
	}
	return batches
}

func (b batch) payload(d fleet.Device) []json.RawMessage {
	rows := make([]json.RawMessage, b.rows)
	for i := range rows {
		seq := b.first + i
		fields := object{"kind": "connection_test", "schema": 1, "device_id": d.ID, "host_alias": d.Alias}
		if b.health || b.device == 0 && seq == 1 {
			which := 1
			if b.health {
				which = 0
			}
			if json.Unmarshal(packet(d, 0)[which], &fields) != nil {
				panic("invalid controlled fixture")
			}
		}
		fields["sequence"] = seq
		fields["observed_unix_ms"] = int64(1769947200000) + b.at.Milliseconds() + int64(i)
		raw, err := json.Marshal(fields)
		if err != nil || len(raw) > 1024 {
			panic("invalid timed fixture")
		}
		if !b.health {
			raw = append(raw[:len(raw)-1], bytes.Repeat([]byte(" "), 1024-len(raw))...)
			raw = append(raw, '}')
		}
		rows[i] = raw
	}
	return rows
}

func prepareRows(nodes []*partition, batches []batch, want int) error {
	count := 0
	for _, b := range batches {
		n := nodes[b.space]
		d := n.devices[b.device].Device
		for i, raw := range b.payload(d) {
			id := d.ID + ":" + strconv.Itoa(b.first+i)
			if n.expected[id] != "" {
				return errors.New("duplicate timed event identifier")
			}
			n.expected[id] = hash(raw)
			n.orderedIDs = append(n.orderedIDs, id)
			if b.health {
				if n.heartbeats == nil {
					n.heartbeats = make(map[string]bool)
				}
				n.heartbeats[id] = true
			}
			count++
		}
	}
	if count != want {
		return errors.New("timed fixture count mismatch")
	}
	return nil
}

func until(ctx context.Context, due time.Time) bool {
	if left := time.Until(due); left > 0 {
		timer := time.NewTimer(left)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	return ctx.Err() == nil
}

// Each analyst keeps its workspace and token. Rotating responsibilities
// distributes the five case edits per cycle across all twenty workspaces.
func assignment(slot, cycle int) string { return interaction(slot + cycle) }

// Each workspace owns a FIFO of precomputed indices. A busy receiver never
// prevents other ready workspaces from using the remaining workers. One
// dispatcher still enforces the global pacing, concurrency and lag limits.
func dispatch(parent context.Context, start time.Time, batches []batch, send func(context.Context, int) error) error {
	return dispatchTimed(parent, start, batches, newDispatchTrace(start, batches), send)
}

func dispatchTimed(parent context.Context, start time.Time, batches []batch, trace *dispatchTrace, send func(context.Context, int) error) (err error) {
	ctx, cancel := context.WithCancelCause(parent)
	var queues [spaces][]int
	var busy [spaces]bool
	for j, b := range batches {
		queues[b.space] = append(queues[b.space], j)
	}
	jobs := make(chan int)
	finished := make(chan int, workers)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}
				trace.mark(j, "preparing", time.Now())
				if err := send(ctx, j); err != nil {
					cancel(trace.fail(ctx, "send", j, -1, err))
					return
				}
				finished <- j
			}
		}()
	}
	defer func() {
		if err != nil {
			err = trace.fail(ctx, "dispatch", -1, -1, err)
		}
		cancel(nil)
		close(jobs)
		group.Wait()
	}()
	next := start
	active := 0
	for pending := len(batches); pending > 0; {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		oldest, ready := -1, -1
		for space, queue := range queues {
			if len(queue) == 0 {
				continue
			}
			j := queue[0]
			if oldest < 0 || j < oldest {
				oldest = j
			}
			if !busy[space] && active < workers && (ready < 0 || j < ready) {
				ready = j
			}
		}
		var timer *time.Timer
		var wake <-chan time.Time
		if oldest >= 0 {
			// Check the oldest outstanding start even when all workers are
			// blocked. Never silently skip a slow workspace's pending batch.
			head := batches[oldest]
			due := start.Add(head.at + dispatchLimit)
			if !time.Now().Before(due) {
				return trace.deadline(ctx, "queue_deadline", oldest)
			}
			if ready >= 0 {
				when := start.Add(batches[ready].at)
				if when.Before(next) {
					when = next
				}
				if !time.Now().Before(when) {
					if err := trace.issue(ctx, jobs, ready); err != nil {
						return err
					}
					space := batches[ready].space
					queues[space] = queues[space][1:]
					busy[space] = true
					active++
					next = time.Now().Add(time.Second / rate)
					continue
				}
				if when.Before(due) {
					due = when
				}
			}
			timer = time.NewTimer(time.Until(due))
			wake = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case j := <-finished:
			trace.mark(j, "released", time.Now())
			busy[batches[j].space] = false
			active--
			pending--
		}
		if timer != nil {
			timer.Stop()
		}
	}
	return context.Cause(ctx)
}

type deliveryQueue struct {
	Workspace     int `json:"workspace_index"`
	Planned       int `json:"planned_batches"`
	Started       int `json:"started_batches"`
	StartedRows   int `json:"started_rows"`
	Confirmed     int `json:"fresh_batch_receipts"`
	DuplicateRows int `json:"duplicate_rows"`
	ConfirmedRows int `json:"fresh_rows_confirmed"`
	Unsent        int `json:"not_started_batches"`
	Unconfirmed   int `json:"started_without_fresh_receipt"`
}

func networkPass(parent context.Context, seconds int, nodes []*partition, batches []batch, out object) error {
	return networkWindow(parent, seconds, nodes, batches, out, 0)
}

// A diagnostic suffix uses the exact original device sequences, event times,
// analyst assignments and spacing. All official trials start at offset zero.
func networkWindow(parent context.Context, seconds int, nodes []*partition, batches []batch, out object, offset time.Duration) error {
	duration := time.Duration(seconds) * time.Second
	base, firstCycle := 0, int(offset/(30*time.Second))
	if offset != 0 {
		if offset < 0 || offset%(30*time.Second) != 0 {
			return errors.New("diagnostic window must start on an analyst cycle")
		}
		for base < len(batches) && batches[base].at < offset {
			base++
		}
		end := base
		for end < len(batches) && batches[end].at < offset+duration {
			end++
		}
		batches = slices.Clone(batches[base:end])
		for j := range batches {
			batches[j].at -= offset
		}
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	const sessions = spaces * sessionsPerSpace
	interactions := make([]time.Duration, sessions*(seconds/30))
	latencies := make([]time.Duration, len(batches))
	lags := make([]time.Duration, len(batches))
	var queues [spaces]deliveryQueue
	for _, b := range batches {
		queues[b.space].Workspace = b.space
		queues[b.space].Planned++
	}
	start := time.Now()
	defer observeDelivery(start, nodes, out)()
	if offset > 0 && len(nodes) != 0 && nodes[0] != nil {
		// Extra diagnostic SQL is confined to the preloaded replay.
		defer observePostgres(ctx, start, nodes[0].pg, out)()
	}
	trace := newDispatchTrace(start, batches)
	trace.base, trace.offset = base, offset
	trace.onStop = func() { captureSSEAtFailure(nodes) }
	out["steady_start_utc"] = start.UTC().Format(time.RFC3339Nano)
	out["steady_target_utc"] = start.Add(duration).UTC().Format(time.RFC3339Nano)
	var group sync.WaitGroup
	for slot := range sessions {
		group.Add(1)
		go func() {
			defer group.Done()
			node, actor := nodes[slot%spaces], actorName(slot/spaces+1)
			for cycle := range seconds / 30 {
				at := start.Add(time.Duration(2+30*cycle)*time.Second + time.Duration(slot)*280*time.Millisecond)
				if !until(ctx, at) {
					return
				}
				then := time.Now()
				if then.Sub(at) > dispatchLimit {
					cancel(trace.fail(ctx, "analyst_deadline", -1, slot%spaces, errors.New("analyst schedule delay exceeded limit")))
					return
				}
				action := assignment(slot, cycle+firstCycle)
				trace.analyst(slot, cycle+firstCycle, at, then, false)
				if err := node.interact(ctx, actor, action, true); err != nil {
					cancel(trace.fail(ctx, "analyst", -1, slot%spaces, fmt.Errorf("analyst %s interaction failed: %w", action, err)))
					return
				}
				interactions[cycle*sessions+slot] = time.Since(then)
				trace.analyst(slot, cycle+firstCycle, at, then, true)
			}
		}()
	}

	err := dispatchTimed(ctx, start, batches, trace, func(ctx context.Context, j int) error {
		b := batches[j]
		n := nodes[b.space]
		d := n.devices[b.device]
		b.at += offset
		rows := b.payload(d.Device)
		then := time.Now()
		lags[j] = then.Sub(start.Add(batches[j].at))
		if err := trace.prepared(ctx, j, then, lags[j]); err != nil {
			return err
		}
		// dispatch serializes requests per workspace and joins all workers
		// before the caller reads any of these counters.
		q := &queues[b.space]
		q.Started++
		q.StartedRows += b.rows
		trace.mark(j, "sending", then)
		ctx = markDelivery(ctx, n, base+j)
		r, err := fleet.Send(ctx, n.sensor.URL, n.ca, d, rows, "1.0.0")
		returned := time.Now()
		q.DuplicateRows += r.Duplicates
		if err != nil || r != (fleet.Receipt{Accepted: b.rows}) {
			if ctx.Err() == nil {
				trace.mark(j, "rejected", returned)
			}
			return fmt.Errorf("timed mTLS batch receipt mismatch at batch %d in workspace %d", base+j, b.space)
		}
		latencies[j] = time.Since(then)
		q.Confirmed++
		q.ConfirmedRows += r.Accepted
		recordReceipt(n, r.Accepted)
		trace.mark(j, "confirmed", returned)
		return nil
	})
	if err != nil {
		cancel(err)
	}
	group.Wait()
	elapsed := time.Since(start)
	until(ctx, start.Add(duration))
	out["steady_end_utc"] = time.Now().UTC().Format(time.RFC3339Nano)
	out["steady_elapsed_ms"] = milliseconds(time.Since(start))
	for i := range queues {
		q := &queues[i]
		q.Unsent = q.Planned - q.Started
		q.Unconfirmed = q.Started - q.Confirmed
	}
	out["delivery_queues"] = queues
	out["queue_scope"] = "Issuer batches after workers joined. A missing fresh receipt is not proof of a lost record."
	if cause := context.Cause(ctx); cause != nil {
		trace.fail(ctx, "delivery", -1, -1, cause)
	}
	out["dispatch_trace"] = trace.report()
	resultErr := networkWindowResult(out, seconds, batches, lags, latencies, interactions, elapsed, context.Cause(ctx), firstCycle)
	conflicts := 0
	for _, node := range nodes {
		if node != nil {
			conflicts += int(node.editConflicts.Load())
		}
	}
	out["edit_case_conflicts"] = conflicts
	return resultErr
}

// Emit all completed samples even on cancellation. A stopped run uses its
// measured duration and never treats unsent rows as failed API receipts.
func networkResult(out object, seconds int, batches []batch, lags, latencies, interactions []time.Duration, elapsed time.Duration, failure error) error {
	return networkWindowResult(out, seconds, batches, lags, latencies, interactions, elapsed, failure, 0)
}

func networkWindowResult(out object, seconds int, batches []batch, lags, latencies, interactions []time.Duration, elapsed time.Duration, failure error, firstCycle int) error {
	const sessions = spaces * sessionsPerSpace
	duration := time.Duration(seconds) * time.Second
	var events, health, onTime, healthOnTime, processStarts int
	var samples, delays []time.Duration
	for j, d := range latencies {
		if d <= 0 {
			continue
		}
		b := batches[j]
		if b.health {
			health++
			if b.at+lags[j]+d <= duration {
				healthOnTime++
			}
		} else {
			events += b.rows
			if b.device == 0 && b.first == 1 {
				processStarts++
			}
			if b.at+lags[j]+d <= duration {
				onTime += b.rows
			}
		}
		samples = append(samples, d)
		delays = append(delays, lags[j])
	}
	out["delivery_ms"] = milliseconds(elapsed)
	out["accepted_events"] = events
	out["accepted_health_records"] = health
	out["events_acknowledged_within_target"] = onTime
	out["events_acknowledged_after_target"] = events - onTime
	out["events_without_confirmed_receipt"] = seconds*rate - events
	out["health_acknowledged_within_target"] = healthOnTime
	out["health_acknowledged_after_target"] = health - healthOnTime
	out["health_without_confirmed_receipt"] = seconds/60*spaces*devicesPerSpace - health
	out["acknowledged_by_kind"] = map[string]int{"process_start": processStarts, "connection_test": events - processStarts, "endpoint_health": health}
	out["expected_frames_from_receipts"] = streamsPerSpace * (events + health)
	window := max(duration, elapsed)
	if failure != nil {
		window = elapsed
	}
	out["throughput_window_ms"] = milliseconds(window)
	out["accepted_events_per_delivery_second"] = math.Round(1000*float64(events)/max(window, time.Nanosecond).Seconds()) / 1000
	out["delivery_target_met"] = failure == nil && onTime == seconds*rate && health == seconds/60*spaces*devicesPerSpace && elapsed <= duration
	out["delivery_window_interrupted"] = elapsed < duration && (errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded))
	out["payload_kind"] = "One controlled process_start per workspace and synthetic connection_test rows, padded inside the JSON to 1024 bytes. Each device sends one separate endpoint_health row per minute."
	out["mtls_batch_receipt"] = distribution(samples)
	out["mtls_batch_dispatch_lag"] = distribution(delays)
	out["intervals"] = object{
		"percentiles":             "Nearest rank p50, p95 and p99 in milliseconds. Only completed samples.",
		"mtls_batch_dispatch_lag": "Scheduled offset to start of fleet.Send, including payload preparation, per confirmed batch.",
		"mtls_batch_receipt":      "Start of fleet.Send through fresh receipt validation, including mTLS and projection.",
		"interactions":            "Scheduled analyst starts the operation through API response validation. Editing includes reading case state and submitting the change.",
		"delivery":                "First scheduled offset through all senders and analyst workers joining. Steady interval also waits for the target deadline on normal completion.",
		"warmup":                  "Workspace initialization through opening subscriptions and reading baseline WAL position. Excludes PostgreSQL startup.",
		"drain":                   "Wait for remaining SSE readers after delivery, WAL measurement and the cross-workspace check.",
		"reconciliation":          "First workspace count check through ordered comparisons, commit checks and shared decisions.",
		"shutdown":                "Private PostgreSQL stop through removal of the temporary tree, after the application servers have closed.",
	}
	delete(out, "max_completed_batch_dispatch_lag_ms")
	delete(out, "max_batch_receipt_ms")
	if len(samples) > 0 {
		out["max_completed_batch_dispatch_lag_ms"] = milliseconds(slices.Max(delays))
		out["max_batch_receipt_ms"] = milliseconds(slices.Max(samples))
	}
	byAction := map[string][]time.Duration{}
	completed := 0
	for i, d := range interactions {
		if d > 0 {
			completed++
			action := assignment(i%sessions, i/sessions+firstCycle)
			byAction[action] = append(byAction[action], d)
		}
	}
	results := object{}
	for name, values := range byAction {
		results[name] = distribution(values)
	}
	out["interactions"] = results
	out["completed_interactions"] = completed
	if failure != nil {
		return failure
	}
	if events != seconds*rate || health != seconds/60*spaces*devicesPerSpace || completed != sessions*(seconds/30) {
		return errors.New("incomplete timed delivery")
	}
	return nil
}
