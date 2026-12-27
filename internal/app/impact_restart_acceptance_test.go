package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
)

// A static replay copies the whole workspace, even if the reviewer selected
// only part of its history. A failed final write must leave neither a copy
// nor a decision behind. The confirmed replay and the review keep distinct
// evidence digests across restarts.
func TestImpactRestartBoundedReviewAndFullReplay(t *testing.T) {
	s := automationStore(t)
	in, saved := impactDemo(t, s)
	type state struct {
		Rule       string `json:"rule_a"`
		Count      int
		Cases      []model.Case
		Tests      []Test
		Workspaces []string
	}
	read := func(workspace string) state {
		t.Helper()
		var v state
		fileAPI(t, s, workspace, "GET", "state", nil, "", 200, &v)
		return v
	}
	before := read(Demo)
	in.Scope = "history"
	full := runImpact(t, s, Demo, in)
	if full.Report.Total != 8 || full.Report.Snapshot != saved.Snapshot {
		t.Fatal("expected all eight demo events in the frozen test")
	}
	in.From, in.To = "2026-03-10T09:00:10Z", "2026-03-10T09:00:40Z"
	first := runImpact(t, s, Demo, in)
	if first.Status != ruleimpact.Pass || first.Action != "copy" || first.Report.Total != 4 ||
		first.Report.Snapshot == full.Report.Snapshot || !slices.Equal(first.Report.Retained, saved.Positive) ||
		!slices.Equal(first.Report.Removed, saved.Negative) || len(first.Tests) != 1 || first.Tests[0].Snapshot != saved.Snapshot {
		t.Fatal("expected a four-event window and an independent frozen test")
	}
	broken := in
	broken.Rule = strings.Replace(in.Rule, "SheetViewer", "GridReader", 1)
	bad := runImpact(t, s, Demo, broken)
	if bad.Status != ruleimpact.Regression || bad.Report.Snapshot != first.Report.Snapshot || !slices.Equal(bad.Report.Missed, saved.Positive) {
		t.Fatal("the changed parent should miss the required event in the same window")
	}
	activateImpact(t, s, Demo, bad, 409)
	s = reopenImpactStore(t, s)
	activateImpact(t, s, Demo, first, 409)
	fixed := runImpact(t, s, Demo, in)
	if !reflect.DeepEqual(fixed.Report, first.Report) || !reflect.DeepEqual(fixed.Tests, first.Tests) || fixed.TestDigest != first.TestDigest {
		t.Fatal("restoring B after restart changed the comparison")
	}

	// Abort after the destination, its cases and the decision have been
	// written, but before their transaction commits. Closing drops the trigger.
	_, err := s.DB.Exec(`CREATE TEMP TRIGGER interrupt_copy BEFORE INSERT ON audit
		WHEN NEW.action GLOB 'rule-impact/activate/*' BEGIN SELECT RAISE(ABORT,'interrupted copy'); END`)
	projectionCheck(t, err)
	activateImpact(t, s, Demo, fixed, 400)
	s = reopenImpactStore(t, s)
	stillChecked(t, s, fixed)
	if !reflect.DeepEqual(before, read(Demo)) {
		t.Fatal("failed replay left a workspace or changed the source")
	}
	active := activateImpact(t, s, Demo, fixed, 200)
	s = reopenImpactStore(t, s)
	activateImpact(t, s, Demo, fixed, 409)
	if active.Stage != "active" || active.Destination == "" || active.Destination == Demo {
		t.Fatal("missing replay destination")
	}
	before.Workspaces = append(before.Workspaces, active.Destination)
	if !reflect.DeepEqual(before, read(Demo)) {
		t.Fatal("expected one new workspace and unchanged original evidence and tests")
	}
	copy := read(active.Destination)
	if copy.Rule != in.Rule || copy.Count != 8 || len(copy.Cases) != 1 ||
		len(copy.Cases[0].Alerts) != 1 || copy.Cases[0].Alerts[0].EventID != "e06" {
		t.Fatal("the replay should read all events under B and alert only on e06")
	}
	var digest string
	projectionCheck(t, s.DB.QueryRow("SELECT json_extract(data,'$.snapshot') FROM history WHERE w=? AND case_id=''", active.Destination).Scan(&digest))
	if digest != full.Report.Snapshot {
		t.Fatal("replay provenance must identify the complete source")
	}
	var history []impactSummary
	fileAPI(t, s, Demo, "GET", "rule-impact", nil, "", 200, &history)
	if len(history) != 4 || history[0] != active || history[1] != bad.impactSummary ||
		history[2].ID != first.ID || history[2].Stage != "superseded" {
		t.Fatal("decision history lost the blocked or superseded review")
	}
	var archived impactCheck
	fileAPI(t, s, Demo, "GET", "rule-impact/"+fixed.ID, nil, "", 200, &archived)
	if archived.impactSummary != active || !reflect.DeepEqual(archived.Input, in) ||
		!reflect.DeepEqual(archived.Report, first.Report) || !reflect.DeepEqual(archived.Tests, first.Tests) {
		t.Fatal("the decision must retain the checked window and frozen expectations")
	}
}
