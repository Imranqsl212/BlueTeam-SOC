package servicesignals

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

func readiness(at int, id, outcome string) model.Event {
	fields := map[string]any{"reader": "availability/1", "resource": "application", "outcome": outcome, "latency_ms": 8}
	switch outcome {
	case "identity", "up":
		fields["status"] = 200
	case "http":
		fields["status"] = 503
	}
	return fact(at, "availability", id, fields)
}

func TestReadinessRequiresDistinctRecentFailures(t *testing.T) {
	timeout := readiness(10, "agent", "timeout")
	failed := readiness(40, "agent", "http")
	success := readiness(70, "agent", "up")
	changed := readiness(40, "agent", "connection")
	changed.Attrs["resource"] = "other"
	foreign := readiness(40, "agent", "http")
	foreign.Workspace = "svc-west"
	for _, ev := range [][]model.Event{
		{failed}, {timeout, timeout}, {timeout, foreign}, {timeout, changed},
		{timeout, readiness(101, "agent", "timeout")}, {timeout, readiness(40, "other", "http")},
		{timeout, readiness(30, "agent", "up"), failed},
		{timeout, readiness(40, "agent", "invalid")},
	} {
		if got := Evaluate(scope, ev); len(got) != 0 {
			t.Fatal("unproven episode", got)
		}
	}
	for _, at := range []int{40, 100} {
		next := readiness(at, "agent", "identity")
		ev := []model.Event{timeout, next, next}
		got := Evaluate(scope, ev)
		slices.Reverse(ev)
		if len(got) != 1 || !reflect.DeepEqual(got, Evaluate(scope, ev)) {
			t.Fatal(got)
		}
		f := got[0]
		if !f.Active || !f.Conclusive || f.Rule != Availability || f.Trigger != next.ID ||
			!slices.Equal(f.Evidence, []string{timeout.ID, next.ID}) || f.Count != 2 || f.Severity != "medium" || f.Route != "" {
			t.Fatal(f)
		}
	}
	recovered := Evaluate(scope, []model.Event{failed, success, timeout, failed})
	if len(recovered) != 1 || recovered[0].Active || !recovered[0].Conclusive || recovered[0].Trigger != success.ID ||
		!strings.Contains(recovered[0].Reason, "Public availability is unknown") {
		t.Fatal(recovered)
	}
	later := readiness(80, "agent", "connection")
	if fs := Evaluate(scope, []model.Event{failed, success, timeout, later}); len(fs) != 0 {
		t.Fatal("one new failure", fs)
	}
	ambiguous := readiness(40, "agent", "up")
	ambiguous.ID = "another-check"
	if got := Evaluate(scope, []model.Event{timeout, failed, ambiguous}); len(got) != 0 {
		t.Fatal("ambiguous attempt", got)
	}
}
