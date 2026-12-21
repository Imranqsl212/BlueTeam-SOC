package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/model"
)

// Guarded Lite handler only. This exercises the exported routes and their
// role checks against synthetic training data in a disposable database.
func TestIncidentDecisionRevisionAndPortableRecovery(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "cases.db")
	s := snapshotFixture(t, db)
	tokens := map[string]string{}
	var accounts []obj
	for _, role := range []string{"admin", "analyst", "viewer", "approver"} {
		tokens[role] = hash(uid())
		scope := Demo
		if role == "admin" {
			scope = "*"
		}
		accounts = append(accounts, obj{"role": role, "id": "test-" + role, "token_sha256": hash(tokens[role]), "workspaces": []string{scope}})
	}
	policyFile := filepath.Join(dir, "access.json")
	if err := os.WriteFile(policyFile, []byte(encode(accounts)), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(policyFile)
	if err != nil {
		t.Fatal(err)
	}
	call := func(role, w, method, path string, body any, match string, status int, result any) {
		t.Helper()
		h := policy.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler()))
		req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1/api/v1/"+path, strings.NewReader(encode(body)))
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workspace", w)
		req.Header.Set("Authorization", "Bearer "+tokens[role])
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s %s returned %d, expected %d", role, method, path, res.Code, status)
		}
		if result != nil {
			if err := decode(res.Body.String(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	type state struct {
		Cases   []model.Case
		Count   int
		Minutes int
		Active  string `json:"active_digest"`
		Tests   []Test
	}
	read := func(w string) state {
		t.Helper()
		var v state
		call("admin", w, "GET", "state", nil, "", 200, &v)
		if v.Count != 8 || len(v.Cases) != 1 {
			t.Fatal("unexpected evidence or case count", v.Count, len(v.Cases))
		}
		return v
	}
	initial := read(Demo)
	c := initial.Cases[0]
	path := "cases/" + c.ID
	edit := obj{"version": c.Version, "owner": "training-review", "note": "local-only-marker", "disposition": "investigating"}
	for _, role := range []string{"viewer", "approver"} {
		call(role, Demo, "PATCH", path, edit, "", 403, nil)
	}
	call("analyst", Demo, "PATCH", path, edit, "", 200, &c)
	call("analyst", Demo, "PATCH", path, edit, "", 409, nil)
	if c.Owner != "training-review" || c.Version != 2 || !slices.Equal(c.Notes, []string{"local-only-marker"}) {
		t.Fatal("assignment or note lost")
	}
	call("analyst", Demo, "PATCH", path, obj{"version": c.Version, "disposition": "unsupported"}, "", 400, nil)
	call("analyst", Demo, "PATCH", path, obj{"version": c.Version, "disposition": "benign", "note": "approved routine job"}, "", 200, &c)
	if c.Version != 3 || c.Disposition != "benign" || len(c.Notes) != 2 {
		t.Fatal("benign decision missing")
	}
	var handoff struct {
		Case     model.Case
		Timeline []struct{ ID, Hash string }
		History  []struct {
			Decision struct{ Owner, Disposition, Note string }
		}
		Rule string `json:"rule_sha256"`
	}
	for _, role := range []string{"viewer", "analyst", "approver"} {
		call(role, Demo, "GET", path+"/handoff", nil, "", 403, nil)
		call(role, Demo, "POST", "bundles/preview", obj{}, "", 403, nil)
	}
	call("admin", Demo, "GET", path+"/handoff", nil, "", 200, &handoff)
	if !reflect.DeepEqual(c, handoff.Case) || len(handoff.History) != 2 || handoff.History[0].Decision.Owner != c.Owner ||
		handoff.History[1].Decision.Disposition != "benign" || handoff.Rule != initial.Active || len(handoff.Timeline) != 8 {
		t.Fatal("inconsistent handoff")
	}
	for _, item := range handoff.Timeline {
		var detail struct {
			Event model.Event
			Raw   string
		}
		call("viewer", Demo, "GET", "events/detail?id="+item.ID, nil, "", 200, &detail)
		if detail.Event.ID != item.ID || hash(detail.Raw) != item.Hash || detail.Event.Hash != item.Hash {
			t.Fatal("handoff, normalized event and raw bytes disagree")
		}
	}
	var p Preview
	call("analyst", Demo, "POST", "preview", obj{"case_id": c.ID, "rule": s.Seed.B}, "", 200, &p)
	var frozen Test
	call("analyst", Demo, "POST", "tests", obj{"case_id": c.ID, "rule": s.Seed.B, "snapshot": p.Candidate.Snapshot, "positive": p.Retained, "negative": p.Removed}, "", 200, &frozen)
	var packet struct{ Data string }
	call("admin", Demo, "POST", "bundles/preview", obj{"id": frozen.ID}, "", 200, &packet)
	for _, private := range []string{c.Owner, c.Notes[0], c.Notes[1], c.Host, c.User, c.Source, c.ID, Demo, "reports.example.invalid"} {
		if private == "" || strings.Contains(packet.Data, private) {
			t.Fatal("portable case did not redact private field")
		}
	}
	var inspect struct {
		Count              int
		Positive, Negative []string
	}
	call("admin", Demo, "POST", "bundles/inspect", obj{"data": packet.Data}, "", 200, &inspect)
	// The portable format preserves synthetic exercise IDs, timestamps and the
	// executable basenames needed to replay these process rules.
	if inspect.Count != 8 || !slices.Equal(inspect.Positive, []string{"e06"}) || !slices.Equal(inspect.Negative, []string{"e03", "e04"}) {
		t.Fatal("unexpected portable labels")
	}
	tampered := strings.Replace(packet.Data, "LedgerExport.exe", "Different.exe", 1)
	if tampered == packet.Data {
		t.Fatal("missing expected executable basename")
	}
	call("admin", Demo, "POST", "bundles/open", obj{"data": tampered}, "", 400, nil)
	var opened struct {
		Workspace string
		Test      Test
		Matches   []string
	}
	call("admin", Demo, "POST", "bundles/open", obj{"data": packet.Data}, "", 200, &opened)
	if !strings.HasPrefix(opened.Workspace, "review-") || !slices.Equal(opened.Matches, inspect.Positive) || !slices.Equal(opened.Test.Negative, inspect.Negative) {
		t.Fatal("case did not reproduce its frozen labels")
	}
	call("analyst", opened.Workspace, "GET", "state", nil, "", 403, nil)
	// Activation and rollback are new Lite copies. The prior workspace,
	// case decisions, tests and event bytes must remain accessible.
	promote := func(w, text string, minutes int) string {
		t.Helper()
		var preview struct{ Snapshot, Digest, Workspace string }
		request := obj{"rule": text, "minutes": minutes}
		call("admin", w, "POST", "revisions", request, "", 200, &preview)
		request["activate"] = true
		request["snapshot"] = preview.Snapshot
		call("admin", w, "POST", "revisions", request, preview.Digest, 200, &preview)
		if preview.Workspace == "" || preview.Workspace == w || preview.Digest != hash(text) {
			t.Fatal("promotion failed")
		}
		return preview.Workspace
	}
	b := promote(Demo, s.Seed.B, 1)
	a := promote(b, s.Seed.A, 5)
	if a == Demo {
		t.Fatal("rollback overwrote the original")
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s = snapshotFixture(t, db)
	original, revised, restored := read(Demo), read(b), read(a)
	if !reflect.DeepEqual(c, original.Cases[0]) || !reflect.DeepEqual(original.Tests, []Test{frozen}) ||
		revised.Minutes != 1 || revised.Active != hash(s.Seed.B) || len(revised.Cases[0].Alerts) != 1 || revised.Cases[0].Alerts[0].EventID != "e06" ||
		restored.Minutes != 5 || restored.Active != initial.Active || len(restored.Cases[0].Alerts) != 3 {
		t.Fatal("rollback or restart changed previous state")
	}
	for _, w := range []string{Demo, b, a} {
		var page struct{ Events []model.Event }
		call("admin", w, "GET", "events?rule="+c.Alerts[0].RuleID, nil, "", 200, &page)
		ids := []string{"e03", "e04", "e06"}
		if w == b {
			ids = []string{"e06"}
		}
		if len(page.Events) != len(ids) {
			t.Fatal("rule search used a preview or the wrong workspace")
		}
		for i, id := range ids {
			if page.Events[i].ID != id || page.Events[i].Workspace != w {
				t.Fatal("search result escaped revision copy")
			}
		}
	}
	var run Result
	route := "tests/" + opened.Test.ID + "/run"
	call("admin", Demo, "POST", route, obj{}, "", 404, nil)
	call("admin", opened.Workspace, "POST", route, obj{}, "", 200, &run)
	if !run.Pass || !slices.Equal(run.Matches, inspect.Positive) || len(run.Unexpected)+len(run.Missed) != 0 {
		t.Fatal("reopened portable regression did not pass")
	}
	t.Log("guarded Lite: two durable edits, stale 409, 8 raw SHA-256 verified, 3 role denials for handoff and portable export, A/B/A trigger counts 3/1/3, portable test passed after restart")
}
