package app

import (
	"bytes"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/servicesignals"
)

// Save separately so a review can be opened after the incident arrives
// but before its expectations become part of the site's regression set.
func basketRegression(t *testing.T, f *serviceTest, site string, at time.Time, offset int) (string, func() Test) {
	t.Helper()
	const w = serviceTestSpace
	rows := apiMinuteRows(at, 8, 3, false, offset)
	for i := range rows {
		rows[i].Row = bytes.ReplaceAll(rows[i].Row, []byte("/api/orders"), []byte("/api/basket"))
		// One paired 404 provides a control absent from the orders incident.
		if i/2 == 3 {
			rows[i].Row = bytes.ReplaceAll(rows[i].Row, []byte(`"status":200`), []byte(`"status":404`))
		}
	}
	f.importSamples(w, site, rows, "nginx", "app")
	var view serviceDetail
	f.call(w, "services/"+site, nil, 200, &view)
	for _, incident := range view.Cases {
		if incident.Rule != servicesignals.APIErrors || incident.Route != "/api/basket" {
			continue
		}
		path := "services/" + site + "/cases/" + incident.ID + "/regression"
		var guide regressionGuide
		f.call(w, path, nil, 200, &guide)
		if !guide.Available || guide.Positive != 3 || guide.Negative != 13 {
			t.Fatal("expected a complete basket case with three failed gateway requests")
		}
		return incident.ID, func() Test {
			t.Helper()
			var saved struct{ Test Test }
			f.call(w, path, obj{"snapshot": guide.Snapshot}, 200, &saved)
			return saved.Test
		}
	}
	t.Fatal("missing basket case")
	return "", nil
}

func TestImpactGatewayRoutesShareOneMonitorPerSite(t *testing.T) {
	const w = serviceTestSpace
	f, end, orders := impactGatewayCase(t)
	gateway, err := detect.Parse(serviceAPIRuleA)
	projectionCheck(t, err)
	f.call(w, routePath+"/apply", f.reviewRoutes("/api/basket").confirmation(), 200, nil)
	other := shopDefinition()
	other.ID, other.Domain = "beta", "beta.test"
	other.Routes = append(other.Routes, "/api/basket")
	f.call(w, "services", other, 200, nil)
	for _, format := range []string{"nginx", "app"} {
		f.call(w, "services/beta/sources", sourceDefinition{
			ID: format, Mode: "import", Format: format, Resource: "test-app", TrustedRequestID: true,
		}, 200, nil)
	}
	_, saveBeta := basketRegression(t, f, other.ID, end, 3000)
	beta := saveBeta()
	betaCheck := runImpact(t, f.s, w, impactRequest{CaseID: beta.CaseID, Scope: "history", Rule: beta.Rule})
	if betaCheck.RuleID != gateway.ID || betaCheck.Report.Total != 16 || len(betaCheck.Tests) != 1 || betaCheck.Tests[0].ID != beta.ID {
		t.Fatal("the other site inherited orders evidence")
	}
	activateImpact(t, f.s, w, betaCheck, 200)
	selected := impactRequest{CaseID: orders.CaseID, Scope: "test", TestID: orders.ID, Rule: orders.Rule}
	first := runImpact(t, f.s, w, selected)
	if first.RuleID != gateway.ID || first.Active != serviceAPIRuleA || first.Report.BaseMatches != 16 || len(first.Tests) != 1 || first.Tests[0].ID != orders.ID {
		t.Fatal("orders inherited the other site's active rule or saved test")
	}
	activateImpact(t, f.s, w, first, 200)

	basketID, save := basketRegression(t, f, "shop", end.Add(-3*time.Minute), 4000)
	both := strings.Replace(orders.Rule, "'/api/orders'", "['/api/orders', '/api/basket']", 1)
	// A successful test for a different case is a regression guard. It
	// cannot by itself authorize deployment for this unmarked case.
	local := impactRequest{CaseID: basketID, Scope: "case", Rule: both}
	unmarked := runImpact(t, f.s, w, local)
	if unmarked.Status != ruleimpact.Pass || unmarked.Report.CandidateMatches != 3 || len(unmarked.Report.Added) != 3 || len(unmarked.Positive) != 0 ||
		len(unmarked.Tests) != 1 || unmarked.Tests[0].ID != orders.ID || !unmarked.Tests[0].Pass {
		t.Fatal("expected only the independent orders check to have labels")
	}
	if unmarked.RequiredHere || unmarked.Action != "inspect" || unmarked.Token != "" {
		t.Fatal("another case's positive examples authorized a new monitor")
	}
	activateImpact(t, f.s, w, unmarked, 409)

	// In history both routes are visible. Only an explicit positive from
	// this case can stand in for a saved test of this case.
	window := local
	window.Scope = "history"
	window.Positive = orders.Positive[:1]
	foreign := runImpact(t, f.s, w, window)
	if foreign.Status != ruleimpact.Pass || foreign.Report.Total != 49 || len(foreign.Positive) != 1 ||
		foreign.RequiredHere || foreign.Action != "inspect" || foreign.Token != "" {
		t.Fatal("an explicit positive belonging only to orders authorized the basket case")
	}
	activateImpact(t, f.s, w, foreign, 409)
	window.Positive = []string{orders.Positive[0], unmarked.Report.Added[0]}
	explicit := runImpact(t, f.s, w, window)
	if !explicit.RequiredHere || explicit.Action != "monitor" || explicit.Token == "" ||
		explicit.Report.Snapshot != foreign.Report.Snapshot {
		t.Fatal("a required event from this case did not unlock the same history")
	}

	var preview Preview
	f.call(w, "preview", obj{"case_id": orders.CaseID, "rule": both}, 200, &preview)
	selected.Rule = both
	prior := runImpact(t, f.s, w, selected)
	if preview.BaseRule != serviceAPIRuleA || len(preview.Base.Matches) != 16 || preview.Base.Snapshot != prior.Report.Snapshot ||
		prior.Token == "" || prior.Active != orders.Rule || prior.Version != first.ID || prior.Report.BaseMatches != 3 {
		t.Fatal("case preview and current monitor lost their respective baselines")
	}
	basket := save()
	activateImpact(t, f.s, w, prior, 409)
	marked := runImpact(t, f.s, w, local)
	if !marked.RequiredHere || marked.Action != "monitor" || marked.Token == "" || !slices.Equal(marked.Positive, basket.Positive) ||
		marked.TestDigest == unmarked.TestDigest || marked.Report.Snapshot != unmarked.Report.Snapshot {
		t.Fatal("saving local expectations did not unlock the same candidate and evidence")
	}

	// Both drafts keep all three orders failures. Only the additional
	// frozen test can reveal missing basket failures or the unapproved 404.
	for _, miss := range []bool{true, false} {
		selected.Rule = strings.Replace(orders.Rule, "        reader: nginx/1", "        reader: nginx/1\n        method: GET", 1)
		if !miss {
			selected.Rule = strings.Replace(both, "5xx", "['5xx', '4xx']", 1)
		}
		failed := runImpact(t, f.s, w, selected)
		if failed.Status != ruleimpact.Regression || failed.Token != "" || failed.Action != "inspect" ||
			failed.Report.Snapshot != orders.Snapshot || failed.Report.BaseDigest == failed.Report.CandidateDigest ||
			!slices.Equal(failed.Report.Retained, orders.Positive) || len(failed.Tests) != 2 {
			t.Fatal("the selected test hid a failure in a different route")
		}
		seen := map[string]bool{}
		for _, result := range failed.Tests {
			if seen[result.ID] {
				t.Fatal("duplicate saved test result")
			}
			seen[result.ID] = true
			switch result.ID {
			case orders.ID:
				if !result.Pass || result.Status != ruleimpact.Pass || result.CaseID != orders.CaseID ||
					result.Route != "/api/orders" || result.Required != 3 || result.Excluded != 30 ||
					result.Snapshot != orders.Snapshot || result.BaseDigest != hash(orders.Rule) ||
					len(result.Changes)+len(result.Limitations) != 0 {
					t.Fatal("unexpected regression in orders")
				}
			case basket.ID:
				checkBasketFailures(t, f, basket, result, miss)
			default:
				t.Fatal("unexpected test from another site")
			}
		}
		var reopened impactCheck
		f.call(w, "rule-impact/"+failed.ID, nil, 200, &reopened)
		if reopened.RuleID != gateway.ID || !reopened.RequiredHere || encode(reopened.Tests) != encode(failed.Tests) {
			t.Fatal("saved test verdicts or explanations changed when reopened")
		}
		activateImpact(t, f.s, w, failed, 409)
	}

	selected.Rule, selected.Scope, selected.TestID = both, "history", ""
	fixed := runImpact(t, f.s, w, selected)
	if fixed.Active != orders.Rule || fixed.Version != first.ID || fixed.Report.Total != 49 ||
		!slices.Equal(fixed.Report.Added, basket.Positive) || !slices.Equal(fixed.Report.Retained, orders.Positive) ||
		len(fixed.Report.Removed) != 0 || len(fixed.Tests) != 2 || !fixed.Tests[0].Pass || !fixed.Tests[1].Pass {
		t.Fatal("combined draft should add precisely three basket failures")
	}
	activateImpact(t, f.s, w, fixed, 200)
	activateImpact(t, f.s, w, marked, 409)
	selected.Rule = orders.Rule
	narrow := runImpact(t, f.s, w, selected)
	if narrow.Active != both || narrow.Version != fixed.ID || narrow.Status != ruleimpact.Regression ||
		!slices.Equal(narrow.Report.Removed, basket.Positive) || narrow.Report.Snapshot != fixed.Report.Snapshot {
		t.Fatal("replacement failed to preserve or protect the second route")
	}
	activateImpact(t, f.s, w, narrow, 409)
	var active []filterSummary
	f.call(w, "rule-impact/monitors", nil, 200, &active)
	if len(active) != 2 || !slices.ContainsFunc(active, func(m filterSummary) bool {
		return m.RuleID == gateway.ID && m.Service == "shop" && m.Revision == fixed.ID
	}) ||
		!slices.ContainsFunc(active, func(m filterSummary) bool {
			return m.RuleID == gateway.ID && m.Service == other.ID && m.Revision == betaCheck.ID
		}) {
		t.Fatal("expected independent monitors, one per site")
	}
}

func TestImpactFrozenMixedRoutesShareDetailBudget(t *testing.T) {
	row := func(id, route string, status int) model.Event {
		return model.Event{ID: id, Workspace: serviceTestSpace, Source: "service-journal", Host: "shop",
			TS: "2026-03-10T10:00:00Z", Product: "bluesoc-service", Kind: "http_request",
			Attrs: map[string]any{"reader": "nginx/1", "route": route, "status": status}}
	}
	ev := []model.Event{row("a", "/api/orders", 502), row("b", "/api/basket", 502), row("c", "/api/orders", 200)}
	saved := Test{Rule: serviceAPIRuleA, Positive: []string{"a", "b"}}
	r, err := ruleimpact.Compare(t.Context(), ruleimpact.Input{
		Workspace: serviceTestSpace, Base: saved.Rule, Candidate: serviceAPIFilter("/api/orders"), Events: ev, Positive: saved.Positive,
	})
	if err != nil || r.Status != ruleimpact.Regression || len(r.Changes) != 2 || !slices.Equal(r.Missed, []string{"b"}) {
		t.Fatal("expected two losses with just one required event")
	}
	left := impactTestDetails
	one := frozenImpact(saved, ev, "shop", r, &left)
	if one.Route != "" || left >= impactTestDetails || len(one.Changes) != 1 || one.Changes[0].ID != "b" {
		t.Fatal("mixed positive routes received a single label or an unrelated change")
	}
	// Enough room for exactly one violation, short by one byte for two.
	left = 2*(impactTestDetails-left) - 1
	first := frozenImpact(saved, ev, "shop", r, &left)
	second := frozenImpact(saved, ev, "shop", r, &left)
	if first.Status != ruleimpact.Regression || len(first.Missed) != 1 || len(first.Changes) != 1 ||
		second.Status != ruleimpact.InsufficientData || second.Pass || !slices.Contains(second.Limitations, "test_detail_limit") ||
		len(second.Missed)+len(second.Unexpected)+len(second.Changes) != 0 || left >= 0 {
		t.Fatal("shared budget split a violation from its explanation or hid an incomplete test")
	}
}

func checkBasketFailures(t *testing.T, f *serviceTest, basket Test, result impactTest, miss bool) {
	t.Helper()
	if result.Pass || result.Status != ruleimpact.Regression || result.CaseID != basket.CaseID ||
		result.Route != "/api/basket" || result.Required != 3 || result.Excluded != 13 ||
		result.Snapshot != basket.Snapshot || result.BaseDigest != hash(basket.Rule) || len(result.Limitations) != 0 {
		t.Fatal("missing identity or coverage of the additional frozen test")
	}
	if miss && (!slices.Equal(result.Missed, basket.Positive) || len(result.Unexpected) != 0) ||
		!miss && (len(result.Missed) != 0 || len(result.Unexpected) != 1 || !slices.Contains(basket.Negative, result.Unexpected[0])) {
		t.Fatal("wrong frozen basket verdict")
	}
	ids := slices.Concat(result.Missed, result.Unexpected)
	if len(result.Changes) != len(ids) {
		t.Fatal("expected exactly one explanation per violation")
	}
	for i, change := range result.Changes {
		field, kind, conditions := "route", "removed", change.After
		status := 502
		if !miss {
			field, kind, conditions = "http_status_class", "added", change.Before
			status = 404
		}
		if change.ID != ids[i] || change.Kind != kind || !strings.Contains(change.Reason, field) ||
			!slices.ContainsFunc(conditions, func(p ruleimpact.Condition) bool { return p.Field == field && p.State == "fail" }) {
			t.Fatal("wrong predicate explanation for an event outside the selected evidence")
		}
		var detail struct {
			Event struct {
				Host  string
				Attrs struct {
					Reader, Route string
					Status        int
				}
			}
		}
		f.call(serviceTestSpace, "events/detail?id="+url.QueryEscape(change.ID), nil, 200, &detail)
		e := detail.Event
		if e.Host != "shop" || e.Attrs.Reader != "nginx/1" || e.Attrs.Route != "/api/basket" || e.Attrs.Status != status {
			t.Fatal("additional test linked to the wrong evidence")
		}
	}
}
