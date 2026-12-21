package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

// Signal the first wait without polling, sleeping or advancing a live clock.
type drainWait struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (d *drainWait) Done() <-chan struct{} {
	d.once.Do(func() { close(d.waiting) })
	return d.Context.Done()
}

func TestSSEDrainKeepsFirstSnapshotAndStopsAtFinalReceipts(t *testing.T) {
	s := &sseProgress{}
	n := &partition{sse: s}
	recordReceipt(n, 2)
	// A global counter alone would miss the gap on subscriber 1.
	for subscriber, count := range []int{1, 2, 3} {
		s.validated(0, subscriber, count)
	}
	captureSSEAtFailure([]*partition{n})
	// A late fresh receipt arrives while senders are joining.
	recordReceipt(n, 1)
	s.validated(0, 0, 3)
	captureSSEAtFailure([]*partition{n})
	var queues [spaces]deliveryQueue
	queues[0] = deliveryQueue{Planned: 100, StartedRows: 4, ConfirmedRows: 3}
	ctx := &drainWait{Context: t.Context(), waiting: make(chan struct{})}
	done := make(chan object, 1)
	go func() { done <- s.drain(ctx, queues, 2*time.Second) }()
	select {
	case <-ctx.waiting:
	case result := <-done:
		t.Fatal("did not wait for the second route", result["reason"])
	case <-time.After(3 * time.Second):
		t.Fatal("missing drain wait")
	}
	s.validated(0, 1, 3)
	result := <-done
	if result["reason"] != "confirmed_prefix_reached" || result["expected_frames_at_failure"] != 6 ||
		result["missing_at_failure"] != 1 || result["excess_at_failure"] != 1 ||
		result["expected_frames_from_receipts"] != 9 || result["missing_after_drain"] != 0 ||
		result["excess_after_drain"] != 0 {
		t.Fatal("receipt snapshots changed or unsent records blocked the drain", result["reason"])
	}
	routes := result["routes"].([]object)
	if len(routes) != spaces*streamsPerSpace || routes[0]["missing_at_failure"] != 1 ||
		routes[2]["excess_at_failure"] != 1 || routes[1]["validated_after_drain"] != 3 {
		t.Fatal("individual routes lost")
	}
	out := object{"status": "FAIL", "reason": "dispatch failed", "delivery_target_met": false, "sse_drain": result}
	score(out, 60)
	if out["reason"] != "dispatch failed" || out["all_criteria_status"] != "FAIL" || out["criteria"].(object)["delivery_target"] != "FAIL" {
		t.Fatal("successful diagnostic changed a failed trial")
	}
}

func TestSSEDrainOnlyCountsValidatedOrderedIDs(t *testing.T) {
	s := &sseProgress{}
	n := &partition{sse: s, workspaceIdx: 2}
	recordReceipt(n, 2)
	ids := []string{"private-first", "private-second", "private-third"}
	expected := map[string]string{}
	for _, id := range ids {
		expected[id] = hash([]byte(id))
	}
	wire := func(id string) string {
		raw, err := json.Marshal(app.LiveEvent{Cursor: "private-cursor", Event: model.Event{
			ID: id, Workspace: spaceName(2), Source: "authenticated-endpoint", Hash: expected[id],
			Ingested: "2026-01-01T00:00:00Z", Attrs: map[string]any{"original": id, "original_sha256": expected[id]},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return "data: " + string(raw) + "\n\n"
	}
	for j, second := range []string{ids[1], ids[0], ids[2]} {
		feed := &stream{order: ids, onValidated: func(position int) { s.validated(2, j, position) }}
		_ = feed.read(strings.NewReader(wire(ids[0])+wire(second)), spaceName(2), expected)
		if feed.duplicates != []int{0, 1, 0}[j] || feed.unexpected != []int{0, 0, 1}[j] {
			t.Fatal("wrong subscriber failure")
		}
	}
	var queues [spaces]deliveryQueue
	queues[2] = deliveryQueue{ConfirmedRows: 2}
	result := s.drain(t.Context(), queues, 0)
	routes := result["routes"].([]object)[2*streamsPerSpace : 3*streamsPerSpace]
	if result["reason"] != "drain_deadline" || result["missing_after_drain"] != 2 ||
		routes[0]["validated_at_failure"] != 2 || routes[1]["validated_at_failure"] != 1 || routes[2]["validated_at_failure"] != 1 {
		t.Fatal("wrong ordered prefix counts", routes)
	}
	if b, err := json.Marshal(result); err != nil || strings.Contains(string(b), "private-") {
		t.Fatal("subscriber evidence was not redacted")
	}
}

func TestSSEDrainRespectsCancellationAndResourceAlarms(t *testing.T) {
	for failure, reason := range map[error]string{
		context.Canceled: "operator_stop", context.DeadlineExceeded: "trial_deadline",
		errors.New("resource alarm"): "reader_failure_or_resource_alarm",
	} {
		ctx, stop := context.WithCancelCause(t.Context())
		stop(failure)
		var queues [spaces]deliveryQueue
		queues[0] = deliveryQueue{ConfirmedRows: 4}
		s := &sseProgress{}
		result := s.drain(ctx, queues, time.Second)
		if result["reason"] != reason || result["missing_after_drain"] != 12 || context.Cause(ctx) != failure {
			t.Fatal("drain escaped cancellation or changed the cause", failure)
		}
	}
}

func TestSSEDrainUnacknowledgedDurableTail(t *testing.T) {
	db := receiptFixture(t)
	nodes := make([]*partition, spaces)
	var queues [spaces]deliveryQueue
	for i := range nodes {
		nodes[i] = &partition{lab: lab{scope: spaceName(i), pg: db, store: &app.Store{DB: db}}}
		queues[i].Workspace = i
	}
	queues[0] = deliveryQueue{Started: 1, StartedRows: 1, Unconfirmed: 1}
	nodes[0].orderedIDs = []string{"unacknowledged"}
	if _, err := db.Exec("INSERT INTO bluesoc_live.events VALUES(?,1,?)", spaceName(0), "unacknowledged"); err != nil {
		t.Fatal(err)
	}
	out := object{"delivery_queues": queues}
	if err := checkReceiptPrefixes(t.Context(), nodes, out); err != nil {
		t.Fatal(err)
	}
	report := out["receipt_prefix"].(object)
	if report["confirmed_rows"] != 0 || report["postgres_rows_without_receipt"] != 1 || report["sqlite_rows_without_receipt"] != 0 {
		t.Fatal("durable journal tail included in fresh receipts or hidden")
	}
}
