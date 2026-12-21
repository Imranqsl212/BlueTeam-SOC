package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLateAcknowledgmentFailsTargetOnly(t *testing.T) {
	// Independent synthetic counters exercise the scorer without a load.
	out := object{"status": "PASS", "temporary_data_removed": true, "cross_workspace_status": 404, "subscriptions_verified": true,
		"event_commit_samples": 6000, "health_commit_samples": 500,
		"receipt_prefix": object{"status": "PASS", "verified_in_both": 6500, "confirmed_rows": 6500},
		"restart":        object{"status": "PASS", "workspaces_verified": spaces},
		"streams":        object{"frames": 19500, "missing_at_close": 0, "duplicate_frames": 0, "foreign_frames": 0, "unexpected_or_reordered_frames": 0, "invalid_frames": 0},
	}
	var progress []object
	for index := range spaces {
		n := eventQuota(60, index) + 25
		progress = append(progress, object{"postgres_head": n, "postgres_published": n, "postgres_rows": n,
			"sqlite_head": n, "sqlite_rows": n, "sqlite_originals": n, "original_hashes_verified": n, "ordered_records_verified": n,
			"original_sequence_sha256": "fixture", "planned_sequence_sha256": "fixture"})
	}
	out["reconciliation"] = progress
	batches := networkSchedule(60)
	lag := make([]time.Duration, len(batches))
	latency := make([]time.Duration, len(batches))
	actions := make([]time.Duration, 200)
	for i := range latency {
		latency[i] = time.Millisecond
	}
	for i := range actions {
		actions[i] = time.Millisecond
	}
	if err := networkResult(out, 60, batches, lag, latency, actions, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	score(out, 60)
	if out["all_criteria_status"] != "PASS" {
		t.Fatal("complete trial rejected", out["criteria"])
	}
	late := len(batches) - 1
	if batches[late].health {
		t.Fatal("last event missing")
	}
	lag[late] = time.Second
	if err := networkResult(out, 60, batches, lag, latency, actions, time.Minute+time.Second, nil); err != nil {
		t.Fatal(err)
	}
	score(out, 60)
	criteria := out["criteria"].(object)
	if out["all_criteria_status"] != "FAIL" || criteria["delivery_target"] != "FAIL" || criteria["all_receipts"] != "PASS" ||
		criteria["ordered_evidence"] != "PASS" || out["events_acknowledged_after_target"] != batches[late].rows ||
		out["events_without_confirmed_receipt"] != 0 || out["delivery_target_met"] != false {
		t.Fatal("late acknowledgment misclassified", criteria)
	}
	progress[0]["sqlite_originals"] = 2424
	progress[1]["original_sequence_sha256"] = "incorrect"
	out["streams"].(object)["foreign_frames"] = 1
	score(out, 60)
	criteria = out["criteria"].(object)
	if criteria["sqlite_counts"] != "FAIL" || criteria["postgres_counts"] != "PASS" || criteria["source_hashes"] != "FAIL" || criteria["sse_subscriptions"] != "FAIL" {
		t.Fatal("different faults conflated", criteria)
	}
}

func TestInterruptedProofRemainsIncomplete(t *testing.T) {
	row := object{"workspace_index": 0, "postgres_rows": 2425, "postgres_head": 2425, "postgres_published": 2425}
	p := newProof()
	p.verified = 128
	p.originals = 128
	p.finish(row, time.Now(), readError("journal cursor", 129, context.DeadlineExceeded))
	out := object{"status": "FAIL", "phase": "team_reconcile", "reconciliation": []object{row}, "reconciliation_failure": row,
		"delivery_queues": []deliveryQueue{{Planned: 4, Started: 3, Confirmed: 2, Unsent: 1, Unconfirmed: 1}},
		"reason":          "private database text", "streams": object{"foreign_frames": 0, "raw": "private"}}
	score(out, 60)
	criteria := out["criteria"].(object)
	if criteria["ordered_evidence"] != "INCOMPLETE" || criteria["source_hashes"] != "INCOMPLETE" ||
		criteria["commit_clocks"] != "INCOMPLETE" || criteria["all_receipts"] != "NOT_RUN" || out["all_criteria_status"] != "FAIL" {
		t.Fatal("timeout misclassified", criteria)
	}
	var buf bytes.Buffer
	if err := writeCheckpoint(&buf, out, time.Now()); err != nil {
		t.Fatal(err)
	}
	var checkpoint object
	if json.Unmarshal(buf.Bytes(), &checkpoint) != nil || bytes.Contains(buf.Bytes(), []byte("private")) || checkpoint["delivery_queues"] == nil ||
		checkpoint["reconciliation_failure"].(object)["failure_kind"] != "deadline" {
		t.Fatal("missing or unsafe before-cleanup diagnostic")
	}
}

func TestInterruptedWindowKeepsObservedFailures(t *testing.T) {
	out := object{"status": "FAIL", "subscriptions_verified": false, "streams": streamReport(nil, 19500)}
	if err := networkResult(out, 60, nil, nil, nil, nil, time.Second, context.Canceled); err != context.Canceled {
		t.Fatal(err)
	}
	score(out, 60)
	criteria := out["criteria"].(object)
	if criteria["all_receipts"] != "INCOMPLETE" || criteria["analyst_interactions"] != "INCOMPLETE" ||
		criteria["sse_subscriptions"] != "INCOMPLETE" || criteria["delivery_target"] != "FAIL" ||
		out["all_criteria_status"] != "FAIL" || out["delivery_target_met"] != false {
		t.Fatal("unattempted work scored as evidence", criteria)
	}
	out["streams"].(object)["foreign_frames"] = 1
	score(out, 60)
	if out["criteria"].(object)["sse_subscriptions"] != "FAIL" {
		t.Fatal("observed wrong recipient masked by interruption")
	}
}

func TestDispatchFailureCheckpointSeparatesReceiptsStreamsAndStores(t *testing.T) {
	// A scheduled send exceeded the guard. Two batches have fresh receipts,
	// one frame has not arrived at close and the store scan never started.
	out := object{"exercise": soakName, "phase": "network_delivery", "status": "FAIL", "subscriptions_verified": false}
	batches := []batch{{rows: 5}, {health: true, rows: 1}, {rows: 3}}
	failure := errors.New("synthetic delayed send")
	if err := networkResult(out, 3600, batches, make([]time.Duration, 3),
		[]time.Duration{time.Millisecond, time.Millisecond, 0}, nil, dispatchLimit+time.Second, failure); err != failure {
		t.Fatal("dispatch failure lost")
	}
	out["streams"] = object{"target_frames": 1170000, "frames": 17, "missing_at_close": 1170000 - 17,
		"duplicate_frames": 0, "foreign_frames": 0, "unexpected_or_reordered_frames": 0, "invalid_frames": 0}
	counters := func() sql.DBStats { return sql.DBStats{OpenConnections: 1, Idle: 1} }
	projections := make([]func() sql.DBStats, spaces)
	for i := range projections {
		projections[i] = counters
	}
	out["postgres_pool"], out["sqlite_pool"] = samplePools(counters, projections)()
	var buf bytes.Buffer
	if err := writeCheckpoint(&buf, out, time.Now()); err != nil {
		t.Fatal(err)
	}
	var check object
	if err := json.Unmarshal(buf.Bytes(), &check); err != nil {
		t.Fatal(err)
	}
	streams := check["streams"].(object)
	if check["expected_frames_from_receipts"] != float64(18) || streams["frames"] != float64(17) ||
		streams["missing_at_close"] != float64(1170000-17) || check["events_without_confirmed_receipt"] != float64(360000-5) ||
		check["health_without_confirmed_receipt"] != float64(30000-1) || check["reconciliation_totals"] != nil {
		t.Error("checkpoint conflates receipt and plan counts or reports an unmeasured store comparison")
	}
	pg, _ := check["postgres_pool"].(object)
	sqlite, _ := check["sqlite_pool"].(object)
	bySpace, _ := sqlite["workspaces"].([]any)
	if pg["max_open"] != float64(1) || sqlite["max_open"] != float64(spaces) || len(bySpace) != spaces {
		t.Error("checkpoint omitted delivery pool metrics")
	}
	score(out, 3600)
	criteria := out["criteria"].(object)
	if out["all_criteria_status"] != "FAIL" || criteria["delivery_target"] != "FAIL" ||
		criteria["all_receipts"] != "FAIL" || criteria["sse_subscriptions"] != "FAIL" ||
		criteria["postgres_counts"] != "NOT_RUN" || criteria["sqlite_counts"] != "NOT_RUN" ||
		criteria["source_hashes"] != "NOT_RUN" || criteria["ordered_evidence"] != "NOT_RUN" {
		t.Fatalf("partial delivery misclassified: %+v", criteria)
	}
}

// Exercise the same request and response path with an in-memory transport.
// Avoid opening a socket or sending any request to a deployed service.
type isolationTransport int

func (code isolationTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if code == 0 {
		return nil, context.Canceled
	}
	return &http.Response{StatusCode: int(code), Body: http.NoBody, Request: r}, nil
}

func TestCrossWorkspaceResponseVerdict(t *testing.T) {
	for _, tc := range []struct {
		status  int
		verdict string
	}{{404, "PASS"}, {200, "FAIL"}, {403, "FAIL"}, {0, "INCOMPLETE"}} {
		peer := &lab{scope: spaceName(1), ui: &httptest.Server{URL: "http://127.0.0.1"}, client: &http.Client{Transport: isolationTransport(tc.status)}}
		out := object{}
		err := peer.checkIsolation(t.Context(), "synthetic:1", out)
		score(out, 60)
		if (err == nil) != (tc.status == 404) || out["criteria"].(object)["cross_workspace"] != tc.verdict ||
			tc.status != 0 && out["cross_workspace_status"] != tc.status {
			t.Fatal("isolation response misclassified", tc, err, out)
		}
	}
}

func TestCheckpointIncludesFirstAndLastFailures(t *testing.T) {
	out := object{}
	for _, category := range []string{"commit_clock", "statement_timeout"} {
		entry := object{}
		p := newProof()
		p.finish(entry, time.Now(), mismatch(category, "journal", 129, "controlled failure"))
		recordFailure(out, entry)
	}
	var b bytes.Buffer
	if err := writeCheckpoint(&b, out, time.Now()); err != nil {
		t.Fatal(err)
	}
	var check object
	if json.Unmarshal(b.Bytes(), &check) != nil || check["reconciliation_failure"].(object)["failure_kind"] != "commit_clock" ||
		check["last_reconciliation_failure"].(object)["failure_kind"] != "statement_timeout" {
		t.Fatal("last read failure hidden by first clock failure")
	}
}

func TestEnvelopeFailureIsNotAProvenHashMismatch(t *testing.T) {
	row := journalRow{position: 129, raw: []byte(`{"reader":"endpoint/1"}`)}
	p := newProof()
	entry := object{}
	p.finish(entry, time.Now(), p.checkOriginal(&row, "planned", "stamp", "ingested"))
	if entry["failure_kind"] != "envelope" || proofVerdict([]object{entry}, 60, true) != "INCOMPLETE" || proofVerdict([]object{entry}, 60, false) != "FAIL" {
		t.Fatal("invalid envelope presented as a known hash mismatch")
	}
	entry["failure_kind"] = "source_digest"
	if proofVerdict([]object{entry}, 60, true) != "FAIL" {
		t.Fatal("known mismatch hidden")
	}
}

func TestPartialRestartCannotCompleteTrial(t *testing.T) {
	out := object{"status": "FAIL", "receipt_prefix": object{"status": "PASS", "verified_in_both": 2040, "confirmed_rows": 2040},
		"restart": object{"status": "PASS", "workspaces_verified": spaces, "partial_delivery": true}}
	score(out, 60)
	c := out["criteria"].(object)
	if c["receipt_prefix"] != "INCOMPLETE" || c["restart"] != "INCOMPLETE" || out["all_criteria_status"] != "FAIL" {
		t.Fatal(c)
	}
	out["receipt_prefix"].(object)["status"] = "FAIL"
	score(out, 60)
	if out["criteria"].(object)["receipt_prefix"] != "FAIL" {
		t.Fatal("missing confirmed ID lost its failure status")
	}
}
