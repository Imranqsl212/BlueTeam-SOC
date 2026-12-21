package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

func TestStreamFailureReportsSafeCategoryWithoutPayload(t *testing.T) {
	s := &stream{scope: "fleet-load-01", subscriber: 3, order: []string{"expected"}}
	err := s.read(strings.NewReader("event: access-revoked\ndata: {\"error\":\"access revoked\"}\n\n"), s.scope, map[string]string{"expected": strings.Repeat("a", 64)})
	if err == nil || s.failureKind != "access_revoked" || s.invalid != 1 {
		t.Fatalf("terminal classification = %q, invalid=%d, err=%v", s.failureKind, s.invalid, err)
	}
	report := streamReport([]*stream{s}, 1)
	encoded := report["routes"].([]object)[0]
	if encoded["failure_kind"] != "access_revoked" || strings.Contains(fmt.Sprint(report), "access revoked") {
		t.Fatalf("failure report leaked payload or lost category: %#v", report)
	}
}

func TestNetworkSubscriberRequiresPlannedOrderAndRecipient(t *testing.T) {
	data := func(w, id string) string {
		digest := hash([]byte(id))
		frame := app.LiveEvent{Cursor: "cursor", Event: model.Event{
			ID: id, Workspace: w, Source: "authenticated-endpoint", Hash: digest, Ingested: "2026-01-01T00:00:00Z",
			Attrs: map[string]any{"original": id, "original_sha256": digest},
		}}
		wire, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		return "data: " + string(wire) + "\n\n"
	}
	a, b := data(workspace, "a"), data(workspace, "b")
	expected := map[string]string{"a": hash([]byte("a")), "b": hash([]byte("b"))}
	for _, tc := range []struct{ input, problem string }{
		{a + b, ""}, {a + a, "duplicate_frames"}, {b + a, "unexpected_or_reordered_frames"},
		{data("different", "a") + b, "foreign_frames"}, {strings.Replace(a, "authenticated-endpoint", "imported", 1) + b, "invalid_frames"},
	} {
		s := &stream{scope: workspace, subscriber: 1, order: []string{"a", "b"}}
		err := s.read(strings.NewReader(tc.input), workspace, expected)
		report := streamReport([]*stream{s}, 2)
		if tc.problem == "" {
			if err != nil || report["frames"] != 2 || len(s.envelopes) != 2 || len(s.records) != 0 {
				t.Fatal(err, report)
			}
		} else if err == nil || report[tc.problem] != 1 {
			t.Fatal(tc.problem, err, report)
		}
	}
}

func TestPostgresCommitClockAndBounds(t *testing.T) {
	var samples commitSamples
	t0 := time.Unix(300, 0)
	if samples.observe(t0, t0.Add(-time.Millisecond), false) == nil || samples.observe(time.Time{}, t0, true) == nil {
		t.Fatal("missing or reversed times accepted")
	}
	if samples.observe(t0, t0.Add(242*time.Microsecond), false) != nil || samples.observe(t0, t0, true) != nil {
		t.Fatal("valid times rejected")
	}
	if samples.result()["events"].(object)["p95_ms"] != 0.242 || samples.result()["heartbeats"].(object)["samples"] != 1 {
		t.Fatal(samples.result())
	}
	if probeTeam().rssLimit() != 192<<20 || networkTeam().heapLimit() != 112<<20 || soakTeam().rssLimit() != 512<<20 || soakTeam().networkSeconds() != 3600 || deployment(3600)["expected_stream_frames"] != 1170000 {
		t.Fatal("review load resource or workload changes")
	}
}
