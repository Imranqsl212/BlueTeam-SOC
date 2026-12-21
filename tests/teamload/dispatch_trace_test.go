//go:build go1.25

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Virtual time exercises the real scheduler, its deadline timers and
// cancellation order with the production limits. No network or sleeps
// outside the test bubble are needed.
func TestDispatchTraceSlowPredecessor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		all := networkSchedule(3600)
		const slow, late = 115112, 115116
		if all[slow].space != 0 || all[late].space != 0 ||
			all[slow].at != 3257875*time.Millisecond || all[late].at != 3258*time.Second {
			t.Fatal("unexpected schedule near minute 54")
		}
		start := time.Now()
		offset := 3256 * time.Second
		first, last := 0, 0
		for i, b := range all {
			if b.at < offset {
				first = i + 1
			}
			if b.at < 3264*time.Second {
				last = i + 1
			}
		}
		window := all[first:last]
		for i := range window {
			window[i].at -= offset
		}
		tr := newDispatchTrace(start, window)
		tr.base, tr.offset = first, offset
		captured := make(chan struct{})
		tr.onStop = func() { close(captured) }
		err := dispatchTimed(t.Context(), start, window, tr, func(ctx context.Context, j int) error {
			tr.mark(j, "prepared", time.Now())
			tr.mark(j, "sending", time.Now())
			if first+j == slow {
				<-ctx.Done()
				select {
				case <-captured:
				default:
					t.Error("observation came after cancellation")
				}
				return errors.New("late transport failure must not replace the deadline")
			}
			time.Sleep(time.Millisecond)
			tr.mark(j, "confirmed", time.Now())
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "queue_deadline") || !strings.Contains(err.Error(), "115116") {
			t.Fatal(err)
		}
		r := tr.report()
		w := r["workspaces"].([]object)[0]
		f := r["first_failure"].(object)
		if f["batch_index"] != late || f["lag_us"] != dispatchLimit.Microseconds() || f["site"] != "queue_deadline" ||
			f["at_us"] != (7*time.Second).Microseconds() || r["busy_workers"] != 1 || w["waiting_on"] != "previous_batch" ||
			w["active"].(batchStamp).Index != slow || w["active"].(batchStamp).Phase != "sending" ||
			w["last_confirmed"].(batchStamp).Index >= slow || w["first_waiting"].(batchStamp).Index != late ||
			w["waiting_due"] != 43 || w["waiting_past_limit"] != 1 {
			t.Fatal(f, w)
		}
		// The failure instant includes the next five rows due at 3263.000.
		// The half-open [0,3263) hypothesis excludes that batch.
	})
}

func TestDispatchTraceQueueAccumulation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		batches := make([]batch, 100)
		for i := range batches {
			batches[i] = batch{at: time.Duration(i) * 125 * time.Millisecond, rows: 5}
		}
		tr := newDispatchTrace(time.Now(), batches)
		err := dispatchTimed(t.Context(), tr.start, batches, tr, func(ctx context.Context, j int) error {
			tr.mark(j, "prepared", time.Now())
			tr.mark(j, "sending", time.Now())
			if !until(ctx, time.Now().Add(260*time.Millisecond)) {
				return ctx.Err()
			}
			tr.mark(j, "confirmed", time.Now())
			return nil
		})
		if err == nil {
			t.Fatal("growing queue did not fail")
		}
		r := tr.report()
		w := r["workspaces"].([]object)[0]
		if w["waiting_on"] != "previous_batch" || w["mean_receipt_gap_ms"] != float64(260) ||
			w["max_receipt_gap_ms"] != float64(260) || w["first_start_lag_ms"] != float64(0) ||
			w["last_start_lag_ms"].(float64) < 4500 || w["waiting_due"].(int) < 40 {
			t.Fatal("did not expose a growing backlog", w)
		}
	})
}

func TestDispatchTraceWorkerSaturation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		batches := []batch{{space: 0}, {space: 1}, {space: 2}, {space: 3}}
		tr := newDispatchTrace(time.Now(), batches)
		err := dispatchTimed(t.Context(), tr.start, batches, tr, func(ctx context.Context, j int) error {
			tr.mark(j, "sending", time.Now())
			<-ctx.Done()
			return ctx.Err()
		})
		r := tr.report()
		w := r["workspaces"].([]object)[3]
		if err == nil || r["busy_workers"] != workers || w["waiting_on"] != "worker_slots" ||
			w["active"] != nil || w["first_waiting"].(batchStamp).Index != 3 {
			t.Fatal(err, w)
		}
	})
}

func TestDispatchTraceLatePreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		batches := []batch{{space: 1, health: true, rows: 1}}
		tr := newDispatchTrace(time.Now(), batches)
		err := dispatchTimed(t.Context(), tr.start, batches, tr, func(ctx context.Context, j int) error {
			time.Sleep(dispatchLimit + time.Millisecond)
			then := time.Now()
			return tr.prepared(ctx, j, then, then.Sub(tr.start.Add(batches[j].at)))
		})
		r := tr.report()
		f := r["first_failure"].(object)
		b := r["workspaces"].([]object)[1]["active"].(batchStamp)
		if err == nil || f["site"] != "worker_deadline" || f["lag_us"] != int64(5001000) ||
			r["waiting_due"] != 0 || b.Phase != "prepared" || b.Send != 0 || b.Kind != "heartbeat" {
			t.Fatal(err, f, b)
		}
	})
}

func TestDispatchTraceCancellationKeepsFirstCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancelCause(t.Context())
		defer stop(nil)
		batches := []batch{{rows: 5}, {rows: 5}}
		tr := newDispatchTrace(time.Now(), batches)
		cause := errors.New("private text must be absent")
		err := dispatchTimed(ctx, tr.start, batches, tr, func(ctx context.Context, j int) error {
			tr.mark(j, "sending", time.Now())
			stop(cause)
			<-ctx.Done()
			return errors.New("secondary sender error")
		})
		r := tr.report()
		w := r["workspaces"].([]object)[0]
		if !errors.Is(err, cause) || r["first_failure"].(object)["site"] != "context_stop" ||
			w["active"].(batchStamp).Phase != "sending" || w["first_waiting"].(batchStamp).Index != 1 {
			t.Fatal(err, w)
		}
		if raw, e := json.Marshal(r); e != nil || strings.Contains(string(raw), "private") {
			t.Fatal("failure details leaked", e)
		}
	})
}

func TestDispatchTraceWindowBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		batches := make([]batch, 2*traceSlots)
		for i := range batches {
			batches[i] = batch{at: time.Duration(i) * (time.Second / rate), rows: 1}
		}
		tr := newDispatchTrace(time.Now(), batches)
		err := dispatchTimed(t.Context(), tr.start, batches, tr, func(ctx context.Context, j int) error {
			tr.mark(j, "prepared", time.Now())
			tr.mark(j, "sending", time.Now())
			time.Sleep(time.Millisecond)
			tr.mark(j, "confirmed", time.Now())
			return nil
		})
		r := tr.report()
		stamps := r["batches"].([]batchStamp)
		if err != nil || r["first_failure"] != nil || len(tr.completed) != traceSlots ||
			len(stamps) != rate*60+1 || stamps[0].Release != r["from_us"] || stamps[len(stamps)-1].Index != len(batches)-1 {
			t.Fatal(err, len(stamps))
		}
		for _, s := range stamps {
			if s.Issue < s.Plan || s.Prepare < s.Issue || s.Prepared < s.Prepare || s.Send < s.Prepared || s.Response < s.Send ||
				s.Release < s.Response || s.Phase != "released" {
				t.Fatal(s)
			}
		}
	})
}
