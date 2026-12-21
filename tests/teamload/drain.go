package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Each network reader advances only after matching the next immutable
// workspace ID, recipient and source digest in stream.read. The position
// therefore identifies an exact prefix, even when two routes lag differently.
type ssePositions [spaces]struct {
	confirmed int
	read      [streamsPerSpace]int
}

// One lock gives the first failure a consistent view of all receipts and
// routes. No reader slices, event IDs or payloads are copied into the report.
type sseProgress struct {
	mu      sync.Mutex
	live    ssePositions
	first   ssePositions
	failed  time.Time
	changed chan struct{}
}

func recordReceipt(n *partition, rows int) {
	if n != nil && n.sse != nil {
		n.sse.mu.Lock()
		n.sse.live[n.workspaceIdx].confirmed += rows
		n.sse.mu.Unlock()
	}
}

func (s *sseProgress) validated(workspace, subscriber, position int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[workspace].read[subscriber] = position
	if s.changed != nil {
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
}

func captureSSEAtFailure(nodes []*partition) {
	if len(nodes) != 0 && nodes[0] != nil && nodes[0].sse != nil {
		nodes[0].sse.capture()
	}
}

func (s *sseProgress) capture() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed.IsZero() {
		s.failed, s.first = time.Now(), s.live
	}
}

func (p *ssePositions) reached(queues *[spaces]deliveryQueue) bool {
	for i := range p {
		for _, read := range p[i].read {
			if read < queues[i].ConfirmedRows {
				return false
			}
		}
	}
	return true
}

// Dispatch has joined the senders. Some receipts may have arrived since
// the first failure. Do not wait for an unconfirmed batch or a future ID.
// The diagnostic never replaces the dispatch error or awards trial credit.
func (s *sseProgress) drain(ctx context.Context, queues [spaces]deliveryQueue, bound time.Duration) object {
	s.capture()
	start := time.Now()
	s.mu.Lock()
	changed := make(chan struct{}, 1)
	s.changed = changed
	timer := time.NewTimer(time.Until(s.failed.Add(bound)))
	defer timer.Stop()
	reason := "confirmed_prefix_reached"
	for !s.live.reached(&queues) {
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			switch cause := context.Cause(ctx); {
			case errors.Is(cause, context.Canceled):
				reason = "operator_stop"
			case errors.Is(cause, context.DeadlineExceeded):
				reason = "trial_deadline"
			default:
				reason = "reader_failure_or_resource_alarm"
			}
		case <-timer.C:
			reason = "drain_deadline"
		}
		s.mu.Lock()
		if reason != "confirmed_prefix_reached" {
			break
		}
	}
	s.changed = nil
	first, last, failed := s.first, s.live, s.failed
	s.mu.Unlock()
	end := time.Now()

	var routes []object
	var expected, missing, excess, finalExpected, finalMissing, finalExcess int
	for i, row := range first {
		target := queues[i].ConfirmedRows
		for j, read := range row.read {
			after := last[i].read[j]
			beforeGap, afterGap := row.confirmed-read, target-after
			expected += row.confirmed
			missing += max(0, beforeGap)
			excess += max(0, -beforeGap)
			finalExpected += target
			finalMissing += max(0, afterGap)
			finalExcess += max(0, -afterGap)
			routes = append(routes, object{
				"workspace_index": i, "subscriber": j + 1,
				"confirmed_at_failure": row.confirmed, "validated_at_failure": read,
				"missing_at_failure": max(0, beforeGap), "excess_at_failure": max(0, -beforeGap),
				"confirmed_after_join": target, "validated_after_drain": after,
				"missing_after_drain": max(0, afterGap), "excess_after_drain": max(0, -afterGap),
			})
		}
	}
	return object{
		"reason": reason, "limit_ms": milliseconds(bound), "wait_ms": milliseconds(end.Sub(start)),
		"failure_to_drain_end_ms":    milliseconds(end.Sub(failed)),
		"expected_frames_at_failure": expected, "missing_at_failure": missing, "excess_at_failure": excess,
		"expected_frames_from_receipts": finalExpected, "missing_after_drain": finalMissing, "excess_after_drain": finalExcess,
		"routes": routes,
		"scope":  "Ordered, validated ID prefixes per subscription versus fresh receipts at failure and after senders joined. Store rows beyond receipts are measured independently in receipt_prefix. Full-plan counts remain in streams.",
	}
}
