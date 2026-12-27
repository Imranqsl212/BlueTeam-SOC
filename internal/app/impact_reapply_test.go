package app

import (
	"bytes"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
)

func reopenImpactStore(t *testing.T, s *Store) *Store {
	t.Helper()
	var path string
	projectionCheck(t, s.DB.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path))
	projectionCheck(t, s.DB.Close())
	next, err := Open(path, s.Seed, false)
	projectionCheck(t, err)
	t.Cleanup(func() { next.DB.Close() })
	projectionCheck(t, next.Bootstrap(t.Context()))
	projectionCheck(t, next.ConfigureServices(t.Context(), "", "lite", false, nil))
	return next
}

func stillChecked(t *testing.T, s *Store, before impactCheck) {
	t.Helper()
	var saved impactCheck
	fileAPI(t, s, before.Workspace, "GET", "rule-impact/"+before.ID, nil, "", 200, &saved)
	if saved.Stage != "checked" || saved.Token == "" || !reflect.DeepEqual(saved, before) {
		t.Fatal("expected the original unconsumed proposal after restart")
	}
}

func TestImpactReapplyFileAfterRestart(t *testing.T) {
	s := automationStore(t)
	a, b := s.Seed.A, s.Seed.B
	path := filepath.Join(t.TempDir(), "stream.jsonl")
	_, first, second := syncRows(t)
	second = strings.Replace(second, "SheetViewer.exe", "Scheduler.exe", 1)
	late := strings.NewReplacer(`"903"`, `"904"`, "C3333333-", "D4444444-", "09:00:32.", "09:00:20.").Replace(second)
	syncWrite(t, path, strings.Join([]string{first, first, second, second, late, ""}, "\n"))
	w := syncPage(t, s, path, 1, true).Workspace
	read := func() []model.Case {
		t.Helper()
		var state struct{ Cases []model.Case }
		fileAPI(t, s, w, "GET", "state", nil, "", 200, &state)
		return state.Cases
	}
	original := read()[0]
	in := impactRequest{CaseID: original.ID, Scope: "case", Positive: original.EventIDs, Rule: b}
	old := runImpact(t, s, w, in)
	// The revisions API does not supersede the latest impact check. No line,
	// saved test or incident changes during these two switches.
	for _, rule := range []string{b, a} {
		switchPlan(t, s, w, rule, filePlan(t, s, w, rule), 200)
	}
	s = reopenImpactStore(t, s)
	stillChecked(t, s, old)
	activateImpact(t, s, w, old, 409)
	fresh := runImpact(t, s, w, in)
	if fresh.Version == old.Version || fresh.Active != a || fresh.HighWater != 1 || !reflect.DeepEqual(old.Report, fresh.Report) {
		t.Fatal("the restored rule must have a new identity at the same cursor")
	}
	// An identical input row advances only the cursor. The earlier check
	// must be rejected even though the snapshot and active version agree.
	if page := syncPage(t, s, path, 1, true); page.Summary.Duplicates != 1 || page.Through != 2 {
		t.Fatal("expected duplicate-only page")
	}
	s = reopenImpactStore(t, s)
	activateImpact(t, s, w, fresh, 409)
	next := runImpact(t, s, w, in)
	if next.Version != fresh.Version || next.Report.Snapshot != fresh.Report.Snapshot || next.HighWater != 2 {
		t.Fatal("duplicate input changed the selection or lost the new cursor")
	}
	if activateImpact(t, s, w, next, 200).Through != 2 {
		t.Fatal("wrong file boundary")
	}
	s = reopenImpactStore(t, s)
	activateImpact(t, s, w, next, 409)
	if page := syncPage(t, s, path, 1, true); page.RuleDigest != hash(b) || page.Summary.Accepted != 1 || len(read()) != 1 {
		t.Fatal("B should ignore the scheduler event")
	}
	in.Rule = a
	if activateImpact(t, s, w, runImpact(t, s, w, in), 200).Through != 3 {
		t.Fatal("wrong return boundary")
	}
	s = reopenImpactStore(t, s)
	page := syncPage(t, s, path, 2, true)
	if page.Before != 3 || page.Through != 5 || page.RuleDigest != hash(a) || page.Summary.Accepted != 1 || page.Summary.Duplicates != 1 {
		t.Fatal("return to A lost the receipt boundary")
	}
	want := map[string]bool{original.Alerts[0].EventID: true, "sysmon-" + hash("LAB-WIN-09") + "-904": true}
	for _, c := range read() {
		for _, alert := range c.Alerts {
			if alert.RuleDigest != hash(a) || !want[alert.EventID] {
				t.Fatal("replayed an event first accepted under B")
			}
			delete(want, alert.EventID)
		}
	}
	if len(want) != 0 || syncPage(t, s, path, 1, true).Committed {
		t.Fatal("expected exactly the initial and late matches")
	}
}

func TestImpactReapplyServiceAfterRestart(t *testing.T) {
	const w = serviceTestSpace
	f, end, orders := impactGatewayCase(t)
	f.call(w, routePath+"/apply", f.reviewRoutes("/api/basket").confirmation(), 200, nil)
	_, save := basketRegression(t, f, "shop", end.Add(-3*time.Minute), 4000)
	basket := save()
	a := strings.Replace(orders.Rule, "'/api/orders'", "['/api/orders', '/api/basket']", 1)
	b := strings.Replace(a, "        reader: nginx/1", "        reader: nginx/1\n        method: GET", 1)
	check := func(test Test, rule string) impactCheck {
		t.Helper()
		v := runImpact(t, f.s, w, impactRequest{CaseID: test.CaseID, Scope: "test", TestID: test.ID, Rule: rule})
		if v.Status != ruleimpact.Pass || v.Token == "" || v.Action != "monitor" || len(v.Tests) != 2 {
			t.Fatal("expected a passing site-wide proposal")
		}
		return v
	}
	restart := func() {
		t.Helper()
		f.s = reopenImpactStore(t, f.s)
		f.h = f.s.Handler("127.0.0.1", http.NotFoundHandler())
	}
	verify := func(active impactSummary, rule string, through int64, matches int) {
		t.Helper()
		var list []filterSummary
		f.call(w, "rule-impact/monitors", nil, 200, &list)
		if len(list) != 1 || list[0].Revision != active.ID || list[0].Rule != rule || list[0].Through != through ||
			list[0].Matches != matches || len(list[0].Recent) != matches {
			t.Fatal("unexpected monitor, activation boundary or match count")
		}
	}
	// A and B both cover the saved GET examples. Only A accepts a POST.
	// Each new pair has an earlier event clock and two distinct positions.
	send := func(n int, method string) {
		t.Helper()
		rows := apiMinuteRows(end.Add(-time.Duration(n+6)*time.Minute), 1, 1, false, 5000+n)
		for i := range rows {
			rows[i].Row = bytes.ReplaceAll(rows[i].Row, []byte(`"GET"`), []byte(`"`+method+`"`))
		}
		f.importSamples(w, "shop", rows, "nginx", "app")
	}
	first := activateImpact(t, f.s, w, check(orders, a), 200)
	verify(first, a, 49, 0)
	bad := runImpact(t, f.s, w, impactRequest{CaseID: orders.CaseID, Scope: "case", Rule: orders.Rule})
	if bad.Status != ruleimpact.Regression || bad.Token != "" {
		t.Fatal("dropping the basket route should block the replacement")
	}
	activateImpact(t, f.s, w, bad, 409)
	restart()
	activateImpact(t, f.s, w, bad, 409)
	verify(first, a, 49, 0)
	old := check(basket, b)
	change := check(orders, b)
	send(1, "POST")
	// Interrupt the last write after installing the replacement and saving
	// the decision. The trigger belongs only to this temporary connection.
	_, err := f.s.DB.Exec(`CREATE TEMP TRIGGER interrupt_activation BEFORE INSERT ON audit
		WHEN NEW.action GLOB 'rule-impact/activate/*' BEGIN SELECT RAISE(ABORT,'interrupted activation'); END`)
	projectionCheck(t, err)
	activateImpact(t, f.s, w, change, 400)
	restart()
	stillChecked(t, f.s, change)
	verify(first, a, 49, 1)
	second := activateImpact(t, f.s, w, change, 200)
	if change.HighWater != 49 || second.Through != 51 {
		t.Fatal("activation used the check position instead of the commit position")
	}
	restart()
	activateImpact(t, f.s, w, change, 409)
	verify(second, b, 51, 0)
	send(1, "POST")
	send(2, "POST")
	send(3, "GET")
	verify(second, b, 51, 1)
	back := activateImpact(t, f.s, w, check(orders, a), 200)
	restart()
	verify(back, a, 55, 0)
	// This proposal belongs to a different incident. It is unused and
	// still latest for that case, with identical text and frozen evidence.
	stillChecked(t, f.s, old)
	activateImpact(t, f.s, w, old, 409)
	fresh := check(basket, b)
	if old.Version != first.ID || fresh.Version != back.ID || old.Active != fresh.Active || old.CaseVersion != fresh.CaseVersion ||
		old.TestDigest != fresh.TestDigest || !reflect.DeepEqual(old.Report, fresh.Report) {
		t.Fatal("expected a new active identity with the same comparison")
	}
	send(2, "POST")
	send(3, "GET")
	verify(back, a, 55, 0)
	send(4, "POST")
	restart()
	send(4, "POST")
	verify(back, a, 55, 1)
	var positions string
	var activations, audits int
	projectionCheck(t, f.s.DB.QueryRow(`SELECT
		(SELECT group_concat(position,',') FROM (SELECT position FROM service_filter_matches WHERE w=?1 ORDER BY position)),
		(SELECT count(*) FROM service_history WHERE w=?1 AND action='filter_activated'),
		(SELECT count(*) FROM audit WHERE w=?1 AND action GLOB 'rule-impact/activate/*')`, w).
		Scan(&positions, &activations, &audits))
	if positions != "50,54,56" || activations != 3 || audits != 3 {
		t.Fatal("expected one decision per activation and only first deliveries under the applicable rule")
	}
}

func TestImpactReapplyAfterCreatorGrantRemoved(t *testing.T) {
	s := automationStore(t)
	path := filepath.Join(t.TempDir(), "stream.jsonl")
	_, first, _ := syncRows(t)
	syncWrite(t, path, first+"\n")
	stream := syncPage(t, s, path, 1, true).Workspace
	// Both startup policies recognize the same synthetic Lite administrator.
	// The second one retains access to both workspaces without creation rights.
	asOwner := func(spaces ...string) *serviceTest {
		t.Helper()
		policy := matrixPolicy(t, []obj{matrixAccount("owner", "admin", spaces, time.Time{})})
		projectionCheck(t, s.ConfigureServices(t.Context(), "", "lite", false, policy))
		h := policy.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler()))
		return &serviceTest{t, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+hash("owner"))
			h.ServeHTTP(w, r)
		})}
	}
	owner := asOwner("*")
	var pending []impactCheck
	for _, w := range []string{Demo, stream} {
		var state struct{ Cases []model.Case }
		owner.call(w, "state", nil, 200, &state)
		positive, action := []string{"e06"}, "copy"
		if w == stream {
			positive, action = state.Cases[0].EventIDs, "stream"
		}
		var c impactCheck
		owner.call(w, "rule-impact", impactRequest{CaseID: state.Cases[0].ID, Scope: "case", Positive: positive, Rule: s.Seed.B}, 200, &c)
		if c.Author != "owner" || c.Role != "admin" || c.Action != action || c.Token == "" {
			t.Fatal("expected a confirmable proposal while the author can create workspaces")
		}
		pending = append(pending, c)
	}
	s = reopenImpactStore(t, s)
	scoped := asOwner(Demo, stream)
	for _, c := range pending {
		decision := &serviceTest{t, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("If-Match", c.Token)
			scoped.h.ServeHTTP(w, r)
		})}
		decision.call(c.Workspace, "rule-impact/"+c.ID+"/activate", obj{"confirm": true, "input": c.Input}, 403, nil)
		var now impactCheck
		scoped.call(c.Workspace, "rule-impact", c.Input, 200, &now)
		if now.Author != c.Author || now.Role != c.Role || now.Status != ruleimpact.Pass || now.Action != "inspect" ||
			now.Token != "" || now.Version != c.Version || !reflect.DeepEqual(now.Report, c.Report) {
			t.Fatal("without creation rights the same comparison should be available only for inspection")
		}
	}
	var spaces, switches int
	projectionCheck(t, s.DB.QueryRow(`SELECT (SELECT count(*) FROM spaces),
		(SELECT count(*) FROM history WHERE case_id='@file-rule')`).Scan(&spaces, &switches))
	if spaces != 2 || switches != 0 {
		t.Fatal("lost creation rights but changed the stream or created a copy")
	}
}
