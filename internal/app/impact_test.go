package app

import (
	"context"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
)

func impactDemo(t *testing.T, s *Store) (impactRequest, Test) {
	t.Helper()
	var state struct{ Cases []model.Case }
	fileAPI(t, s, Demo, "GET", "state", nil, "", 200, &state)
	id := state.Cases[0].ID
	var preview Preview
	fileAPI(t, s, Demo, "POST", "preview", obj{"rule": s.Seed.B, "case_id": id}, "", 200, &preview)
	var saved Test
	fileAPI(t, s, Demo, "POST", "tests", Test{CaseID: id, Rule: s.Seed.B, Snapshot: preview.Candidate.Snapshot, Positive: []string{"e06"}, Negative: []string{"e03", "e04"}}, "", 200, &saved)
	return impactRequest{CaseID: id, Rule: s.Seed.B, Scope: "case"}, saved
}

func runImpact(t *testing.T, s *Store, w string, in impactRequest) impactCheck {
	t.Helper()
	var v impactCheck
	fileAPI(t, s, w, "POST", "rule-impact", in, "", 200, &v)
	if v.Workspace != w || v.CaseID != in.CaseID || v.Status == "" || v.Report.Status != v.Status || len(v.Report.Snapshot) != 64 ||
		v.Report.CandidateDigest != hash(in.Rule) || v.Report.BaseDigest != hash(v.Active) || len(v.ID) != 24 || v.Checked == "" || v.Expires == "" || v.Report.Engine == "" || v.Report.Mapping == "" {
		t.Fatal("incomplete check identity")
	}
	return v
}

func activateImpact(t *testing.T, s *Store, w string, v impactCheck, want int) impactSummary {
	t.Helper()
	var out impactSummary
	fileAPI(t, s, w, "POST", "rule-impact/"+v.ID+"/activate", obj{"confirm": true, "input": v.Input}, v.Token, want, &out)
	return out
}

func TestImpactLabeledChecksRestartAndIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.db")
	s := snapshotFixture(t, path)
	input, saved := impactDemo(t, s)
	initial := func() string {
		var state string
		if err := s.DB.QueryRow(`SELECT json_array(a,b,(SELECT group_concat(data) FROM incidents WHERE w=?1),(SELECT count(*) FROM events WHERE w=?1),(SELECT count(*) FROM spaces),(SELECT count(*) FROM runs WHERE w=?1),(SELECT count(*) FROM revisions WHERE w=?1)) FROM spaces WHERE w=?1`, Demo).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := initial()
	b := runImpact(t, s, Demo, input)
	if b.Status != ruleimpact.Pass || b.Action != "copy" || b.Report.BaseMatches != 3 || b.Report.CandidateMatches != 1 || !slices.Equal(b.Report.Removed, []string{"e03", "e04"}) || !slices.Equal(b.Report.Retained, []string{"e06"}) || len(b.Tests) != 1 || !b.Tests[0].Pass || b.Report.Snapshot != saved.Snapshot {
		t.Fatal("unexpected B", b.Report, b.Tests)
	}
	c := input
	c.Rule = strings.Replace(input.Rule, "SheetViewer", "GridReader", 1)
	bad := runImpact(t, s, Demo, c)
	if bad.Status != ruleimpact.Regression || len(bad.Tests) != 1 || bad.Tests[0].Pass || !slices.Equal(bad.Report.Missed, []string{"e06"}) || bad.Token != "" || len(bad.Report.Changes) != 3 || !strings.Contains(bad.Report.Changes[2].Reason, "ParentImage") {
		t.Fatal("negative control", bad.Report)
	}
	activateImpact(t, s, Demo, bad, 409)
	activateImpact(t, s, Demo, b, 409)
	if initial() != before {
		t.Fatal("preview or failed confirmation changed operating state")
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s = snapshotFixture(t, path)
	var stored impactCheck
	fileAPI(t, s, Demo, "GET", "rule-impact/"+bad.ID, nil, "", 200, &stored)
	if !reflect.DeepEqual(bad, stored) {
		t.Fatal("persisted check changed")
	}
	again := runImpact(t, s, Demo, c)
	if !reflect.DeepEqual(again.Report, bad.Report) {
		t.Fatal("same snapshot produced a different answer")
	}
	narrowed := input
	narrowed.Scope = "history"
	narrowed.From = "2026-03-10T09:00:21Z"
	partial := runImpact(t, s, Demo, narrowed)
	if partial.Status != ruleimpact.InsufficientData || !slices.Contains(partial.Report.Limitations, "expectations_outside_range") {
		t.Fatal(partial.Report)
	}
	activateImpact(t, s, Demo, partial, 409)
	input.Scope, input.TestID = "test", saved.ID
	fixed := runImpact(t, s, Demo, input)
	if fixed.Token == "" || !reflect.DeepEqual(fixed.Report, b.Report) {
		t.Fatal("restored rule lost its examples")
	}
	changed := fixed
	changed.Input.Rule = c.Rule
	activateImpact(t, s, Demo, changed, 409)
	changed = fixed
	changed.Input.Negative = []string{"e07"}
	activateImpact(t, s, Demo, changed, 409)
	changed = fixed
	changed.Token = ""
	activateImpact(t, s, Demo, changed, 409)
	if initial() != before {
		t.Fatal("stale request changed original")
	}
	activated := activateImpact(t, s, Demo, fixed, 200)
	if activated.Destination == "" || activated.Destination == Demo || activated.Stage != "active" {
		t.Fatal(activated)
	}
	activateImpact(t, s, Demo, fixed, 409)
	fileAPI(t, s, activated.Destination, "GET", "rule-impact/"+fixed.ID, nil, "", 404, nil)
	var src, dst string
	if err := s.DB.QueryRow("SELECT a FROM spaces WHERE w=?", Demo).Scan(&src); err != nil || src != s.Seed.A {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT a FROM spaces WHERE w=?", activated.Destination).Scan(&dst); err != nil || dst != s.Seed.B {
		t.Fatal(err)
	}
}

func TestImpactSavedExpectationsVetoEveryPath(t *testing.T) {
	s := automationStore(t)
	in, saved := impactDemo(t, s)
	passed := runImpact(t, s, Demo, in)
	plan := filePlan(t, s, Demo, in.Rule)
	more := saved
	more.Negative = append(slices.Clone(saved.Negative), "e07")
	fileAPI(t, s, Demo, "POST", "tests", more, "", 200, nil)
	activateImpact(t, s, Demo, passed, 409)
	fileAPI(t, s, Demo, "POST", "revisions", obj{"rule": in.Rule, "activate": true, "snapshot": plan.Snapshot}, plan.Digest, 409, nil)
	for _, bad := range []string{strings.Replace(in.Rule, "SheetViewer", "Another", 1), strings.Replace(s.Seed.A, "title:", "title: Broad", 1)} {
		copy := filePlan(t, s, Demo, bad)
		fileAPI(t, s, Demo, "POST", "revisions", obj{"rule": bad, "activate": true, "snapshot": copy.Snapshot}, copy.Digest, 409, nil)
		draft := in
		draft.Rule = bad
		current := runImpact(t, s, Demo, draft)
		if current.Status != ruleimpact.Regression || len(current.Tests) != 2 || len(current.Report.Missed)+len(current.Report.Unexpected) == 0 {
			t.Fatal("a saved test was bypassed")
		}
	}
}

func TestImpactFileProtectsMarkedEvent(t *testing.T) {
	dir := t.TempDir()
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	path := filepath.Join(dir, "stream.jsonl")
	_, child, _ := syncRows(t)
	first := strings.Replace(child, "SheetViewer.exe", "Scheduler.exe", 1)
	syncWrite(t, path, first+"\n")
	w := syncPage(t, s, path, 1, true).Workspace
	var state struct{ Cases []model.Case }
	fileAPI(t, s, w, "GET", "state", nil, "", 200, &state)
	c := state.Cases[0]
	var before Preview
	fileAPI(t, s, w, "POST", "preview", obj{"case_id": c.ID, "rule": s.Seed.A}, "", 200, &before)
	plan := filePlan(t, s, w, s.Seed.B)
	fileAPI(t, s, w, "POST", "tests", Test{CaseID: c.ID, Rule: s.Seed.A, Positive: c.EventIDs, Snapshot: before.Base.Snapshot}, "", 200, nil)
	switchPlan(t, s, w, s.Seed.B, plan, 409)
	switchPlan(t, s, w, s.Seed.B, filePlan(t, s, w, s.Seed.B), 409)
	in := impactRequest{CaseID: c.ID, Rule: s.Seed.B, Scope: "history"}
	veto := runImpact(t, s, w, in)
	if veto.Status != ruleimpact.Regression || !slices.Equal(veto.Report.Missed, c.EventIDs) {
		t.Fatal(veto.Report)
	}
	in.Rule = strings.Replace(s.Seed.B, "SheetViewer", "Scheduler", 1)
	ok := runImpact(t, s, w, in)
	if ok.Action != "stream" || ok.HighWater != 1 {
		t.Fatal(ok.Status, ok.Action, ok.Report.Limitations)
	}
	if got := activateImpact(t, s, w, ok, 200); got.Through != 1 {
		t.Fatal("wrong input boundary")
	}
	var past Preview
	fileAPI(t, s, w, "POST", "preview", obj{"case_id": c.ID, "rule": in.Rule}, "", 200, &past)
	if past.Base.Digest != hash(s.Seed.A) {
		t.Fatal("evidence rewritten")
	}
	in.Rule = s.Seed.A
	rollback := runImpact(t, s, w, in)
	if rollback.Active != ok.Input.Rule || rollback.Version == ok.Version {
		t.Fatal("compared against historical, not current revision")
	}
	activateImpact(t, s, w, rollback, 200)
	activateImpact(t, s, w, ok, 409)
}

func TestImpactServiceFilterStartsAfterCommittedPosition(t *testing.T) {
	f, end, saved := impactGatewayCase(t)
	const w = serviceTestSpace
	before := func() string {
		var raw string
		if err := f.s.DB.QueryRow(`SELECT json_array((SELECT position FROM service_spaces WHERE w=?1),(SELECT count(*) FROM service_history WHERE w=?1),(SELECT count(*) FROM service_notify_outbox WHERE w=?1),(SELECT group_concat(data) FROM incidents WHERE w=?1),(SELECT count(*) FROM service_filter_matches WHERE w=?1))`, w).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	initial := before()
	in := impactRequest{CaseID: saved.CaseID, Rule: saved.Rule, Scope: "history"}
	bad := in
	bad.Rule = strings.Replace(in.Rule, "5xx", "4xx", 1)
	wrong := runImpact(t, f.s, w, bad)
	if wrong.Token != "" || wrong.Status != ruleimpact.Regression || !slices.Equal(wrong.Report.Missed, saved.Positive) {
		t.Fatal(wrong.Report)
	}
	activateImpact(t, f.s, w, wrong, 409)
	good := runImpact(t, f.s, w, in)
	if good.Action != "monitor" || good.Service != "shop" || good.HighWater != 33 || good.Report.Total != 33 || good.Report.BaseMatches != 16 || good.Report.CandidateMatches != 3 || len(good.Report.Buckets) == 0 || good.Report.Buckets[0].Service != "shop" {
		t.Fatal(good.Action, good.Report)
	}
	if initial != before() {
		t.Fatal("check changed a case, delivery or stored observation")
	}
	applied := activateImpact(t, f.s, w, good, 200)
	if applied.Through != 33 {
		t.Fatal(applied)
	}
	read := func() filterSummary {
		var list []filterSummary
		f.call(w, "rule-impact/monitors", nil, 200, &list)
		if len(list) != 1 || list[0].Revision != good.ID || list[0].Digest != hash(in.Rule) {
			t.Fatal(list)
		}
		return list[0]
	}
	if read().Matches != 0 {
		t.Fatal("backfill occurred")
	}
	late := apiMinuteRows(end.Add(-2*time.Minute), 2, 1, false, 9000)
	for range 2 {
		f.importSamples(w, "shop", late, "nginx", "app")
	}
	now := read()
	if now.Matches != 1 || len(now.Recent) != 1 {
		t.Fatal("duplicate, successful or app request counted", now.Matches)
	}
	var n int
	if err := f.s.DB.QueryRow("SELECT position FROM service_filter_matches WHERE w=? AND id=?", w, now.Recent[0]).Scan(&n); err != nil || n <= 33 {
		t.Fatal(n, err)
	}
	other := shopDefinition()
	other.ID, other.Domain = "other", "other.test"
	f.call(w, "services", other, 200, nil)
	f.call(w, "services/other/sources", sourceDefinition{ID: "nginx", Format: "nginx", Mode: "import", Resource: "test-app", TrustedRequestID: true}, 200, nil)
	f.importSamples(w, "other", late, "nginx")
	if read().Matches != 1 {
		t.Fatal("a second service leaked into this filter")
	}
}

func TestImpactIncompleteAndCancelledNeverPass(t *testing.T) {
	s := automationStore(t)
	in, _ := impactDemo(t, s)
	in.Scope = "history"
	for _, draft := range []string{strings.Replace(in.Rule, "endswith", "anything", 1), strings.Replace(in.Rule, "process_creation", "not_known", 1)} {
		unsupported := in
		unsupported.Rule = draft
		fileAPI(t, s, Demo, "POST", "rule-impact", unsupported, "", 400, nil)
	}
	if !s.impactSlot.TryLock() {
		t.Fatal("release analysis slot on error")
	}
	fileAPI(t, s, Demo, "POST", "rule-impact", in, "", 429, nil)
	s.impactSlot.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := inferenceRequest(ctx, s.Handler("127.0.0.1", http.NotFoundHandler()), Demo, http.MethodPost, "rule-impact", "", in)
	if rec.Code != 408 {
		t.Fatal(rec.Code)
	}
	var list []impactSummary
	fileAPI(t, s, Demo, "GET", "rule-impact", nil, "", 200, &list)
	if len(list) != 0 {
		t.Fatal("canceled or failed job persisted")
	}
	in.From = "2031-01-01T00:00:00Z"
	empty := runImpact(t, s, Demo, in)
	if empty.Status != ruleimpact.InsufficientData || empty.Report.Total != 0 || empty.Token != "" {
		t.Fatal("no data was a pass")
	}
	in.From = ""
	if _, err := s.DB.Exec("INSERT INTO history VALUES(?,'@impact-gap',?,'{}')", Demo, now()); err != nil {
		t.Fatal(err)
	}
	partial := runImpact(t, s, Demo, in)
	if !slices.Contains(partial.Report.Limitations, "source_gap") || partial.Status != ruleimpact.InsufficientData {
		t.Fatal("gap was hidden")
	}
	// Actual source gaps remain visible after a clean batch. The original
	// frozen case is still available for a separate, explicitly scoped check.
	in.Scope = "case"
	for i := 0; i < impactKeep; i++ {
		if v := runImpact(t, s, Demo, in); v.Status != ruleimpact.Pass {
			t.Fatal("case copy changed")
		}
	}
	fileAPI(t, s, Demo, "GET", "rule-impact", nil, "", 200, &list)
	if len(list) != impactKeep {
		t.Fatal("unbounded history")
	}
	var n int
	if err := s.DB.QueryRow("SELECT count(*) FROM history WHERE w=? AND case_id GLOB '@impact:*'", Demo).Scan(&n); err != nil || n != impactKeep {
		t.Fatal(err, n)
	}
	fileAPI(t, s, Demo, "GET", "rule-impact/"+empty.ID, nil, "", 404, nil)
}
