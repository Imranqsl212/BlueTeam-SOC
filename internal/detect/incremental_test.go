package detect

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

func incrementalEvent(id, timestamp, host, image, parent string) model.Event {
	attrs := map[string]any{"Image": `C:\Lab\` + image}
	if parent != "" {
		attrs["ParentImage"] = `C:\Lab\` + parent
	}
	return model.Event{
		ID: id, Workspace: "training", Source: "endpoint-a", Host: host,
		Product: "windows", Kind: "process_start", TS: timestamp,
		Attrs: attrs, Hash: "hash-" + id,
	}
}

func evaluateIncremental(t *testing.T, evaluator *IncrementalEvaluator, event model.Event) IncrementalResult {
	t.Helper()
	result, err := evaluator.Evaluate(context.Background(), event)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIncrementalAlertEvidenceDedupAndRuleSnapshot(t *testing.T) {
	rule := parsed(t, revB)
	digest, ruleID := rule.Digest, rule.ID
	evaluator, err := NewIncrementalEvaluator(rule, IncrementalConfig{Revision: "revision-42", MaxSeen: 4})
	if err != nil {
		t.Fatal(err)
	}
	// Public identity fields on the caller's Rule cannot mutate an evaluator
	// after construction.
	rule.ID, rule.Digest = "changed", "changed"
	event := incrementalEvent("event-1", "2026-03-01T10:00:00Z", "host-a", "LedgerExport.exe", "SheetViewer.exe")
	result := evaluateIncremental(t, evaluator, event)
	if !result.Trace.Match || result.Alert == nil {
		t.Fatalf("expected an alert, got %+v", result)
	}
	alert := result.Alert
	if alert.Alert.RuleID != ruleID || alert.RuleDigest != digest || alert.Revision != "revision-42" ||
		alert.Alert.Revision != "revision-42" || alert.Alert.EventID != event.ID ||
		alert.DedupKey == "" || alert.DedupKey != alert.Alert.ID ||
		!slices.Equal(alert.EvidenceIDs, []string{event.ID}) ||
		alert.Explanation != alert.Alert.Reason || !strings.Contains(alert.Explanation, "All predicates") {
		t.Fatalf("incomplete explainable alert: %+v", alert)
	}

	duplicate := evaluateIncremental(t, evaluator, event)
	if !duplicate.Duplicate || duplicate.Alert != nil {
		t.Fatalf("expected duplicate suppression, got %+v", duplicate)
	}
	conflict := event
	conflict.Hash = "different-normalized-hash"
	if _, err := evaluator.Evaluate(context.Background(), conflict); !errors.Is(err, ErrIncrementalConflict) {
		t.Fatalf("expected scoped ID conflict, got %v", err)
	}

	second, err := NewIncrementalEvaluator(parsed(t, revB), IncrementalConfig{Revision: "revision-42"})
	if err != nil {
		t.Fatal(err)
	}
	secondAlert := evaluateIncremental(t, second, event).Alert
	if secondAlert == nil || secondAlert.DedupKey != alert.DedupKey {
		t.Fatalf("dedup key is not deterministic: %v != %v", secondAlert, alert)
	}
	differentSource := event
	differentSource.Source = "endpoint-b"
	if other := evaluateIncremental(t, second, differentSource).Alert; other == nil || other.DedupKey == alert.DedupKey {
		t.Fatalf("source scope was not included in dedup key: %+v", other)
	}

	stats := evaluator.Stats()
	if stats.Attempts != 3 || stats.Evaluated != 1 || stats.Matched != 1 || stats.Alerts != 1 ||
		stats.Duplicates != 1 || stats.Conflicts != 1 || stats.TotalDurationNS < stats.MaxDurationNS ||
		stats.TotalDurationNS <= 0 || stats.MaxDurationNS <= 0 {
		t.Fatalf("wrong evaluation statistics: %+v", stats)
	}
}

func TestIncrementalDuplicateHistoryIsBounded(t *testing.T) {
	evaluator, err := NewIncrementalEvaluator(parsed(t, revA), IncrementalConfig{MaxSeen: 2})
	if err != nil {
		t.Fatal(err)
	}
	var firstKey string
	for i, id := range []string{"one", "two", "three"} {
		result := evaluateIncremental(t, evaluator, incrementalEvent(id, "", "host-a", "LedgerExport.exe", ""))
		if result.Alert == nil {
			t.Fatalf("event %d did not alert", i)
		}
		if i == 0 {
			firstKey = result.Alert.DedupKey
		}
	}
	replayed := evaluateIncremental(t, evaluator, incrementalEvent("one", "", "host-a", "LedgerExport.exe", ""))
	if replayed.Duplicate || replayed.Alert == nil || replayed.Alert.DedupKey != firstKey {
		t.Fatalf("evicted event should retain a stable downstream dedup key: %+v", replayed)
	}
	if len(evaluator.seen) != 2 || len(evaluator.seenOrder) != 2 {
		t.Fatalf("duplicate history exceeded its bound: map=%d ring=%d", len(evaluator.seen), len(evaluator.seenOrder))
	}
	stats := evaluator.Stats()
	if stats.Alerts != 4 || stats.DedupEvicted != 2 {
		t.Fatalf("wrong bounded history statistics: %+v", stats)
	}
}

func TestIncrementalCorrelationOutOfOrderEvictionAndStableEvidence(t *testing.T) {
	correlation := &WindowCorrelation{Threshold: 2, Window: 30 * time.Second, GroupBy: []string{"host"}}
	evaluator, err := NewIncrementalEvaluator(parsed(t, revA), IncrementalConfig{
		Revision: "corr-1", MaxSeen: 1, MaxTracked: 4, Correlation: correlation,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Configuration is snapshotted along with the rule.
	correlation.Threshold = 99
	correlation.GroupBy[0] = "user"

	e2 := incrementalEvent("e2", "2026-03-01T10:00:20Z", "host-a", "LedgerExport.exe", "")
	e1 := incrementalEvent("e1", "2026-03-01T10:00:10Z", "host-a", "LedgerExport.exe", "")
	if result := evaluateIncremental(t, evaluator, e2); result.Alert != nil {
		t.Fatalf("alerted below threshold: %+v", result)
	}
	alert := evaluateIncremental(t, evaluator, e1).Alert
	if alert == nil || !slices.Equal(alert.EvidenceIDs, []string{"e1", "e2"}) ||
		alert.Alert.EventID != "e2" || alert.Group["host"] != "host-a" ||
		alert.WindowStart != "2026-03-01T10:00:10Z" || alert.WindowEnd != "2026-03-01T10:00:20Z" ||
		!strings.Contains(alert.Explanation, "threshold 2") || !strings.Contains(alert.Explanation, "host=host-a") {
		t.Fatalf("wrong out-of-order correlation alert: %+v", alert)
	}
	// e2 has left the one-entry general history, but remains protected by the
	// bounded correlation-state identity index.
	if duplicate := evaluateIncremental(t, evaluator, e2); !duplicate.Duplicate || duplicate.Alert != nil {
		t.Fatalf("tracked event was not deduplicated: %+v", duplicate)
	}
	e3 := incrementalEvent("e3", "2026-03-01T10:00:25Z", "host-a", "LedgerExport.exe", "")
	if active := evaluateIncremental(t, evaluator, e3); active.Alert != nil {
		t.Fatalf("active threshold emitted repeatedly: %+v", active)
	}

	// A later non-matching event advances the event-time watermark and evicts
	// stale matches without needing a new match.
	advance := incrementalEvent("advance", "2026-03-01T10:01:00Z", "host-a", "Other.exe", "")
	if result := evaluateIncremental(t, evaluator, advance); result.Trace.Match || result.Alert != nil {
		t.Fatalf("watermark event unexpectedly matched: %+v", result)
	}
	late := incrementalEvent("late", "2026-03-01T10:00:20Z", "host-a", "LedgerExport.exe", "")
	if result := evaluateIncremental(t, evaluator, late); !result.Late || result.Alert != nil {
		t.Fatalf("late match entered correlation state: %+v", result)
	}
	e4 := incrementalEvent("e4", "2026-03-01T10:01:00Z", "host-a", "LedgerExport.exe", "")
	e5 := incrementalEvent("e5", "2026-03-01T10:01:05Z", "host-a", "LedgerExport.exe", "")
	if result := evaluateIncremental(t, evaluator, e4); result.Alert != nil {
		t.Fatalf("new window alerted below threshold: %+v", result)
	}
	secondAlert := evaluateIncremental(t, evaluator, e5).Alert
	if secondAlert == nil || !slices.Equal(secondAlert.EvidenceIDs, []string{"e4", "e5"}) || secondAlert.DedupKey == alert.DedupKey {
		t.Fatalf("wrong second-window alert: %+v", secondAlert)
	}

	// The same evidence has one key regardless of arrival order.
	reverse, err := NewIncrementalEvaluator(parsed(t, revA), IncrementalConfig{
		Revision: "corr-1", Correlation: &WindowCorrelation{Threshold: 2, Window: 30 * time.Second, GroupBy: []string{"host"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	evaluateIncremental(t, reverse, e1)
	reverseAlert := evaluateIncremental(t, reverse, e2).Alert
	if reverseAlert == nil || reverseAlert.DedupKey != alert.DedupKey ||
		reverseAlert.Alert.EventID != alert.Alert.EventID || reverseAlert.Explanation != alert.Explanation {
		t.Fatalf("arrival order changed the alert: %+v vs %+v", reverseAlert, alert)
	}

	stats := evaluator.Stats()
	if stats.Alerts != 2 || stats.Evicted != 3 || stats.Late != 1 || stats.Suppressed != 1 ||
		stats.Duplicates != 1 || stats.Tracked != 2 || len(evaluator.trackedID) != 2 {
		t.Fatalf("wrong correlation statistics: %+v", stats)
	}
}

func TestIncrementalCapacityBudgetCancellationAndDiagnostics(t *testing.T) {
	capacity, err := NewIncrementalEvaluator(parsed(t, revA), IncrementalConfig{
		MaxTracked:  2,
		Correlation: &WindowCorrelation{Threshold: 2, Window: time.Hour, GroupBy: []string{"host"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, host := range []string{"host-a", "host-b"} {
		result := evaluateIncremental(t, capacity, incrementalEvent(string(rune('a'+i)), "2026-03-01T10:00:00Z", host, "LedgerExport.exe", ""))
		if result.Alert != nil {
			t.Fatalf("unexpected cross-group correlation: %+v", result)
		}
	}
	third := incrementalEvent("c", "2026-03-01T10:00:01Z", "host-c", "LedgerExport.exe", "")
	for i := 0; i < 2; i++ {
		result, err := capacity.Evaluate(context.Background(), third)
		if !errors.Is(err, ErrIncrementalCapacity) || result.Duplicate || !result.Trace.Match {
			t.Fatalf("capacity attempt %d was not retryable: result=%+v err=%v", i, result, err)
		}
	}
	if stats := capacity.Stats(); stats.Tracked != 2 || stats.Rejected != 2 || stats.Duplicates != 0 || stats.Evaluated != 4 {
		t.Fatalf("wrong capacity statistics: %+v", stats)
	}

	budget, err := NewIncrementalEvaluator(parsed(t, revA), IncrementalConfig{MaxEvents: 2})
	if err != nil {
		t.Fatal(err)
	}
	first := incrementalEvent("budget-1", "", "host-a", "LedgerExport.exe", "")
	evaluateIncremental(t, budget, first)
	if duplicate := evaluateIncremental(t, budget, first); !duplicate.Duplicate {
		t.Fatalf("budget duplicate not recognized: %+v", duplicate)
	}
	if _, err := budget.Evaluate(context.Background(), incrementalEvent("budget-2", "", "host-a", "LedgerExport.exe", "")); !errors.Is(err, ErrIncrementalBudget) {
		t.Fatalf("expected evaluation budget error, got %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := budget.Evaluate(cancelled, first); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if stats := budget.Stats(); stats.Attempts != 2 || stats.Rejected != 1 || stats.Duplicates != 1 || stats.Evaluated != 1 {
		t.Fatalf("cancelled call consumed budget: %+v", stats)
	}

	diagnostics, err := NewIncrementalEvaluator(parsed(t, revB), IncrementalConfig{})
	if err != nil {
		t.Fatal(err)
	}
	missing := incrementalEvent("missing", "", "host-a", "LedgerExport.exe", "")
	evaluateIncremental(t, diagnostics, missing)
	mismatch := incrementalEvent("mismatch", "", "host-a", "LedgerExport.exe", "SheetViewer.exe")
	mismatch.Product = "linux"
	evaluateIncremental(t, diagnostics, mismatch)
	if stats := diagnostics.Stats(); stats.MissingTelemetry != 1 || stats.SourceMismatches != 1 || stats.Alerts != 0 {
		t.Fatalf("wrong telemetry diagnostics: %+v", stats)
	}
}

func TestIncrementalRejectsInvalidConfigurationAndTimestamps(t *testing.T) {
	rule := parsed(t, revA)
	for _, test := range []IncrementalConfig{
		{Revision: " "},
		{MaxSeen: -1},
		{MaxTracked: -1},
		{MaxTracked: 1, Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute}},
		{Correlation: &WindowCorrelation{Threshold: 2, Window: time.Millisecond}},
		{Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute, GroupBy: []string{"host", "host"}}},
		{Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute, GroupBy: []string{"unsupported"}}},
	} {
		if evaluator, err := NewIncrementalEvaluator(rule, test); err == nil || evaluator != nil {
			t.Fatalf("accepted invalid configuration: %+v", test)
		}
	}
	evaluator, err := NewIncrementalEvaluator(rule, IncrementalConfig{
		Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	event := incrementalEvent("bad-time", "yesterday", "host-a", "LedgerExport.exe", "")
	if _, err := evaluator.Evaluate(context.Background(), event); err == nil || !strings.Contains(err.Error(), "RFC3339") {
		t.Fatalf("accepted invalid event timestamp: %v", err)
	}
	if stats := evaluator.Stats(); stats.Attempts != 1 || stats.Evaluated != 0 || stats.Rejected != 1 {
		t.Fatalf("wrong rejected timestamp statistics: %+v", stats)
	}
}
