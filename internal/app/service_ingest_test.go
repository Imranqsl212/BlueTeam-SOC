package app

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	samples "bluesoc/tests/serviceinput"
)

func (f *serviceTest) importSamples(w, sid string, input []samples.Sample, formats ...string) map[string]ingest.Summary {
	f.t.Helper()
	results := map[string]ingest.Summary{}
	for _, format := range formats {
		var lines []string
		for _, row := range input {
			if row.Format == format {
				lines = append(lines, string(row.Row))
			}
		}
		if len(lines) == 0 {
			continue
		}
		var result ingest.Summary
		f.call(w, "services/"+sid+"/sources/"+format+"/import", obj{"data": strings.Join(lines, "\r\n") + "\r\n"}, 200, &result)
		results[format] = result
	}
	return results
}

func TestServiceEndToEndIngestionAndCorrectedRisk(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "nginx", "app", "linux")
	end := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
	control := samples.Control(end.Add(-time.Minute))
	scenario := samples.Scenario(end)
	stats := f.importSamples(w, "shop", control, "app", "nginx")
	if stats["app"].Accepted != 20 || stats["nginx"].Accepted != 20 {
		t.Fatal(stats)
	}
	var d serviceDetail
	read := func() { t.Helper(); f.call(w, "services/shop?minutes=15", nil, 200, &d) }
	read()
	if len(d.Cases) != 0 || d.Traffic.Requests != 20 || d.Traffic.Paired != 20 || d.Traffic.Success != 20 {
		t.Fatalf("ordinary traffic %+v", d.Traffic)
	}
	f.importSamples(w, "shop", scenario, "nginx")
	read()
	if len(d.Cases) != 0 || d.Traffic.Requests != 30 || d.Traffic.Denied != 0 {
		t.Fatal("inferred authentication from HTTP status")
	}
	f.importSamples(w, "shop", scenario, "app")
	read()
	if len(d.Cases) != 1 || d.Cases[0].Rule != "auth_denials" || d.Cases[0].Count != 8 || d.Cases[0].Case == nil ||
		d.Traffic.Paired != 30 || d.Traffic.Denied != 6 || d.Traffic.Success != 24 || d.Traffic.Errors != 0 || d.Traffic.Requests != 30 {
		t.Fatalf("joined outcome %+v cases=%+v", d.Traffic, d.Cases)
	}
	incident := d.Cases[0]
	t.Logf("%d rows, %d requests, %d paired, %d denied, %d incident, %d evidence items", 60, d.Traffic.Requests, d.Traffic.Paired, d.Traffic.Denied, len(d.Cases), len(incident.Case.EventIDs))
	if incident.Case.Host != "shop" || len(incident.Case.Alerts) != 1 || len(incident.Case.EventIDs) != 20 {
		t.Fatalf("wrong case %+v", incident.Case)
	}
	var replay struct {
		Events []json.RawMessage
		Alerts []json.RawMessage
	}
	f.call(w, "cases/"+incident.ID+"/replay", nil, 200, &replay)
	if len(replay.Events) != 20 || len(replay.Alerts) != 1 {
		t.Fatalf("wrong replay %d/%d", len(replay.Events), len(replay.Alerts))
	}
	repeated := f.importSamples(w, "shop", scenario, "app", "nginx")
	if repeated["app"].Duplicates != 10 || repeated["nginx"].Duplicates != 10 {
		t.Fatal(repeated)
	}
	read()
	if len(d.Cases) != 1 || d.Cases[0].ID != incident.ID || d.Cases[0].Case.Version != incident.Case.Version {
		t.Fatal("a retry changed the case")
	}
	var logs servicePage
	f.call(w, "services/shop/events?route=%2Fapi%2Flogin&status=401&auth=denied", nil, 200, &logs)
	if len(logs.Events) != 6 {
		t.Fatal(len(logs.Events))
	}
	trigger := logs.Events[0]
	var chain servicePage
	f.call(w, "services/shop/events?request_id="+url.QueryEscape(trigger.Attrs["request_id"].(string)), nil, 200, &chain)
	if len(chain.Events) != 2 || chain.Events[0].Attrs["reader"] == chain.Events[1].Attrs["reader"] {
		t.Fatal("missing request evidence")
	}
	var timeline servicePage
	f.call(w, "services/shop/events?context="+url.QueryEscape(trigger.ID), nil, 200, &timeline)
	if len(timeline.Events) < 10 || len(timeline.Events) > 21 {
		t.Fatal("context page")
	}
	note := "Keep this decision after late arrivals"
	patch := inferenceRequest(t.Context(), f.h, w, "PATCH", "cases/"+incident.ID, "", obj{"version": incident.Case.Version, "note": note, "owner": "duty"})
	if patch.Code != 200 {
		t.Fatal(patch.Body.String())
	}
	// Extra successful records in the same interval change the denominator.
	f.importSamples(w, "shop", samples.Control(end.Add(-time.Second)), "app", "nginx")
	read()
	if len(d.Cases) != 1 || d.Cases[0].ID != incident.ID || d.Cases[0].Status != "superseded" || d.Cases[0].Case.Owner != "duty" || !slices.Contains(d.Cases[0].Case.Notes, note) || d.Service.OpenCases != 0 {
		t.Fatalf("late correction lost the decision: %+v", d.Cases)
	}
}

func TestServiceImportBoundsConflictsAndMinimization(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app")
	at := time.Now().UTC().Format(time.RFC3339Nano)
	row := obj{"ts": at, "id": "sample", "method": "GET", "route": "/api/orders", "status": 200, "latency_ms": 16, "cookie": "private-fixture", "body": "ignored-fixture", "user": "private-fixture"}
	good := encode(row)
	row["status"] = 500
	changed := encode(row)
	row["route"] = "/api/login?value=ignored-fixture"
	lines := []string{good, good, changed, encode(row), "{broken"}
	var out ingest.Summary
	route := "services/shop/sources/app/import"
	reply := f.call(w, route, obj{"data": strings.Join(lines, "\n")}, 200, &out)
	if out.Accepted != 1 || out.Duplicates != 1 || out.Conflicts != 1 || out.Invalid != 2 {
		t.Fatal(out)
	}
	var data, raw string
	if err := f.s.DB.QueryRow("SELECT e.data,o.raw FROM events e JOIN originals o USING(w,id) WHERE w=?", w).Scan(&data, &raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(reply+data+raw, "fixture") || !strings.Contains(raw, `"status":200`) {
		t.Fatal("unexpected stored or echoed fields")
	}
	f.call(w, route, obj{"data": strings.Repeat(good+"\n", 501)}, 400, nil)
	f.call(w, route, obj{"data": strings.Repeat("a", serviceImportBytes+1)}, 400, nil)
	f.call(w, "services/shop/sources/app/revoke", obj{}, 200, nil)
	f.call(w, route, obj{"data": good}, 400, nil)
	var n int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM events WHERE w=?", w).Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestServiceCursorAndCaseScopes(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app", "nginx")
	f.setup("svc-other", "app")
	now := time.Now().UTC().Truncate(time.Second)
	f.importSamples(w, "shop", samples.Control(now.Add(-time.Minute)), "app", "nginx")
	f.importSamples(w, "shop", samples.Scenario(now), "app", "nginx")
	var first, second servicePage
	f.call(w, "services/shop/events", nil, 200, &first)
	if len(first.Events) != 50 || first.Next == "" {
		t.Fatal("expected another page")
	}
	path := "services/shop/events?cursor=" + url.QueryEscape(first.Next)
	f.call(w, path, nil, 200, &second)
	if len(second.Events) != 10 || second.Next != "" {
		t.Fatal(len(second.Events))
	}
	all := map[string]bool{}
	for _, e := range append(first.Events, second.Events...) {
		if all[e.ID] {
			t.Fatal("duplicate")
		}
		all[e.ID] = true
	}
	for _, suffix := range []string{"&kind=deploy", "&cursor=another", "&query=unknown"} {
		f.call(w, path+suffix, nil, 400, nil)
	}
	f.call("svc-other", path, nil, 400, nil)
	f.call("svc-other", "services/shop/events?context="+url.QueryEscape(first.Events[0].ID), nil, 404, nil)
	for _, q := range []string{"?status=0", "?from=today", "?route=/&route=/", "?context=a&kind=login", "?kind="} {
		f.call(w, "services/shop/events"+q, nil, 400, nil)
	}
	var d serviceDetail
	f.call(w, "services/shop", nil, 200, &d)
	if len(d.Cases) != 1 {
		t.Fatal(len(d.Cases))
	}
	cpath := fmt.Sprintf("services/shop/cases/%s", d.Cases[0].ID)
	f.call(w, cpath, nil, 200, nil)
	f.call("svc-other", cpath, nil, 404, nil)
	f.call(w, "services/shop?minutes=1441", nil, 400, nil)
}
