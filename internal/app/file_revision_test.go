package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

func fileAPI(t *testing.T, s *Store, w, method, path string, data any, match string, status int, v any) {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1/api/v1/"+path, strings.NewReader(encode(data)))
	r.Header.Set("Origin", "http://127.0.0.1")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Workspace", w)
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	res := httptest.NewRecorder()
	s.Handler("127.0.0.1", http.NotFoundHandler()).ServeHTTP(res, r)
	if res.Code != status {
		t.Fatalf("%s returned %d, want %d: %.240s", path, res.Code, status, res.Body.String())
	}
	if v != nil && decode(res.Body.String(), v) != nil {
		t.Fatal("invalid response")
	}
}

type filePreview struct {
	Snapshot, Digest, Workspace string
	StreamSnapshot              string `json:"stream_snapshot"`
	Through                     int    `json:"through"`
}

func filePlan(t *testing.T, s *Store, w, rule string) filePreview {
	t.Helper()
	var v filePreview
	fileAPI(t, s, w, "POST", "revisions", obj{"rule": rule}, "", 200, &v)
	return v
}
func switchPlan(t *testing.T, s *Store, w, rule string, v filePreview, status int) {
	t.Helper()
	var got filePreview
	fileAPI(t, s, w, "POST", "revisions", obj{"rule": rule, "stream": true, "activate": true, "snapshot": v.StreamSnapshot}, v.Digest, status, &got)
	if status == 200 && (got.Workspace != w || got.Through != v.Through || got.Digest != hash(rule)) {
		t.Fatal("wrong stream or cursor", got)
	}
}

func TestFileRuleBoundary(t *testing.T) {
	dir := t.TempDir()
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	path := filepath.Join(dir, "synthetic.jsonl")
	_, child, third := syncRows(t)
	syncWrite(t, path, child+"\n"+child+"\n"+third+"\n")
	w := syncPage(t, s, path, 1, true).Workspace
	b := s.Seed.B
	plan := filePlan(t, s, w, b)
	// A duplicate-only page changes the cursor without changing the event snapshot.
	if r := syncPage(t, s, path, 1, true); r.Summary.Duplicates != 1 {
		t.Fatal(r)
	}
	switchPlan(t, s, w, b, plan, 409)
	plan = filePlan(t, s, w, b)
	if plan.Through != 2 {
		t.Fatal("wrong boundary")
	}
	fileAPI(t, s, w, "POST", "revisions", obj{"rule": b, "activate": true, "stream": true, "snapshot": plan.Snapshot}, plan.Digest, 409, nil)
	fileAPI(t, s, w, "POST", "revisions", obj{"rule": b, "activate": true, "stream": true, "snapshot": plan.StreamSnapshot}, "", 400, nil)
	switchPlan(t, s, Demo, b, plan, 400)
	if _, err := s.DB.Exec("CREATE TRIGGER fail_boundary BEFORE INSERT ON history WHEN NEW.case_id='@file-rule' BEGIN SELECT RAISE(ABORT,'test rollback'); END"); err != nil {
		t.Fatal(err)
	}
	switchPlan(t, s, w, b, plan, 400)
	var active string
	if err := s.DB.QueryRow("SELECT a FROM spaces WHERE w=?", w).Scan(&active); err != nil || active != s.Seed.A {
		t.Fatal("activation failed to roll back", err)
	}
	if _, err := s.DB.Exec("DROP TRIGGER fail_boundary"); err != nil {
		t.Fatal(err)
	}
	switchPlan(t, s, w, b, plan, 200)
	switchPlan(t, s, w, s.Seed.A, filePlan(t, s, w, s.Seed.A), 200)
	switchPlan(t, s, w, b, plan, 409)
}

func TestFileRuleSwitch(t *testing.T) {
	dir := t.TempDir()
	db, path := filepath.Join(dir, "stream.db"), filepath.Join(dir, "events.jsonl")
	s := snapshotFixture(t, db)
	a, b := s.Seed.A, s.Seed.B
	_, child, third := syncRows(t)
	scheduler := func(row string) string { return strings.Replace(row, "SheetViewer.exe", "Scheduler.exe", 1) }
	fourth := strings.NewReplacer(`"902"`, `"904"`, "B2222222-", "D4444444-", "09:00:31.", "09:00:33.").Replace(child)
	fifth := strings.NewReplacer(`"902"`, `"905"`, "B2222222-", "E5555555-", "09:00:31.", "09:00:34.").Replace(child)
	// All four records share a host, user and five-minute bucket. Only 904 matches B.
	input := scheduler(child) + "\n" + scheduler(third) + "\n" + scheduler(third) + "\n" + fourth + "\n" + scheduler(fifth) + "\n"
	syncWrite(t, path, input)
	first := syncPage(t, s, path, 1, true)
	w := first.Workspace
	other, err := s.SyncFile(t.Context(), path, "sysmon", "source-13", 1, true)
	if err != nil || other.Workspace == w || other.Summary.Accepted != 1 {
		t.Fatal(other, err)
	}
	type state struct {
		Count  int
		Cases  []model.Case
		Active string `json:"active_digest"`
	}
	read := func(workspace, rule string, count, ncases int) []model.Case {
		t.Helper()
		var got state
		fileAPI(t, s, workspace, "GET", "state", nil, "", 200, &got)
		if got.Count != count || got.Active != hash(rule) || len(got.Cases) != ncases {
			t.Fatalf("unexpected stream state %+v", got)
		}
		return got.Cases
	}
	stored := read(w, a, 1, 1)[0]
	route := "cases/" + stored.ID
	fileAPI(t, s, w, "PATCH", route, obj{"version": stored.Version, "note": "Preserve this decision"}, "", 200, &stored)
	if !reflect.DeepEqual(stored.Notes, []string{"Preserve this decision"}) || len(stored.Alerts) != 1 || !strings.HasSuffix(stored.Alerts[0].EventID, "-902") {
		t.Fatal(stored)
	}
	preview := func() Preview {
		t.Helper()
		var p Preview
		fileAPI(t, s, w, "POST", "preview", obj{"case_id": stored.ID, "rule": b}, "", 200, &p)
		if p.Base.Digest != hash(a) || p.Candidate.Digest != hash(b) || !reflect.DeepEqual(p.Removed, stored.EventIDs) {
			t.Fatal("old case used a different baseline", p)
		}
		return p
	}
	before := preview()
	// A normal promotion is an isolated experiment and must leave the cursor on A.
	plan := filePlan(t, s, w, b)
	var copyPlan filePreview
	fileAPI(t, s, w, "POST", "revisions", obj{"rule": b, "activate": true, "snapshot": plan.Snapshot}, plan.Digest, 200, &copyPlan)
	if copyPlan.Workspace == "" || copyPlan.Workspace == w {
		t.Fatal("missing experiment copy")
	}
	read(copyPlan.Workspace, b, 1, 0)
	read(w, a, 1, 1)
	switchPlan(t, s, w, b, plan, 200)
	// Freeze this historical expectation after switching. Saving it before
	// promotion now vetoes B, covered in TestImpactFileProtectsMarkedEvent.
	var saved Test
	fileAPI(t, s, w, "POST", "tests", obj{"case_id": stored.ID, "rule": a, "snapshot": before.Base.Snapshot, "positive": stored.EventIDs}, "", 200, &saved)
	bundle := func() string {
		t.Helper()
		var packet struct{ Data string }
		fileAPI(t, s, w, "POST", "bundles/preview", obj{"id": saved.ID}, "", 200, &packet)
		if packet.Data == "" {
			t.Fatal("missing frozen bundle")
		}
		return packet.Data
	}
	original := bundle()
	checkOld := func() {
		t.Helper()
		var h struct {
			Case model.Case
			Rule string `json:"rule_sha256"`
		}
		fileAPI(t, s, w, "GET", route+"/handoff", nil, "", 200, &h)
		if h.Rule != hash(a) || !reflect.DeepEqual(stored, h.Case) || preview().Base.Snapshot != before.Base.Snapshot || bundle() != original {
			t.Fatal("old evidence, decision or rule changed", h)
		}
	}
	next := func(line, accepted, duplicates int) {
		t.Helper()
		r := syncPage(t, s, path, 1, true)
		if r.Workspace != w || !r.Committed || r.Before != line-1 || r.Through != line || r.Summary.Accepted != accepted || r.Summary.Duplicates != duplicates {
			t.Fatal("lost or repeated stream page", r)
		}
	}
	next(2, 1, 0)
	next(3, 0, 1)
	read(w, b, 2, 1)
	checkOld()
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s = snapshotFixture(t, db)
	read(w, b, 2, 1)
	next(4, 1, 0)
	checkOld()
	verifyAlerts := func(cs []model.Case, want map[string]string) {
		t.Helper()
		got := map[string]string{}
		for _, c := range cs {
			if len(c.Alerts) != 1 || c.Start != stored.Start {
				t.Fatal("mixed revisions in one case", c)
			}
			alert := c.Alerts[0]
			record, ok := strings.CutPrefix(alert.EventID, "sysmon-"+hash("LAB-WIN-09")+"-")
			if !ok {
				t.Fatal("unexpected source ID", alert.EventID)
			}
			got[record] = alert.RuleDigest
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("alert revisions %v, want %v", got, want)
		}
	}
	verifyAlerts(read(w, b, 3, 2), map[string]string{"902": hash(a), "904": hash(b)})
	// The other alias processes the same scheduler record under A.
	peer, err := s.SyncFile(t.Context(), path, "sysmon", "source-13", 1, true)
	if err != nil || peer.Workspace != other.Workspace || peer.Before != 1 || peer.Summary.Accepted != 1 {
		t.Fatal(peer, err)
	}
	if len(read(other.Workspace, a, 2, 1)[0].Alerts) != 2 {
		t.Fatal("foreign alias switched")
	}
	switchPlan(t, s, w, a, filePlan(t, s, w, a), 200)
	next(5, 1, 0)
	verifyAlerts(read(w, a, 4, 3), map[string]string{"902": hash(a), "904": hash(b), "905": hash(a)})
	checkOld()
	read(copyPlan.Workspace, b, 1, 0)
	if retry := syncPage(t, s, path, 1, true); retry.Committed || retry.Through != 5 || retry.Before != 5 {
		t.Fatal("redelivered committed page", retry)
	}
}

// A running file reader and the local UI each hold their own connection.
// Keep the reader open through A -> B -> A. Replay one row from the previous
// rule on each new page. The event clock may run behind the receipt boundary.
func TestFileRuleFollow(t *testing.T) {
	dir := t.TempDir()
	path, db := filepath.Join(dir, "stream.jsonl"), filepath.Join(dir, "follow.db")
	ui := snapshotFixture(t, db)
	reader, err := Open(db, ui.Seed, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.DB.Close()
	_, child, third := syncRows(t)
	late := strings.Replace(third, "09:00:32.", "09:00:20.", 1)
	fourth := strings.NewReplacer(`"902"`, `"904"`, "B2222222-", "D4444444-", "09:00:31.", "09:00:33.", "SheetViewer.exe", "Scheduler.exe").Replace(child)
	input := child + "\n"
	syncWrite(t, path, input)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var w string
	var pages int
	var before []model.Case
	read := func(n int, rule string) []model.Case {
		t.Helper()
		var state struct {
			Cases  []model.Case
			Count  int
			Active string `json:"active_digest"`
		}
		fileAPI(t, ui, w, "GET", "state", nil, "", 200, &state)
		if state.Count != n || len(state.Cases) != n || state.Active != hash(rule) {
			t.Fatal("unexpected running stream state", state)
		}
		return state.Cases
	}
	err = reader.FollowFile(ctx, path, "sysmon", "following", 2, 100*time.Millisecond, func(progress SyncFollowStatus) {
		page := progress.Report
		if !page.Committed {
			return
		}
		pages++
		switch pages {
		case 1:
			if page.RuleDigest != hash(ui.Seed.A) {
				t.Fatal("first page digest mismatch")
			}
			w = page.Workspace
			first := read(1, ui.Seed.A)[0]
			fileAPI(t, ui, w, "PATCH", "cases/"+first.ID, obj{"version": first.Version, "note": "Preserve this live decision"}, "", 200, nil)
			switchPlan(t, ui, w, ui.Seed.B, filePlan(t, ui, w, ui.Seed.B), 200)
			input += child + "\n" + late + "\n"
			syncWrite(t, path, input)
		case 2:
			if page.RuleDigest != hash(ui.Seed.B) {
				t.Fatal("switched page digest mismatch")
			}
			if page.Workspace != w || page.Before != 1 || page.Through != 3 || page.Summary.Accepted != 1 || page.Summary.Duplicates != 1 {
				t.Fatal(page)
			}
			before = read(2, ui.Seed.B)
			switchPlan(t, ui, w, ui.Seed.A, filePlan(t, ui, w, ui.Seed.A), 200)
			input += late + "\n" + fourth + "\n"
			syncWrite(t, path, input)
		case 3:
			if page.RuleDigest != hash(ui.Seed.A) || page.Workspace != w || page.Before != 3 || page.Through != 5 || page.Summary.Accepted != 1 || page.Summary.Duplicates != 1 {
				t.Fatal("return to A changed the receipt boundary", page)
			}
			cancel()
		default:
			t.Fatal("unexpected page")
		}
	})
	if !errors.Is(err, context.Canceled) || pages != 3 {
		t.Fatal(err, pages)
	}
	current := read(3, ui.Seed.A)
	byID := make(map[string]model.Case)
	want := map[string]string{"902": hash(ui.Seed.A), "903": hash(ui.Seed.B), "904": hash(ui.Seed.A)}
	for _, c := range current {
		if len(c.EventIDs) != 1 || len(c.Alerts) != 1 {
			t.Fatal(c)
		}
		byID[c.ID] = c
		record, ok := strings.CutPrefix(c.EventIDs[0], "sysmon-"+hash("LAB-WIN-09")+"-")
		if !ok || c.Alerts[0].EventID != c.EventIDs[0] {
			t.Fatal("unexpected evidence ID", c.EventIDs)
		}
		if digest, ok := want[record]; !ok || c.Alerts[0].RuleDigest != digest {
			t.Fatal("event time or replay overrode the receipt boundary", c)
		}
		delete(want, record)
		if record == "902" && !reflect.DeepEqual(c.Notes, []string{"Preserve this live decision"}) {
			t.Fatal("decision missing after return to A")
		}
	}
	for _, old := range before {
		if !reflect.DeepEqual(byID[old.ID], old) {
			t.Fatal("switch changed an earlier case", old.ID)
		}
	}
}

func TestLegacyFileCaseKeepsItsRule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old-source.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "old-case.db"))
	_, child, _ := syncRows(t)
	syncWrite(t, path, child+"\n")
	w := syncPage(t, s, path, 1, true).Workspace
	// Existing v3 stores persisted just the local revision label A.
	if _, err := s.DB.Exec("UPDATE incidents SET data=json_remove(data,'$.alerts[0].rule_digest') WHERE w=?", w); err != nil {
		t.Fatal(err)
	}
	var id, initial string
	if err := s.DB.QueryRow("SELECT id,data FROM incidents WHERE w=?", w).Scan(&id, &initial); err != nil {
		t.Fatal(err)
	}
	switchPlan(t, s, w, s.Seed.B, filePlan(t, s, w, s.Seed.B), 200)
	var p Preview
	fileAPI(t, s, w, "POST", "preview", obj{"case_id": id, "rule": s.Seed.B}, "", 200, &p)
	if p.BaseRule != s.Seed.A || p.Base.Digest != hash(s.Seed.A) {
		t.Fatal("original active revision unavailable")
	}
	var after string
	if err := s.DB.QueryRow("SELECT data FROM incidents WHERE w=?", w).Scan(&after); err != nil || initial != after {
		t.Fatal("legacy case rewritten", err)
	}
}
