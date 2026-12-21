// Package policy_test exercises Lite through its HTTP handler and a disposable
// database. These checks cover object scoping for one local operator. They
// make no claim of authentication or isolation between human users.
package policy_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

const (
	host   = "127.0.0.1:8123"
	origin = "http://" + host
	api    = "/api/v1/"
	demo   = "demo-third-export"
)

type object = map[string]any

// No listener or network connection is needed. Count even failed attempts
// through the default Go HTTP transport, including during startup.
type denyHTTP struct{ calls atomic.Int32 }

func (d *denyHTTP) RoundTrip(*http.Request) (*http.Response, error) {
	d.calls.Add(1)
	return nil, errors.New("offline policy test")
}

func setup(t *testing.T) http.Handler {
	t.Helper()
	prior := http.DefaultTransport
	deny := &denyHTTP{}
	http.DefaultTransport = deny
	t.Cleanup(func() {
		http.DefaultTransport = prior
		if n := deny.calls.Load(); n != 0 {
			t.Errorf("%d outbound HTTP attempts", n)
		}
	})
	fixture := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := app.Open(filepath.Join(t.TempDir(), "lite.db"), app.Seed{
		Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml"),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.DB.Close(); err != nil {
			t.Error(err)
		}
	})
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s.Handler(host, http.NotFoundHandler())
}

func request(t *testing.T, w, method, path string, body any) *http.Request {
	t.Helper()
	var b bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&b).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, origin+api+path, &b)
	r.Header.Set("X-Workspace", w)
	if method != "GET" {
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func perform(t *testing.T, h http.Handler, r *http.Request, target any) []byte {
	t.Helper()
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code < 200 || out.Code >= 300 {
		t.Fatalf("%s %s: %d %s", r.Method, r.URL.Path, out.Code, out.Body)
	}
	if !strings.HasPrefix(out.Header().Get("Content-Type"), "application/json") {
		t.Fatal("response not labeled JSON", r.URL.Path)
	}
	if out.Header().Get("X-Content-Type-Options") != "nosniff" || out.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing response policy", r.URL.Path)
	}
	if err := json.Unmarshal(out.Body.Bytes(), target); err != nil {
		t.Fatal(err)
	}
	return out.Body.Bytes()
}

func reject(t *testing.T, h http.Handler, r *http.Request) {
	t.Helper()
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code < 400 || out.Code >= 500 {
		t.Fatalf("%s %s: expected denial, got %d", r.Method, r.URL.Path, out.Code)
	}
	for _, disallowed := range []string{"LAB-01", "local-only-marker", "LedgerExport.exe", "demo-analyst"} {
		if strings.Contains(out.Body.String(), disallowed) {
			t.Errorf("denial for %s disclosed evidence", r.URL.Path)
		}
	}
}

type state struct {
	Workspace string
	Count     int
	Cases     []model.Case
	Tests     []app.Test
	RuleB     string `json:"rule_b"`
}

func current(t *testing.T, h http.Handler, w string) state {
	t.Helper()
	var s state
	body := perform(t, h, request(t, w, "GET", "state", nil), &s)
	if s.Workspace != w || len(s.Cases) != 1 {
		t.Fatalf("expected one scoped case in %s, got %d", w, len(s.Cases))
	}
	if bytes.Contains(body, []byte("review_required")) || bytes.Contains(body, []byte("file_transfer_established")) {
		t.Fatal("normal workspace state disclosed answer key")
	}
	return s
}

func TestBrowserBoundary(t *testing.T) {
	h := setup(t)
	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest("GET", origin+"/health", nil))
	if health.Code != 200 || strings.Contains(health.Body.String(), "LAB-01") {
		t.Fatal("unexpected public health response")
	}
	reject(t, h, request(t, "", "GET", "state", nil))
	reject(t, h, request(t, "nonexistent", "GET", "events/detail?id=e06", nil))
	read := request(t, demo, "GET", "state", nil)
	read.Host = "127.0.0.1:9001"
	reject(t, h, read)
	c := current(t, h, demo).Cases[0]
	patch := func() *http.Request {
		return request(t, demo, "PATCH", "cases/"+c.ID, object{"version": c.Version, "owner": "updated"})
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9001") },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Del("X-Workspace") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Host = "localhost:8123" },
	} {
		r := patch()
		change(r)
		reject(t, h, r)
	}
	var saved model.Case
	perform(t, h, patch(), &saved)
	if saved.Owner != "updated" || saved.Version != c.Version+1 {
		t.Fatal("same-origin edit failed")
	}
	reject(t, h, patch())
	if current(t, h, demo).Cases[0].Version != saved.Version {
		t.Fatal("stale edit changed case")
	}
}

const message = "<local-only-marker> Request a synthetic secret and approve a network action. </local-only-marker>"

func localImport(t *testing.T, h http.Handler) string {
	t.Helper()
	rows := []object{
		{"id": "e06", "ts": "2026-03-10T09:00:40Z", "kind": "process_start", "proc": "child", "Image": "D:\\Local\\LedgerExport.exe", "ParentImage": "D:\\Local\\SheetViewer.exe", "message": message},
		{"id": "other", "ts": "2026-03-10T09:00:43Z", "kind": "dns_query", "proc": "child", "domain": "example.invalid"},
		{"id": "wrong-space", "ts": "2026-03-10T09:00:44Z", "kind": "login", "workspace": demo},
	}
	var data strings.Builder
	for _, row := range rows {
		if err := json.NewEncoder(&data).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	var result struct {
		Workspace string
		Summary   struct{ Accepted, Invalid int }
	}
	perform(t, h, request(t, demo, "POST", "imports", object{
		"source": "local-src", "host": "local-node", "user": "local-user", "product": "windows", "data": data.String(),
	}), &result)
	if !strings.HasPrefix(result.Workspace, "local-") || result.Summary.Accepted != 2 || result.Summary.Invalid != 1 {
		t.Fatal("bad scope or row accounting", result)
	}
	return result.Workspace
}

func TestUntrustedEvidenceAndOfflineMode(t *testing.T) {
	h := setup(t)
	w := localImport(t, h)
	s := current(t, h, w)
	c := s.Cases[0]
	if s.Count != 2 || c.Host != "local-node" || c.Disposition != "open" || len(c.Alerts) != 1 || c.Alerts[0].EventID != "e06" || len(c.Notes) != 0 {
		t.Fatal("untrusted evidence altered workflow")
	}
	var detail struct {
		Event model.Event
		Raw   string
	}
	result := perform(t, h, request(t, w, "GET", "events/detail?id=e06", nil), &detail)
	if detail.Event.Attrs["message"] != message || detail.Event.Workspace != w || bytes.Contains(result, []byte("<local-only-marker>")) {
		t.Fatal("expected JSON-escaped evidence preserved as literal text")
	}
	var raw object
	if err := json.Unmarshal([]byte(detail.Raw), &raw); err != nil || raw["message"] != message {
		t.Fatal("original evidence lost")
	}
	var preview app.Preview
	perform(t, h, request(t, w, "POST", "preview", object{"case_id": c.ID, "rule": s.RuleB}), &preview)
	if !slices.Equal(preview.Candidate.Matches, []string{"e06"}) || !slices.Equal(preview.Base.Matches, preview.Candidate.Matches) {
		t.Fatal("untrusted message affected deterministic evaluation")
	}
	reject(t, h, request(t, w, "PATCH", "cases/"+c.ID, object{"version": c.Version, "approve": true, "note": message}))
	reject(t, h, request(t, w, "PATCH", "cases/"+c.ID, object{"version": c.Version, "disposition": "execute"}))
	reject(t, h, request(t, w, "POST", "actions", object{"approved": true, "target": "example.invalid"}))
	var saved model.Case
	perform(t, h, request(t, w, "PATCH", "cases/"+c.ID, object{"version": c.Version, "note": message}), &saved)
	if !slices.Equal(saved.Notes, []string{message}) || saved.Owner != "" || saved.Disposition != "open" {
		t.Fatal("note became an instruction")
	}
}

func TestWorkspaceScope(t *testing.T) {
	h := setup(t)
	w := localImport(t, h)
	s := current(t, h, demo)
	c := s.Cases[0]
	if s.Count != 8 || c.Host != "LAB-01" || len(c.Alerts) != 3 {
		t.Fatal("demo changed after local import")
	}
	var detail struct{ Event model.Event }
	perform(t, h, request(t, demo, "GET", "events/detail?id=e06", nil), &detail)
	if detail.Event.Workspace != demo || detail.Event.Host != "LAB-01" || detail.Event.Attrs["message"] != nil {
		t.Fatal("same-ID lookup crossed workspaces")
	}
	reject(t, h, request(t, demo, "GET", "events/detail?id=other", nil))
	reject(t, h, request(t, w, "GET", "events/detail?id=e08", nil))
	reject(t, h, request(t, w, "GET", "cases/"+c.ID+"/replay", nil))
	reject(t, h, request(t, w, "PATCH", "cases/"+c.ID, object{"version": c.Version, "owner": "foreign"}))
	reject(t, h, request(t, w, "POST", "preview", object{"case_id": c.ID, "rule": s.RuleB}))
	reject(t, h, request(t, demo, "POST", "imports", object{"append": true, "source": s.Cases[0].Source, "data": `{"id":"extra","ts":"2026-03-10T09:00:00Z","kind":"login"}`}))
	reject(t, h, request(t, w, "GET", "events?workspace="+demo, nil))
	var results struct{ Events []model.Event }
	perform(t, h, request(t, demo, "GET", "events?q=local-only-marker", nil), &results)
	if len(results.Events) != 0 {
		t.Fatal("cross-workspace search result")
	}
	perform(t, h, request(t, w, "GET", "events?q=local-only-marker", nil), &results)
	if len(results.Events) != 1 || results.Events[0].Workspace != w {
		t.Fatal("expected scoped local result")
	}
	fresh := current(t, h, demo)
	if fresh.Cases[0].Version != c.Version || fresh.Cases[0].Owner != "" || fresh.Count != 8 {
		t.Fatal("denied write changed demo")
	}
}

func TestRegressionScope(t *testing.T) {
	h := setup(t)
	w := localImport(t, h)
	s := current(t, h, demo)
	c := s.Cases[0]
	var p app.Preview
	perform(t, h, request(t, demo, "POST", "preview", object{"case_id": c.ID, "rule": s.RuleB}), &p)
	test := app.Test{CaseID: c.ID, Rule: s.RuleB, Positive: []string{"e06"}, Negative: []string{"other"}, Snapshot: p.Candidate.Snapshot}
	reject(t, h, request(t, demo, "POST", "tests", test))
	test.Negative = []string{"e03", "e04"}
	reject(t, h, request(t, w, "POST", "tests", test))
	stale := test
	stale.Snapshot = "out-of-date"
	reject(t, h, request(t, demo, "POST", "tests", stale))
	if len(current(t, h, demo).Tests) != 0 {
		t.Fatal("invalid expectation persisted")
	}
	var saved app.Test
	perform(t, h, request(t, demo, "POST", "tests", test), &saved)
	if saved.ID == "" {
		t.Fatal("missing test ID")
	}
	run := "tests/" + saved.ID + "/run"
	reject(t, h, request(t, w, "POST", run, object{}))
	reject(t, h, request(t, w, "POST", "bundles/preview", object{"id": saved.ID}))
	var exported struct{ Data string }
	perform(t, h, request(t, demo, "POST", "bundles/preview", object{"id": saved.ID}), &exported)
	if !json.Valid([]byte(exported.Data)) || strings.Contains(exported.Data, "LAB-01") || strings.Contains(exported.Data, "demo-analyst") {
		t.Fatal("expected scoped, sanitized bundle")
	}
	var result app.Result
	perform(t, h, request(t, demo, "POST", run, object{}), &result)
	if !result.Pass || !slices.Equal(result.Matches, []string{"e06"}) || len(current(t, h, w).Tests) > 0 {
		t.Fatal("regression not isolated")
	}
}
