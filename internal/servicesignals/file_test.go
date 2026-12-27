package servicesignals

import (
	"reflect"
	"slices"
	"testing"

	"bluesoc/internal/model"
)

func fileFact(second int, source, label, result string) model.Event {
	e := fact(second, "file_check", source, map[string]any{
		"reader": "linux/1", "resource": "edge", "file_label": label, "integrity": result,
	})
	e.ID += "-" + label + "-" + result
	return e
}

func TestFileReviewScopeOrderAndRecovery(t *testing.T) {
	changed := fileFact(1, "node", "release", "different")
	missing := fileFact(1, "node", "release", "unavailable")
	match := fileFact(1, "node", "release", "match")
	for _, test := range []struct {
		want   model.Event
		events []model.Event
		active bool
	}{
		{missing, []model.Event{missing, match}, true},
		{changed, []model.Event{missing, changed, match}, true},
		{changed, []model.Event{changed, fact(2, "heartbeat", "node", map[string]any{})}, true},
		{fileFact(4, "node", "release", "match"), []model.Event{changed, fileFact(4, "node", "release", "match"), fileFact(3, "node", "release", "unavailable")}, false},
	} {
		a := Evaluate(scope, test.events)
		slices.Reverse(test.events)
		if !reflect.DeepEqual(a, Evaluate(scope, test.events)) || len(a) != 1 {
			t.Fatal("ambiguous file result", a)
		}
		f := a[0]
		if f.Rule != FileReview || f.Subject != "node/release" || f.Trigger != test.want.ID ||
			f.Route != "" || f.Severity != "medium" || f.Active != test.active || !f.Conclusive || !slices.Equal(f.Evidence, []string{test.want.ID}) {
			t.Fatal("unexpected file assessment", f)
		}
	}
	other := fileFact(4, "node", "release", "match")
	other.Workspace = "svc-neighbor"
	if findings := Evaluate(scope, []model.Event{changed, other, fileFact(2, "node", "backup", "different"),
		fileFact(3, "peer", "release", "different")}); len(findings) != 3 || !findings[0].Active || !findings[1].Active || !findings[2].Active {
		t.Fatal("crossed file, source or workspace scope", findings)
	}
}

func TestFileReviewNeedsAnExplicitComparison(t *testing.T) {
	for _, alter := range []func(*model.Event){
		func(e *model.Event) { delete(e.Attrs, "reader") },
		func(e *model.Event) { e.Attrs["reader"] = "app/1" },
		func(e *model.Event) { e.Attrs["file_label"] = "path/to/file" },
		func(e *model.Event) { e.Attrs["integrity"] = "unknown" },
		func(e *model.Event) { e.Attrs["resource"] = "" },
		func(e *model.Event) { e.Kind = "file_integrity_change" },
		func(e *model.Event) { e.TS = "missing" },
	} {
		e := fileFact(1, "node", "release", "different")
		alter(&e)
		if fs := Evaluate(scope, []model.Event{e}); len(fs) != 0 {
			t.Fatal("unsupported file result was evaluated")
		}
	}
}
