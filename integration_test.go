package main

import (
	"bluesoc/internal/app"
	"bluesoc/internal/ingest"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type launch struct {
	Workspace string
	Count     int
	Cases     []model.Case
	Tests     []app.Test
	Summary   ingest.Summary
	Matches   []string
	Data      string
}

const origin = "http://127.0.0.1:8123"

type client struct {
	t *testing.T
	h http.Handler
	w string
}

func (c client) call(method, path string, p, out any, want int) {
	c.t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		c.t.Fatal(err)
	}
	r := httptest.NewRequest(method, origin+"/api/v1/"+path, bytes.NewReader(b))
	r.Header.Set("X-Workspace", c.w)
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, r)
	if rec.Code != want {
		c.t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}
	if out != nil {
		if err = json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			c.t.Fatal(err)
		}
	}
}
func (c client) state() launch { var s launch; c.call("GET", "state", nil, &s, 200); return s }
func db(t *testing.T, path string) (client, *app.Store) {
	t.Helper()
	s, err := app.Open(path, app.Seed{Data: data, A: a, B: b}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return client{t, s.Handler("127.0.0.1:8123", http.NotFoundHandler()), app.Demo}, s
}
func TestInvestigation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lite.db")
	api, s := db(t, path)
	start := api.state()
	var meta struct {
		Last  string `json:"last_event"`
		Bytes int    `json:"database_bytes"`
	}
	api.call("GET", "health", nil, &meta, 200)
	if meta.Last != "2026-03-10T09:00:50Z" || meta.Bytes <= 0 {
		t.Fatal(meta)
	}
	if start.Summary.Accepted != 8 || start.Count != 8 || len(start.Cases) != 1 || len(start.Cases[0].Alerts) != 3 {
		t.Fatal(start)
	}
	id := start.Cases[0].ID
	for _, cut := range []struct {
		at             string
		n, hits, edges int
	}{{"50", 8, 3, 5}, {"42", 6, 3, 3}, {"35", 5, 2, 2}} {
		var v investigate.View
		api.call("GET", "cases/"+id+"/replay?until=2026-03-10T09:00:"+cut.at+"Z", nil, &v, 200)
		if len(v.Events) != cut.n || len(v.Alerts) != cut.hits || len(v.Edges) != cut.edges {
			t.Fatal(v)
		}
		for i, e := range v.Events {
			if e.ID != fmt.Sprintf("e%02d", i+1) {
				t.Fatal(e.ID)
			}
		}
		if cut.n == 8 && !slices.Equal(v.Findings[0].EventIDs, []string{"e05", "e06", "e07", "e08"}) {
			t.Fatal(v.Findings)
		}
	}
	var pv app.Preview
	api.call("POST", "preview", map[string]string{"case_id": id, "rule": b}, &pv, 200)
	if strings.Join(pv.Removed, ",") != "e03,e04" || strings.Join(pv.Retained, ",") != "e06" || len(pv.Added) != 0 || len(api.state().Cases[0].Alerts) != 3 {
		t.Fatal(pv)
	}
	t.Logf("A %v B %v", pv.Base.Matches, pv.Candidate.Matches)
	var saved app.Test
	test := app.Test{CaseID: id, Rule: b, Positive: pv.Retained, Negative: pv.Removed, Snapshot: pv.Candidate.Snapshot}
	api.call("POST", "tests", test, &saved, 200)
	var result launch
	api.call("POST", "bundles/preview", map[string]string{"id": saved.ID}, &result, 200)
	changed := strings.Replace(result.Data, "LedgerExport.exe", "OtherApp.exe", 1)
	api.call("POST", "bundles/open", map[string]string{"data": changed}, nil, 400)
	var reopened launch
	api.call("POST", "bundles/open", map[string]string{"data": result.Data}, &reopened, 200)
	if reopened.Workspace == api.w || strings.Join(reopened.Matches, ",") != "e06" {
		t.Fatal(reopened)
	}
	api.call("PATCH", "cases/"+id, map[string]any{"version": 1, "note": "reviewed"}, nil, 200)
	api.call("PATCH", "cases/"+id, map[string]any{"version": 1, "note": "stale"}, nil, 409)
	s.DB.Close()
	api, s = db(t, path)
	if api.state().Cases[0].Notes[0] != "reviewed" {
		t.Fatal("note missing")
	}
	api.w = reopened.Workspace
	if len(api.state().Tests) != 1 {
		t.Fatal("missing imported test")
	}
	s.DB.Close()
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"bluesoc", "test", "-db", path, "-workspace", api.w}
	if code := run(); code != 0 {
		t.Fatal(code)
	}
	file := filepath.Join(t.TempDir(), "wrong.yml")
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(b, "SheetViewer", "Other")), 0600); err != nil {
		t.Fatal(err)
	}
	os.Args = append(os.Args, "-rule", file)
	if code := run(); code != 1 {
		t.Fatalf("bad candidate exit %d", code)
	}
	os.Args = []string{"bluesoc", "search", "-db", path, "-query", "host=LAB-01&id=e06"}
	if code := run(); code != 0 {
		t.Fatal(code)
	}
}

// Exercise both workspace types in one Lite file. A new service must not
// change an analyst's saved case or the bytes of its portable regression.
func TestLiteCaseSurvivesServiceImport(t *testing.T) {
	dir := t.TempDir()
	api, original := db(t, filepath.Join(dir, "original.db"))
	c := api.state().Cases[0]
	var preview app.Preview
	api.call("POST", "preview", map[string]string{"case_id": c.ID, "rule": b}, &preview, 200)
	var saved app.Test
	api.call("POST", "tests", app.Test{
		CaseID: c.ID, Rule: b, Snapshot: preview.Candidate.Snapshot,
		Positive: []string{"e06"}, Negative: []string{"e03", "e04"},
	}, &saved, 200)
	var reviewed model.Case
	api.call("PATCH", "cases/"+c.ID, map[string]any{
		"version": c.Version, "owner": "fixture-analyst", "note": "Review the parent process",
	}, &reviewed, 200)
	if reviewed.Owner != "fixture-analyst" || !slices.Equal(reviewed.Notes, []string{"Review the parent process"}) {
		t.Fatal("expected a reviewed case before backup")
	}
	export := func(operator client) string {
		var bundle launch
		operator.call("POST", "bundles/preview", map[string]string{"id": saved.ID}, &bundle, 200)
		return bundle.Data
	}
	before := export(api)
	backup, restored := filepath.Join(dir, "backup.db"), filepath.Join(dir, "restored.db")
	if err := original.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := app.Restore(t.Context(), backup, restored); err != nil {
		t.Fatal(err)
	}
	rows, err := os.ReadFile("internal/serviceinput/testdata/app.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for pass, want := range []ingest.Summary{{Accepted: 3}, {Duplicates: 3}} {
		lite, store := db(t, restored)
		if err := store.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
			t.Fatal(err)
		}
		service := lite
		service.w = "svc-store"
		if pass == 0 {
			lite.call("POST", "services/workspaces", map[string]string{"id": "store"}, nil, 200)
			service.call("POST", "services/shop/connect", map[string]any{
				"create": true,
				"service": map[string]any{
					"id": "shop", "name": "Store", "environment": "production", "owner": "retail",
					"domain": "shop.test", "routes": []string{"/", "/api/login", "/api/orders"},
				},
				"sources": []map[string]string{{"id": "api", "mode": "import", "format": "app", "resource": "shop-api"}},
			}, nil, 200)
		}
		var result ingest.Summary
		service.call("POST", "services/shop/sources/api/import", map[string]string{"data": string(rows)}, &result, 200)
		if result.Accepted != want.Accepted || result.Duplicates != want.Duplicates || result.Invalid+result.Conflicts != 0 {
			t.Fatalf("service import on pass %d: %+v", pass, result)
		}
		state := lite.state()
		if state.Count != 8 || !reflect.DeepEqual(state.Cases, []model.Case{reviewed}) || before == "" || export(lite) != before {
			t.Fatal("existing investigation changed after service import")
		}
		var run app.Result
		lite.call("POST", "tests/"+saved.ID+"/run", struct{}{}, &run, 200)
		if !run.Pass || !slices.Equal(run.Matches, []string{"e06"}) {
			t.Fatalf("frozen test changed after service import: %+v", run)
		}
		if err := store.DB.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDelivery(t *testing.T) {
	c, _ := db(t, filepath.Join(t.TempDir(), "lite.db"))
	importRows := func(data string, appendRows bool) launch {
		var out launch
		c.call("POST", "imports", map[string]any{"source": "upload", "host": "test", "product": "windows", "data": data, "append": appendRows}, &out, 200)
		c.w = out.Workspace
		return out
	}
	if n := importRows(data, false).Summary.Accepted; n != 8 {
		t.Fatal(n)
	}
	x := importRows(data, true).Summary
	if x.Accepted != 0 || x.Duplicates != 8 {
		t.Fatal(x)
	}
	retry := strings.TrimSpace(data) + "\n[broken\n" + strings.Replace(strings.Split(data, "\n")[0], "success", "failure", 1)
	x = importRows(retry, true).Summary
	if x.Conflicts != 1 || x.Invalid != 1 || x.Duplicates != 8 || c.state().Count != 8 || len(c.state().Cases) != 1 {
		t.Fatal(x)
	}
	var raw struct{ Raw string }
	c.call("GET", "events/detail?id=e01", nil, &raw, 200)
	if raw.Raw != strings.Split(data, "\n")[0] {
		t.Fatal(raw)
	}
	t.Logf("retry %+v", x)
	held, err := os.ReadFile("testdata/held-out/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	x = importRows(string(held), false).Summary
	cases := c.state().Cases
	if len(cases) != 3 || x.Accepted != 10 || x.Duplicates != 1 {
		t.Fatal(x, cases)
	}
	var aa, bb []string
	for _, item := range cases {
		var p app.Preview
		c.call("POST", "preview", map[string]string{"case_id": item.ID, "rule": b}, &p, 200)
		aa = append(aa, p.Base.Matches...)
		bb = append(bb, p.Candidate.Matches...)
	}
	slices.Sort(aa)
	slices.Sort(bb)
	if strings.Join(aa, ",") != "cedar,elm,violet,willow" || strings.Join(bb, ",") != "cedar,violet" {
		t.Fatal(aa, bb)
	}
	t.Log("held-out", aa, bb)
}
func TestReaders(t *testing.T) {
	c, _ := db(t, filepath.Join(t.TempDir(), "lite.db"))
	for _, format := range []string{"sysmon", "wazuh", "auth", "zeek", "suricata", "cloudtrail"} {
		file := format + ".jsonl"
		if format == "auth" {
			file = "auth.log"
		}
		raw, err := os.ReadFile("internal/readers/testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var out launch
		c.call("POST", "imports", map[string]string{"source": "sample", "data": string(raw), "format": format}, &out, 200)
		c.w = out.Workspace
		state := c.state()
		if state.Count == 0 || state.Summary.Invalid > 0 {
			t.Fatal(state)
		}
		if format == "wazuh" || format == "sysmon" {
			var p app.Preview
			c.call("POST", "preview", map[string]string{"case_id": state.Cases[0].ID, "rule": b}, &p, 200)
			if len(p.Candidate.Matches) != 1 {
				t.Fatal(p)
			}
		}
	}
}

// Exercise both SQLite imports and the API's conversion of portable rows back
// to JSONL. The frozen array is in replay order, so positions identify each
// source record even when timestamps and executable names are identical.
func TestPortableCaseAPI(t *testing.T) {
	for _, tc := range []struct {
		name, rows string
		edges      int
	}{
		{"control", data, 5},
		{"exit", strings.TrimSpace(data) + "\n" + `{"id":"e09","ts":"2026-03-10T09:00:43Z","kind":"process_exit","proc":"p5","note":"private-marker"}`, 3},
		{"tie", strings.NewReplacer(`"e05"`, `"a-parent"`, "09:00:30Z", "09:00:40Z").Replace(data), 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := db(t, filepath.Join(t.TempDir(), "case.db"))
			var imported launch
			api.call("POST", "imports", map[string]string{"data": tc.rows, "source": "synthetic", "host": "test-host", "product": "windows"}, &imported, 200)
			api.w = imported.Workspace
			id := api.state().Cases[0].ID
			var preview app.Preview
			api.call("POST", "preview", map[string]string{"case_id": id, "rule": b}, &preview, 200)
			var saved app.Test
			api.call("POST", "tests", app.Test{CaseID: id, Rule: b, Positive: preview.Retained, Negative: preview.Removed, Snapshot: preview.Candidate.Snapshot}, &saved, 200)
			export := func(c client, testID string) string {
				var run app.Result
				c.call("POST", "tests/"+testID+"/run", struct{}{}, &run, 200)
				if !run.Pass || !slices.Equal(run.Matches, []string{"e06"}) {
					t.Fatalf("unexpected regression result %+v", run)
				}
				var packet launch
				c.call("POST", "bundles/preview", map[string]string{"id": testID}, &packet, 200)
				return packet.Data
			}
			raw := export(api, saved.ID)
			for _, secret := range []string{"private-marker", "a-parent", "test-host", "reports.example.invalid", "summary.csv"} {
				if strings.Contains(raw, secret) {
					t.Fatal("private value in sanitized case")
				}
			}
			var packet struct {
				Case struct{ Events []struct{ ID string } }
			}
			if err := json.Unmarshal([]byte(raw), &packet); err != nil {
				t.Fatal(err)
			}
			var opened struct {
				Workspace string
				Test      app.Test
			}
			api.call("POST", "bundles/inspect", map[string]string{"data": raw}, nil, 200)
			api.call("POST", "bundles/open", map[string]string{"data": raw}, &opened, 200)
			review := api
			review.w = opened.Workspace
			if export(review, opened.Test.ID) != raw {
				t.Error("canonical bundle changed after reopen")
			}
			replay := func(c client, caseID, at string) investigate.View {
				var v investigate.View
				path := "cases/" + caseID + "/replay"
				if at != "" {
					path += "?until=" + at
				}
				c.call("GET", path, nil, &v, 200)
				return v
			}
			original := replay(api, id, "")
			if len(original.Edges) != tc.edges || len(original.Events) != len(packet.Case.Events) {
				t.Fatal("unexpected fixture or incomplete export")
			}
			mapping := map[string]string{}
			for i, e := range original.Events {
				mapping[e.ID] = packet.Case.Events[i].ID
			}
			for _, until := range original.Events {
				before, after := replay(api, id, until.TS), replay(review, opened.Test.CaseID, until.TS)
				if !slices.EqualFunc(before.Events, after.Events, func(x, y model.Event) bool {
					return mapping[x.ID] == y.ID && x.Kind == y.Kind && x.TS == y.TS
				}) {
					t.Errorf("event order or kind changed at %s", until.TS)
				}
				for i, edge := range before.Edges {
					before.Edges[i].From = "event-" + mapping[strings.TrimPrefix(edge.From, "event-")]
					before.Edges[i].To = "event-" + mapping[strings.TrimPrefix(edge.To, "event-")]
					before.Edges[i].EventID = mapping[edge.EventID]
				}
				if !slices.Equal(before.Edges, after.Edges) || !slices.EqualFunc(before.Findings, after.Findings, func(x, y investigate.Finding) bool {
					return slices.EqualFunc(x.EventIDs, y.EventIDs, func(a, b string) bool { return mapping[a] == b })
				}) {
					t.Errorf("evidence changed at %s, %d -> %d edges", until.TS, len(before.Edges), len(after.Edges))
				}
			}
		})
	}
}
