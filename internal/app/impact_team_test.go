package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// Two startup policies can see the same disposable journal and projection.
// A role change must invalidate the old proposal even after a role is restored.
func TestTeamImpactRequiresIndependentReview(t *testing.T) {
	p := newProjectionLab(t)
	ctx := t.Context()
	const w = serviceTestSpace
	config := filepath.Join(p.dir, "services.json")
	projectionCheck(t, os.WriteFile(config, []byte(encode(serviceConfig{Workspaces: []string{w}})), 0600))
	start := func(role, credential string) *Store {
		t.Helper()
		spaces := []string{w}
		author := matrixAccount("author", role, spaces, time.Time{})
		author["token_sha256"] = hash(hash(credential))
		policy := matrixPolicy(t, []obj{author,
			matrixAccount("owner", "admin", spaces, time.Time{}),
			matrixAccount("peer", "analyst", spaces, time.Time{}),
			matrixAccount("reviewer", "approver", spaces, time.Time{}),
		})
		s, err := Open(filepath.Join(p.dir, "service.db"), Seed{}, false)
		projectionCheck(t, err)
		t.Cleanup(func() { s.DB.Close() })
		projectionCheck(t, s.ConfigureServices(ctx, config, "team", false, policy))
		projectionCheck(t, s.EnableTeam(ctx, p.pool(t), policy))
		return s
	}
	as := func(s *Store, credential, match string) *serviceTest {
		h := s.serviceAuth.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler()))
		return &serviceTest{t, s, http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+hash(credential))
			if match != "" {
				r.Header.Set("If-Match", match)
			}
			h.ServeHTTP(out, r)
		})}
	}
	grant := func(s *Store, who, role string) {
		t.Helper()
		policy := s.teamPolicy[w]
		rows, err := team.Members(ctx, s.teamDB, "owner", w, policy)
		projectionCheck(t, err)
		i := slices.IndexFunc(rows, func(m team.Member) bool { return m.Actor == who })
		if i < 0 {
			t.Fatal("missing member", who)
		}
		_, err = team.ChangeAccess(ctx, s.teamDB, "owner", w, policy, team.AccessChange{
			Actor: who, Role: role, Revision: rows[i].Revision, Reason: "Synthetic shift rotation"})
		projectionCheck(t, err)
	}
	s := start("analyst", "author")
	owner, analyst, reviewer := as(s, "owner", ""), as(s, "author", ""), as(s, "reviewer", "")
	for _, site := range []string{"shop", "other"} {
		def := shopDefinition()
		def.ID, def.Domain = site, site+".test"
		owner.call(w, "services", def, 200, nil)
		for _, format := range []string{"nginx", "app"} {
			owner.call(w, "services/"+site+"/sources", sourceDefinition{
				ID: format, Format: format, Mode: "import", Resource: "test-app", TrustedRequestID: true}, 200, nil)
		}
	}
	end := time.Now().UTC().Truncate(5 * time.Minute).Add(-time.Minute + 123*time.Millisecond)
	owner.importSamples(w, "shop", apiMinuteRows(end.Add(-time.Minute), 8, 0, false, 1000), "app", "nginx")
	current := apiMinuteRows(end, 8, 3, true, 2000)
	owner.importSamples(w, "shop", current, "nginx", "app")
	var view serviceDetail
	analyst.call(w, "services/shop", nil, 200, &view)
	if len(view.Cases) != 1 || view.Cases[0].Rule != servicesignals.APIErrors {
		t.Fatal("expected one gateway incident")
	}
	id := view.Cases[0].ID
	path := "services/shop/cases/" + id + "/regression"
	var guide regressionGuide
	analyst.call(w, path, nil, 200, &guide)
	if !guide.Available || guide.Positive != 3 || guide.Rule != serviceAPIFilter("/api/orders") {
		t.Fatal("missing paired gateway failures")
	}
	analyst.call(w, path, obj{"snapshot": guide.Snapshot}, 200, nil)
	in := impactRequest{CaseID: id, Scope: "case", Rule: guide.Rule}
	check := func() impactCheck {
		t.Helper()
		var c impactCheck
		analyst.call(w, "rule-impact", in, 200, &c)
		if c.Stage != "checked" || c.Action != "submit" || c.Status != ruleimpact.Pass || c.Token == "" ||
			c.Author != "author" || c.Role != "analyst" || c.Service != "shop" || c.HighWater != 32 ||
			len(c.Tests) != 1 || !c.Tests[0].Pass || c.Report.CandidateMatches != 3 {
			t.Fatalf("unexpected review %s/%s/%s, limits %v", c.Stage, c.Action, c.Status, c.Report.Limitations)
		}
		return c
	}
	decide := func(node *Store, login string, c impactCheck, op string, want int) impactSummary {
		t.Helper()
		var response impactSummary
		as(node, login, c.Token).call(w, "rule-impact/"+c.ID+"/"+op, obj{"confirm": true, "input": c.Input}, want, &response)
		if want == 200 && (response.ID != c.ID || response.Author != "author" || response.CaseID != id) {
			t.Fatal("decision lost the proposal identity")
		}
		return response
	}
	submit := func(c impactCheck) impactCheck {
		t.Helper()
		pending := decide(s, "author", c, "submit", 200)
		var fetched impactCheck
		reviewer.call(w, "rule-impact/"+c.ID, nil, 200, &fetched)
		if pending.Stage != "pending" || pending.Reviewer != "" || fetched.impactSummary != pending ||
			fetched.Token != c.Token || encode(fetched.Input) != encode(in) || fetched.Report.Snapshot != c.Report.Snapshot {
			t.Fatal("reviewer did not receive the checked proposal")
		}
		return fetched
	}
	// A review records its own audit trail. The case, notifications, response
	// actions and observation filters must stay untouched until activation.
	state := func() string {
		t.Helper()
		var raw string
		projectionCheck(t, s.DB.QueryRow(`SELECT json_array(
			(SELECT data FROM incidents WHERE w=?1 AND id=?2),
			(SELECT count(*) FROM service_history WHERE w=?1),
			(SELECT count(*) FROM service_notify_outbox WHERE w=?1),
			(SELECT count(*) FROM service_actions WHERE w=?1),
			(SELECT count(*) FROM service_filters WHERE w=?1),
			(SELECT count(*) FROM service_filter_matches WHERE w=?1))`, w, id).Scan(&raw))
		return raw
	}
	before := state()
	first := check()
	decide(s, "peer", first, "submit", 403)
	decide(s, "reviewer", first, "activate", 409)
	first = submit(first)
	decide(s, "author", first, "submit", 409)
	for _, who := range []string{"author", "owner"} {
		decide(s, who, first, "activate", 403)
		decide(s, who, first, "reject", 403)
	}
	edited := first
	edited.Input.Rule = strings.Replace(guide.Rule, "5xx", "4xx", 1)
	decide(s, "reviewer", edited, "activate", 409)
	rejected := decide(s, "reviewer", first, "reject", 200)
	if rejected.Stage != "rejected" || rejected.Reviewer != "reviewer" || rejected.Decided == "" || rejected.Through != 0 {
		t.Fatal("missing rejection attribution")
	}
	decide(s, "reviewer", first, "reject", 409)
	decide(s, "reviewer", first, "activate", 409)
	if state() != before {
		t.Fatal("rejection changed operational state")
	}

	// A new credential and an approver grant still identify the original
	// author. The earlier policy must observe the database role change too.
	pending := submit(check())
	rotated := start("approver", "next")
	grant(rotated, "author", "approver")
	as(rotated, "author", "").call(w, "session", nil, 401, nil)
	analyst.call(w, "session", nil, 403, nil)
	var session struct{ Actor, Role string }
	as(rotated, "next", "").call(w, "session", nil, 200, &session)
	if session.Actor != "author" || session.Role != "approver" {
		t.Fatal("role change fixture failed")
	}
	decide(rotated, "next", pending, "activate", 403)
	decide(rotated, "next", pending, "reject", 403)
	decide(s, "reviewer", pending, "activate", 403)
	grant(s, "author", "analyst")
	decide(s, "reviewer", pending, "activate", 409)

	// The reviewer must be eligible at comparison, submission and decision.
	checked := check()
	grant(s, "reviewer", "revoked")
	decide(s, "author", checked, "submit", 403)
	grant(s, "reviewer", "approver")
	decide(s, "author", checked, "submit", 409)
	grant(s, "reviewer", "revoked")
	var inspection impactCheck
	analyst.call(w, "rule-impact", in, 200, &inspection)
	if inspection.Status != ruleimpact.Pass || inspection.Action != "inspect" || inspection.Token != "" {
		t.Fatal("comparison without an eligible reviewer issued a confirmation")
	}
	grant(s, "reviewer", "approver")
	decide(s, "author", inspection, "submit", 409)

	for _, member := range []struct{ actor, role string }{{"author", "analyst"}, {"reviewer", "approver"}} {
		pending = submit(check())
		grant(s, member.actor, "revoked")
		decide(s, "reviewer", pending, "activate", 403)
		grant(s, member.actor, member.role)
		decide(s, "reviewer", pending, "activate", 409)
		decide(s, "reviewer", pending, "reject", 409)
		var stored impactCheck
		reviewer.call(w, "rule-impact/"+pending.ID, nil, 200, &stored)
		if stored.Stage != "pending" || stored.Reviewer != "" || state() != before {
			t.Fatal("failed grant check committed a decision", member.actor)
		}
	}
	old := submit(check())
	next := check()
	decide(s, "reviewer", old, "activate", 409)
	var replaced impactCheck
	reviewer.call(w, "rule-impact/"+old.ID, nil, 200, &replaced)
	if replaced.Stage != "superseded" || replaced.Token != "" || replaced.Report.Snapshot != old.Report.Snapshot {
		t.Fatal("superseded comparison is still pending or lost its evidence")
	}
	pending = submit(next)
	stale := pending
	stale.Token = old.Token
	decide(s, "reviewer", stale, "activate", 409)
	if state() != before {
		t.Fatal("superseded check or stale confirmation changed operating state")
	}

	// Journal position determines the boundary. Include a matching row while
	// review is pending, then submit older timestamps after approval.
	during := apiMinuteRows(end.Add(-5*time.Minute), 2, 1, false, 3000)
	owner.importSamples(w, "shop", during, "nginx", "app")
	head, err := team.LiveHead(ctx, s.teamDB, w)
	projectionCheck(t, err)
	active := decide(s, "reviewer", pending, "activate", 200)
	if active.Stage != "active" || active.Reviewer != "reviewer" || active.Decided == "" ||
		active.Through != head || head != pending.HighWater+4 {
		t.Fatal("activation used the wrong reviewer or journal boundary")
	}
	decide(s, "reviewer", pending, "activate", 409)
	decide(s, "reviewer", pending, "reject", 409)
	var activations, decisions int
	projectionCheck(t, s.DB.QueryRow(`SELECT
		(SELECT count(*) FROM service_history WHERE w=?1 AND sid='shop' AND case_id=?2 AND action='filter_activated'
		 AND actor='reviewer' AND json_extract(details,'$.report')=?3 AND json_extract(details,'$.author')='author'),
		(SELECT count(*) FROM audit WHERE w=?1 AND action LIKE 'rule-impact/activate/%')`, w, id, active.ID).Scan(&activations, &decisions))
	var original serviceIncident
	analyst.call(w, "services/shop/cases/"+id, nil, 200, &original)
	if activations != 1 || decisions != 1 || original.Case == nil || encode(original.Case) != encode(view.Cases[0].Case) {
		t.Fatal("expected one attributed activation with no case changes")
	}
	monitor := func() filterSummary {
		t.Helper()
		var list []filterSummary
		analyst.call(w, "rule-impact/monitors", nil, 200, &list)
		if len(list) != 1 || list[0].Service != "shop" || list[0].Revision != active.ID || list[0].Through != head ||
			list[0].Digest != hash(guide.Rule) || list[0].Author != active.Author || list[0].Reviewer != active.Reviewer {
			t.Fatal("unexpected active filter")
		}
		return list[0]
	}
	if got := monitor(); got.Matches != 0 || len(got.Recent) != 0 {
		t.Fatal("approval backfilled historical observations")
	}
	late := apiMinuteRows(end.Add(-6*time.Minute), 2, 1, false, 4000)
	for i := range 2 {
		stats := owner.importSamples(w, "shop", late, "nginx", "app")
		for _, format := range []string{"nginx", "app"} {
			if stats[format].Accepted != 2*(1-i) || stats[format].Duplicates != 2*i {
				t.Fatal("unexpected Team duplicate receipt", format)
			}
		}
	}
	other := owner.importSamples(w, "other", late, "nginx", "app")
	page, err := team.LivePage(ctx, s.teamDB, w, head, 16)
	projectionCheck(t, err)
	got := monitor()
	if other["nginx"].Accepted != 2 || other["app"].Accepted != 2 || len(page) != 8 || got.Matches != 1 ||
		!slices.Equal(got.Recent, []string{page[0].ID}) || page[0].Position != head+1 {
		t.Fatal("expected only the first newly committed gateway failure from shop")
	}
}
