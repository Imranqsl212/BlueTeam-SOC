package app

import (
	"net/http"
	"testing"
	"time"
)

// The one-site installer provisions a workspace-scoped Lite administrator.
// No creator grant is needed for saving a test or evaluating an existing service.
func TestImpactLiteOwnerConfirmsOnlyOwnServiceCheck(t *testing.T) {
	f, _, _, issue := apiTestCaseAt(t, 8, 3, time.Now().UTC().Truncate(time.Minute).Add(-time.Minute))
	const w = serviceTestSpace
	spaces := []string{w}
	f.s.serviceAuth = matrixPolicy(t, []obj{
		matrixAccount("owner", "admin", spaces, time.Time{}),
		matrixAccount("peer", "admin", spaces, time.Time{}),
		matrixAccount("offsite", "admin", []string{"svc-elsewhere"}, time.Time{}),
		matrixAccount("reader", "viewer", spaces, time.Time{}),
		matrixAccount("operator", "analyst", spaces, time.Time{}),
	})
	h := f.s.serviceAuth.Wrap(f.h)
	as := func(name, token string) *serviceTest {
		return &serviceTest{t, f.s, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+hash(name))
			if token != "" {
				r.Header.Set("If-Match", token)
			}
			h.ServeHTTP(rw, r)
		})}
	}
	path := "services/shop/cases/" + issue.CaseID + "/regression"
	for _, name := range []string{"reader", "offsite"} {
		as(name, "").call(w, path, nil, 403, nil)
		as(name, "").call(w, path, obj{}, 403, nil)
	}
	owner := as("owner", "")
	var g regressionGuide
	owner.call(w, path, nil, 200, &g)
	if !g.Available || g.Positive != 3 {
		t.Fatal("unavailable one-site example")
	}
	owner.call(w, path, obj{"snapshot": g.Snapshot}, 200, nil)
	input := impactRequest{CaseID: issue.CaseID, Rule: g.Rule, Scope: "history"}
	var report impactCheck
	as("operator", "").call(w, "rule-impact", input, 200, &report)
	if report.Action != "inspect" || report.Token != "" {
		t.Fatal("unreviewed Lite analyst can apply a filter")
	}
	owner.call(w, "rule-impact", input, 200, &report)
	if report.Action != "monitor" || report.Token == "" || report.Author != "owner" || report.Role != "admin" {
		t.Fatal("missing one-site confirmation", report.Action, report.Report.Limitations)
	}
	decision := "rule-impact/" + report.ID + "/activate"
	confirm := obj{"confirm": true, "input": input}
	for _, name := range []string{"reader", "offsite", "peer", "operator"} {
		as(name, report.Token).call(w, decision, confirm, 403, nil)
	}
	as("owner", report.Token).call(w, decision, confirm, 200, nil)
	as("owner", report.Token).call(w, decision, confirm, 409, nil)
	var list []filterSummary
	owner.call(w, "rule-impact/monitors", nil, 200, &list)
	if len(list) != 1 || list[0].Matches != 0 || list[0].Author != "owner" || list[0].Reviewer != "owner" {
		t.Fatal("incorrect Lite decision boundary")
	}
}
