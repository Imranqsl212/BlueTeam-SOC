package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
)

const shopReport = "services/shop/report"

func TestServiceReportOwnerAndCaseAreScopedAndRedacted(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	const w = serviceTestSpace
	f.call(w, "services/shop/notifications/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	issue := f.incidentTraining()
	updated := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+issue.ID, "", obj{"version": issue.Case.Version,
		"owner": "synthetic-private-assignee", "note": "synthetic-private-comment", "disposition": "investigating"})
	if updated.Code != 200 {
		t.Fatal(updated.Code)
	}
	var summary serviceReport
	raw := f.call(w, shopReport+"?minutes=15", nil, 200, &summary)
	if summary.Incident != nil || summary.OpenCases != 1 || summary.Workspace != w || summary.Service != "shop" || summary.Traffic.Requests != 30 ||
		summary.Traffic.Paired != 30 || summary.Traffic.TrainingRequests != 10 || !slices.Contains(summary.Codes, "training") || len(summary.Codes) != len(summary.Limitations) {
		t.Fatal(summary)
	}
	if len(summary.Sources) != 4 || len(summary.Deliveries) != 1 || summary.Deliveries[0].Accepted != "" || summary.Deliveries[0].Acknowledged != "" {
		t.Fatal(summary.Sources, summary.Deliveries)
	}
	var report serviceReport
	raw += f.call(w, shopReport+"?case="+issue.ID, nil, 200, &report)
	for _, absent := range []string{"synthetic-private", "duty", "control.sock", ".jsonl", "request_id", "53432", "checkpoint", "raw_data"} {
		if strings.Contains(raw, absent) {
			t.Fatal("unexpected field", absent)
		}
	}
	c := report.Incident
	if c == nil || c.ID != issue.ID || c.Disposition != "investigating" || !c.Example || c.Owner != "assigned" || c.Version != issue.Case.Version+1 ||
		!slices.Equal(c.Evidence, issue.Case.EventIDs) || !slices.Contains(report.Codes, "identity") || len(report.History) != 2 {
		t.Fatal(c, report.History)
	}
	h := report.History
	if h[0].Actor != "local" || h[0].Action != "analyst_edit" || h[0].Reason != "Assignment changed. Disposition set to investigating. Note added." || h[1].Action != "opened" {
		t.Fatal(h)
	}
	start, e1 := time.Parse(time.RFC3339Nano, report.From)
	end, e2 := time.Parse(time.RFC3339Nano, report.To)
	if e1 != nil || e2 != nil || end.Sub(start) != 15*time.Minute-time.Nanosecond {
		t.Fatal(e1, e2, report.From, report.To)
	}
	f.setup("svc-elsewhere")
	separate := shopDefinition()
	separate.ID, separate.Domain = "second", "second.test"
	f.call(w, "services", separate, 200, nil)
	for _, scope := range []struct{ workspace, path string }{{"svc-elsewhere", shopReport}, {w, "services/second/report"}} {
		f.call(scope.workspace, scope.path+"?case="+issue.ID, nil, 404, nil)
		var other serviceReport
		contents := f.call(scope.workspace, scope.path, nil, 200, &other)
		if strings.Contains(contents, issue.ID) || len(other.Deliveries)+len(other.History)+len(other.Sources)+other.OpenCases+other.Traffic.Requests > 0 || !slices.Contains(other.Codes, "coverage") {
			t.Fatal(contents)
		}
	}
	for _, q := range []string{"?case=", "?case=bad", "?minutes=0", "?minutes=1441", "?minutes=1&minutes=2", "?service=second", "?case=" + issue.ID + "&case=" + issue.ID, "?workspace=" + w} {
		f.call(w, shopReport+q, nil, 400, nil)
	}
	f.call(Demo, shopReport, nil, 404, nil)
	f.call(w, shopReport, obj{}, 404, nil)
}

func TestServiceReportSnapshotsLastDecisionWithoutContactingGateway(t *testing.T) {
	f, g, c := controlFixture(t)
	p := f.proposeProtection(c.ID)
	f.call(serviceTestSpace, shopProtection+"/approve", confirmService(p), 200, nil)
	f.call(serviceTestSpace, shopProtection+"/rollback", confirmService(p), 200, nil)
	n, _, _ := g.counts()
	g.change(func(g *serviceControlFixture) { g.offline = true })
	var report serviceReport
	contents := f.call(serviceTestSpace, shopReport+"?case="+c.ID, nil, 200, &report)
	o := report.Operation
	if o == nil || o.ID != p.Operation || o.Status != "rolled_back" || o.Approver != "local" || o.Started == "" || o.Ended == "" || o.EndReason != "manual" || o.Active == "" || o.Latest == o.Active || o.Original != p.PolicyVersion || !slices.Contains(report.Codes, "effect") {
		t.Fatal(o)
	}
	if strings.Contains(contents, p.Revision) || strings.Contains(contents, f.s.services.Lab.Socket) {
		t.Fatal("leaked control material")
	}
	if q, a, b := g.counts(); q != n || a != 1 || b != 1 {
		t.Fatal(q, n, a, b)
	}
}

func TestServiceReportFollowsReadGrant(t *testing.T) {
	f := serviceFixture(t)
	f.setup(serviceTestSpace)
	f.setup("svc-alternate")
	token := hash(uid())
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(encode([]obj{{"id": "reader", "role": "viewer", "token_sha256": hash(token), "workspaces": []string{serviceTestSpace}}})), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := access.Load(policy)
	if err != nil {
		t.Fatal(err)
	}
	h := p.Wrap(f.h)
	if res := inferenceRequest(t.Context(), h, serviceTestSpace, http.MethodGet, shopReport, token, nil); res.Code != 200 {
		t.Fatal(res.Code)
	}
	if res := inferenceRequest(t.Context(), h, "svc-alternate", http.MethodGet, shopReport, token, nil); res.Code != 403 && res.Code != 404 {
		t.Fatal(res.Code)
	}
}
