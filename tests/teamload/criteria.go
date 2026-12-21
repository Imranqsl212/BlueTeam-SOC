package main

import (
	"encoding/json"
	"io"
	"time"
)

func result(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

// Keep the functional return code distinct from the fixed delivery target.
// A successful drain can never compensate for a late acknowledgment.
func score(out object, seconds int) {
	criteria := object{}
	for _, key := range []string{"delivery_target", "all_receipts", "postgres_counts", "sqlite_counts", "source_hashes", "ordered_evidence", "sse_subscriptions", "commit_clocks", "analyst_interactions", "cross_workspace", "cleanup"} {
		criteria[key] = "NOT_RUN"
	}
	events, health := seconds*rate, seconds/60*spaces*devicesPerSpace
	records := events + health
	for _, key := range []string{"receipt_prefix", "restart"} {
		criteria[key] = "NOT_RUN"
		if detail, ok := out[key].(object); ok {
			criteria[key] = detail["status"]
			full := detail["verified_in_both"] == records && detail["confirmed_rows"] == records
			if key == "restart" {
				full = detail["partial_delivery"] != true && detail["workspaces_verified"] == spaces
			}
			if detail["status"] == "PASS" && !full {
				criteria[key] = "INCOMPLETE"
			}
		}
	}
	if _, ok := out["delivery_target_met"]; ok {
		criteria["delivery_target"] = result(out["delivery_target_met"] == true)
		criteria["all_receipts"] = result(out["accepted_events"] == events && out["accepted_health_records"] == health)
		criteria["analyst_interactions"] = result(out["completed_interactions"] == spaces*sessionsPerSpace*(seconds/30))
		if out["delivery_window_interrupted"] == true {
			for _, key := range []string{"all_receipts", "analyst_interactions"} {
				if criteria[key] == "FAIL" {
					criteria[key] = "INCOMPLETE"
				}
			}
		}
	}
	if state, ok := out["streams"].(object); ok {
		noRejectedFrames := state["duplicate_frames"] == 0 && state["foreign_frames"] == 0 &&
			state["unexpected_or_reordered_frames"] == 0 && state["invalid_frames"] == 0
		criteria["sse_subscriptions"] = result(out["subscriptions_verified"] == true && state["frames"] == records*streamsPerSpace &&
			state["missing_at_close"] == 0 && noRejectedFrames)
		if noRejectedFrames && state["missing_at_close"] != 0 && (out["delivery_window_interrupted"] == true || out["subscription_check_interrupted"] == true) {
			criteria["sse_subscriptions"] = "INCOMPLETE"
		}
	}
	if out["cross_workspace_status"] != nil {
		criteria["cross_workspace"] = result(out["cross_workspace_status"] == 404)
	} else if out["cross_workspace_attempted"] == true {
		criteria["cross_workspace"] = "INCOMPLETE"
	}
	if progress, ok := out["reconciliation"].([]object); ok {
		criteria["postgres_counts"] = storeCounts(progress, seconds, "postgres_head", "postgres_published", "postgres_rows")
		criteria["sqlite_counts"] = storeCounts(progress, seconds, "sqlite_head", "sqlite_rows", "sqlite_originals")
		criteria["source_hashes"] = proofVerdict(progress, seconds, true)
		criteria["ordered_evidence"] = proofVerdict(progress, seconds, false)
		criteria["commit_clocks"] = "INCOMPLETE"
		if out["event_commit_samples"] == events && out["health_commit_samples"] == health {
			criteria["commit_clocks"] = "PASS"
		}
		for _, entry := range progress {
			if entry["commit_clock_gaps"] != nil {
				criteria["commit_clocks"] = "FAIL"
			}
		}
	}
	if done, ok := out["temporary_data_removed"].(bool); ok {
		criteria["cleanup"] = result(done)
	}
	out["criteria"] = criteria
	passed := out["status"] == "PASS"
	for _, status := range criteria {
		passed = passed && status == "PASS"
	}
	out["all_criteria_status"] = result(passed)
}

func storeCounts(progress []object, seconds int, columns ...string) string {
	complete := len(progress) == spaces
	for i, entry := range progress {
		want := eventQuota(seconds, i) + seconds/60*devicesPerSpace
		for _, column := range columns {
			if n, ok := entry[column].(int); !ok {
				complete = false
			} else if n != want {
				return "FAIL"
			}
		}
	}
	if !complete {
		return "INCOMPLETE"
	}
	return "PASS"
}

// An interrupted scan cannot support a verdict about unread bytes. Reject
// proven disagreements separately from missing coverage.
func proofVerdict(progress []object, seconds int, sources bool) string {
	complete := len(progress) == spaces
	for i, entry := range progress {
		want := eventQuota(seconds, i) + seconds/60*devicesPerSpace
		if sources {
			switch entry["failure_kind"] {
			case "source_digest":
				return "FAIL"
			case "envelope", "event_kind":
				complete = false
				continue
			}
			if entry["original_hashes_verified"] != want || entry["planned_sequence_sha256"] == nil {
				complete = false
			} else if entry["planned_sequence_sha256"] != entry["original_sequence_sha256"] {
				return "FAIL"
			}
			continue
		}
		switch entry["failure_kind"] {
		case nil, "commit_clock":
		case "deadline", "cancelled", "query_cancelled", "statement_timeout", "read_error":
			complete = false
		default:
			return "FAIL"
		}
		if entry["ordered_records_verified"] != want {
			complete = false
		}
	}
	if !complete {
		return "INCOMPLETE"
	}
	return "PASS"
}

func recordFailure(out, entry object) {
	if out["reconciliation_failure"] == nil {
		out["reconciliation_failure"] = entry
	} else {
		out["last_reconciliation_failure"] = entry
	}
}

// Preserve bounded diagnostics separately before deleting a failed trial.
// Only explicit counters and known labels are included. No requests, device
// identifiers, credentials, database errors, paths or server addresses.
func writeCheckpoint(w io.Writer, out object, started time.Time) error {
	checkpoint := object{"checkpoint": "before_temporary_cleanup", "elapsed_ms": milliseconds(time.Since(started))}
	for _, key := range []string{"exercise", "phase", "steady_start_utc", "steady_end_utc", "delivery_target_met", "delivery_queues", "accepted_events",
		"events_acknowledged_within_target", "events_acknowledged_after_target", "events_without_confirmed_receipt", "accepted_health_records",
		"health_acknowledged_within_target", "health_acknowledged_after_target", "health_without_confirmed_receipt", "expected_frames_from_receipts",
		"postgres_pool", "sqlite_pool", "completed_interactions", "receipt_prefix", "restart",
		"dispatch_trace", "receiver_trace", "role_trace", "sse_drain", "postgres_checkpoints",
		"subscriptions_verified", "cross_workspace_attempted", "cross_workspace_status", "delivery_window_interrupted", "subscription_check_interrupted",
		"reconciliation_failure", "last_reconciliation_failure", "reconciliation_ms", "reconciliation_totals", "event_commit_samples", "health_commit_samples"} {
		if v, ok := out[key]; ok {
			checkpoint[key] = v
		}
	}
	if s, ok := out["streams"].(object); ok {
		counters := object{}
		for _, key := range []string{"target_frames", "frames", "missing_at_close", "duplicate_frames", "foreign_frames", "unexpected_or_reordered_frames", "invalid_frames"} {
			counters[key] = s[key]
		}
		checkpoint["streams"] = counters
	}
	return json.NewEncoder(w).Encode(checkpoint)
}
