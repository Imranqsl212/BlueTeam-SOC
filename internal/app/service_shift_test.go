package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const shiftPath = "services/workspaces/current/shift"

func TestServiceShiftUsesCurrentCasesAndSeparatesTraining(t *testing.T) {
	const w = serviceTestSpace
	f := liveFixture(t, "app", "nginx")
	f.call(w, dutyPath+"/configure", noticeOption(true, "low"), 200, nil)
	training := f.incidentTraining()
	f.call(w, "services/shop/sources", sourceDefinition{ID: "linux", Format: "linux", Resource: "private-server-alias", Mode: "import"}, 200, nil)
	f.call(w, "services/shop/sources/linux/import", obj{"data": encode(obj{
		"id": "synthetic-row", "kind": "service_failed", "ts": serviceStamp(time.Now().Add(-time.Second)), "unit": "test-app.service",
	}) + "\n"}, 200, nil)
	var real casePage
	f.call(w, "services/shop/cases?scope=service", nil, 200, &real)
	if real.Total != 1 {
		t.Fatal(real.Total)
	}
	item := real.Cases[0]
	second := shopDefinition()
	second.ID, second.Domain, second.Environment, second.Owner = "api", "api.test", "stage", ""
	f.call(w, "services", second, 200, nil)
	f.setup("svc-separate")
	get := func(workspace, suffix string) shiftReport {
		t.Helper()
		var r shiftReport
		body := f.call(workspace, shiftPath+suffix, nil, 200, &r)
		for _, mask := range []string{"private-", "test-app", "duty", "River", "shop.test", "retail", ".jsonl", "receiver", "token", "notes", "request_id", training.Case.EventIDs[0]} {
			if strings.Contains(body, mask) {
				t.Fatalf("unexpected detail %s", mask)
			}
		}
		if r.Workspace != workspace || r.Services == nil {
			t.Fatal("missing scope or rows")
		}
		return r
	}
	first := get(w, "?minutes=60")
	if len(first.Services) != 2 || first.Services[0] != (shiftRow{Service: "api", Environment: "stage"}) {
		t.Fatal(first.Services)
	}
	start, e1 := time.Parse(time.RFC3339Nano, first.From)
	end, e2 := time.Parse(time.RFC3339Nano, first.To)
	if e1 != nil || e2 != nil || end.Sub(start) != time.Hour-time.Nanosecond || first.Generated != serviceStamp(end.Add(time.Nanosecond)) {
		t.Fatal("wrong report period")
	}
	row := first.Services[1]
	if !row.OwnerSet || row.Readers != 2 || row.Responding != 2 ||
		row.Training != (shiftQueue{First: training.ID, Open: 1, High: 1, Unassigned: 1, Pending: 1, Opened: 1}) ||
		row.Cases.First != item.ID || row.Cases.Unassigned != 1 || row.Cases.Open != 1 || row.Cases.Opened != 1 || row.Cases.Pending != 1 {
		t.Fatal(row)
	}
	for _, id := range []string{training.ID, item.ID} {
		patch := obj{"version": 1, "owner": "private-assignee", "note": "private-note"}
		if id == training.ID {
			patch["disposition"] = "benign"
		}
		if r := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+id, "", patch); r.Code != 200 {
			t.Fatal(r.Code)
		}
	}
	// Change only this delivery snapshot. No network or receiver runs here.
	_, err := f.s.DB.Exec("UPDATE service_notify_outbox SET status='accepted',accepted_ns=created_ns+1 WHERE w=? AND case_id=?", w, item.ID)
	projectionCheck(t, err)
	_, err = f.s.DB.Exec("UPDATE service_notify_outbox SET status='failed' WHERE w=? AND case_id=?", w, training.ID)
	projectionCheck(t, err)
	f.call(w, "services/shop/sources/nginx/pause", obj{}, 200, nil)
	filtered := get(w, "?environment=production")
	if len(filtered.Services) != 1 || filtered.Environment != "production" {
		t.Fatal(filtered)
	}
	row = filtered.Services[0]
	if row.Readers != 2 || row.Responding != 1 || row.Training != (shiftQueue{Failed: 1, Opened: 1}) ||
		row.Cases.First != item.ID || row.Cases.Open != 1 || row.Cases.Unassigned != 0 || row.Cases.Unacknowledged != 1 || row.Cases.Pending != 0 {
		t.Fatal(row)
	}
	f.call(w, "services/shop/sources/nginx/revoke", obj{}, 200, nil)
	if r := get(w, "").Services[1]; r.Readers != 1 || r.Responding != 1 {
		t.Fatal(r)
	}
	if r := get(w, "?environment=other"); len(r.Services) != 0 {
		t.Fatal(r)
	}
	if r := get("svc-separate", ""); len(r.Services) != 1 || r.Services[0] != (shiftRow{Service: "shop", Environment: "production", OwnerSet: true}) {
		t.Fatal(r)
	}
	for _, q := range []string{"?workspace=svc-separate", "?minutes=0", "?minutes=1441", "?minutes=1&minutes=2", "?service=shop", "?environment=", "?environment=stage&environment=production", "?environment=bad.name"} {
		f.call(w, shiftPath+q, nil, 400, nil)
	}
	f.call(Demo, shiftPath, nil, 404, nil)
	f.call(w, shiftPath, obj{}, 404, nil)
}

func TestServiceShiftRecordsProposalWithoutGatewayCalls(t *testing.T) {
	f, g, c := controlFixture(t)
	p := f.proposeProtection(c.ID)
	f.call(serviceTestSpace, shopProtection+"/approve", confirmService(p), 200, nil)
	n, _, _ := g.counts()
	g.change(func(g *serviceControlFixture) { g.offline = true })
	var report shiftReport
	raw := f.call(serviceTestSpace, shiftPath, nil, 200, &report)
	row := report.Services[0]
	if row.Latest == nil || *row.Latest != (shiftProposal{CaseID: p.CaseID, Status: "active", Created: p.Created, Training: c.Example}) ||
		strings.Contains(raw, p.Revision) || strings.Contains(raw, p.Operation) || strings.Contains(raw, "control.sock") {
		t.Fatal(raw)
	}
	if q, a, b := g.counts(); q != n || a != 1 || b != 0 {
		t.Fatal(q, a, b)
	}
}

func TestServiceShiftUsesCurrentTeamDecisions(t *testing.T) {
	env := serviceReviewFixture(t)
	second := shopDefinition()
	second.ID, second.Domain = "api", "api.test"
	env.request("operator", "services", second, 200)
	for _, sid := range []string{"shop", "api"} {
		base := "services/" + sid + "/sources"
		env.request("operator", base, sourceDefinition{ID: "linux", Format: "linux", Resource: "worker", Mode: "import"}, 200)
		env.request("operator", base+"/linux/import", obj{"data": encode(obj{
			"id": "example", "kind": "service_failed", "ts": serviceStamp(time.Now().Add(-time.Second)), "unit": "worker.service",
		}) + "\n"}, 200)
	}
	read := func(actor string) []shiftRow {
		t.Helper()
		var report shiftReport
		raw := env.request(actor, shiftPath, nil, 200)
		if strings.Contains(string(raw), "assigned-desk") {
			t.Fatal("assignment text left the case")
		}
		projectionCheck(t, json.Unmarshal(raw, &report))
		if len(report.Services) != 2 {
			t.Fatal("missing service")
		}
		return report.Services
	}
	initial := read("viewer")
	a, b := initial[0].Cases, initial[1].Cases
	if a.Unassigned != 1 || b.Unassigned != 1 || a.First == b.First || a.First == "" || b.First == "" {
		t.Fatal(initial)
	}
	env.request("analyst", "cases/"+a.First, obj{"version": 1, "owner": "assigned-desk", "disposition": "investigating"}, 200)
	env.request("analyst", "cases/"+b.First, obj{"version": 1, "disposition": "closed"}, 200)
	for _, actor := range []string{"owner", "operator", "viewer", "analyst", "approver"} {
		rows := read(actor)
		if rows[0].Cases.First != a.First || rows[0].Cases.Open != 1 || rows[0].Cases.Unassigned != 0 ||
			rows[1].Cases != (shiftQueue{Opened: 1}) {
			t.Fatal(actor, rows)
		}
	}
	env.grant("revoked")
	env.request("operator", shiftPath, nil, 403)
	env.grant("admin")
	if read("operator")[1].Cases.Open != 0 {
		t.Fatal("stale read after grant")
	}
}
func TestServiceShiftTransitionEdgesAndCurrentOpenQueue(t *testing.T) {
	const w = serviceTestSpace
	f := liveFixture(t, "app", "nginx")
	c := f.incidentTraining()
	at := time.Now().UTC().Add(3 * time.Hour)
	from := at.Add(-15 * time.Minute)
	// Synthetic transition journal. Include rows on both boundaries and
	// more updates than would fit on a single case report page.
	tx, err := f.s.DB.BeginTx(t.Context(), nil)
	projectionCheck(t, err)
	defer tx.Rollback()
	insert := func(action string, stamp time.Time) {
		t.Helper()
		_, err := tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
           VALUES(?,'shop',?,?,'service-rules',?,'{}')`, w, c.ID, serviceStamp(stamp), action)
		projectionCheck(t, err)
	}
	insert("opened", from.Add(-time.Nanosecond))
	insert("corrected", from)
	for i := range 105 {
		insert("updated", from.Add(time.Duration(i+1)*time.Second))
	}
	insert("recovered", at.Add(-time.Nanosecond))
	insert("opened", at)
	r, err := f.s.serviceShift(t.Context(), tx, w, nil, at)
	projectionCheck(t, err)
	if len(r.Services) != 1 || r.Services[0].Cases != (shiftQueue{}) || r.Services[0].Training != (shiftQueue{
		First: c.ID, Open: 1, High: 1, Unassigned: 1, Corrected: 1, Recovered: 1,
	}) {
		t.Fatal("report period or transition boundary changed current queue", r)
	}
}
