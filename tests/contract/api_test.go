// Package contract_test freezes the JSON seen by the Lite TypeScript client.
// Keep these independent of the service's model and response structs. A field
// rename or a null where the client expects an array must break this test.
package contract_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/app"
)

type object = map[string]any

type event struct {
	ID         string         `json:"id"`
	Workspace  string         `json:"workspace"`
	Source     string         `json:"source"`
	Host       string         `json:"host"`
	Product    string         `json:"product"`
	User       string         `json:"user"`
	TS         string         `json:"ts"`
	Observed   string         `json:"observed"`
	Ingested   string         `json:"ingested"`
	OriginalTS string         `json:"original_ts"`
	Kind       string         `json:"kind"`
	Proc       string         `json:"proc"`
	Parent     string         `json:"parent"`
	Attrs      map[string]any `json:"attrs"`
	Hash       string         `json:"hash"`
	Locator    string         `json:"locator"`
	Schema     int            `json:"schema"`
}

type alert struct {
	ID       string `json:"id"`
	EventID  string `json:"event_id"`
	RuleID   string `json:"rule_id"`
	Revision string `json:"revision"`
	Reason   string `json:"reason"`
}

type incident struct {
	ID          string   `json:"id"`
	Workspace   string   `json:"workspace"`
	Source      string   `json:"source"`
	Host        string   `json:"host"`
	User        string   `json:"user"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Alerts      []alert  `json:"alerts"`
	EventIDs    []string `json:"event_ids"`
	Version     int      `json:"version"`
	Owner       string   `json:"owner"`
	Disposition string   `json:"disposition"`
	Notes       []string `json:"notes"`
}

type savedTest struct {
	ID       string   `json:"id"`
	CaseID   string   `json:"case_id"`
	Rule     string   `json:"rule"`
	Positive []string `json:"positive"`
	Negative []string `json:"negative"`
	Snapshot string   `json:"snapshot"`
}

type summary struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
	Conflicts  int `json:"conflicts"`
	Invalid    int `json:"invalid"`
	Issues     []struct {
		Line    int    `json:"line"`
		Kind    string `json:"kind"`
		Message string `json:"message"`
	} `json:"issues"`
}

type state struct {
	FleetWorkspace string      `json:"fleet_workspace"`
	Profile        string      `json:"profile"`
	Actor          string      `json:"actor"`
	LocalModel     string      `json:"local_model"`
	ActiveDigest   string      `json:"active_digest"`
	CanCreate      bool        `json:"can_create"`
	Minutes        int         `json:"minutes"`
	Role           string      `json:"role"`
	Workspace      string      `json:"workspace"`
	Workspaces     []string    `json:"workspaces"`
	Source         string      `json:"source"`
	Cases          []incident  `json:"cases"`
	Count          int         `json:"count"`
	Title          string      `json:"title"`
	A              string      `json:"rule_a"`
	B              string      `json:"rule_b"`
	Tests          []savedTest `json:"tests"`
	Summary        summary     `json:"summary"`
}

type page struct {
	Events []event `json:"events"`
	Next   string  `json:"next"`
}

type view struct {
	Events []event `json:"events"`
	Alerts []alert `json:"alerts"`
	Nodes  []struct {
		ID      string `json:"id"`
		Label   string `json:"label"`
		Kind    string `json:"kind"`
		EventID string `json:"event_id"`
	} `json:"nodes"`
	Edges []struct {
		From    string `json:"from"`
		To      string `json:"to"`
		Reason  string `json:"reason"`
		EventID string `json:"event_id"`
	} `json:"edges"`
	Findings []struct {
		Claim    string   `json:"claim"`
		EventIDs []string `json:"event_ids"`
	} `json:"findings"`
}

type trace struct {
	Match      bool   `json:"match"`
	Reason     string `json:"reason"`
	Predicates []struct {
		Field    string `json:"field"`
		Op       string `json:"op"`
		Expected string `json:"expected"`
		Actual   string `json:"actual"`
		State    string `json:"state"`
	} `json:"predicates"`
}

type evaluation struct {
	Matches  []string         `json:"matches"`
	Traces   map[string]trace `json:"traces"`
	Digest   string           `json:"digest"`
	Engine   string           `json:"engine"`
	Mapping  string           `json:"mapping"`
	Snapshot string           `json:"snapshot"`
	At       string           `json:"at"`
}

type preview struct {
	Base      evaluation `json:"base"`
	Candidate evaluation `json:"candidate"`
	Removed   []string   `json:"removed"`
	Retained  []string   `json:"retained"`
	Added     []string   `json:"added"`
}

type revision struct {
	Digest string `json:"digest"`
	Stamp  string `json:"stamp"`
	Rule   string `json:"rule"`
}

type comparison struct {
	Snapshot  string   `json:"snapshot"`
	Digest    string   `json:"digest"`
	Active    []string `json:"active"`
	Candidate []string `json:"candidate"`
}

type imported struct {
	Workspace string  `json:"workspace"`
	Summary   summary `json:"summary"`
}

type problem struct {
	Error string `json:"error"`
}

const host = "127.0.0.1:8129"
const demo = "demo-third-export"

func setup(t *testing.T) http.Handler {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := app.Open(filepath.Join(t.TempDir(), "contract.db"), app.Seed{
		Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml"),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s.Handler(host, http.NotFoundHandler())
}

// Reject null collections, including nested predicates and empty snapshots.
// Attribute values are deliberately opaque and can themselves be JSON null.
func nonNull(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			nonNull(t, path+"."+v.Type().Field(i).Name, v.Field(i))
		}
	case reflect.Slice:
		if v.IsNil() {
			t.Fatalf("%s: expected array, got null", path)
		}
		for i := 0; i < v.Len(); i++ {
			nonNull(t, fmt.Sprintf("%s[%d]", path, i), v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			t.Fatalf("%s: expected object, got null", path)
		}
		for _, key := range v.MapKeys() {
			nonNull(t, path+"."+key.String(), v.MapIndex(key))
		}
	}
}

func call[T any](t *testing.T, h http.Handler, w, path string, data object, status int, match string) T {
	t.Helper()
	var body bytes.Buffer
	method := "GET"
	if data != nil {
		method = "POST"
		if err := json.NewEncoder(&body).Encode(data); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://"+host+"/api/v1/"+path, &body)
	req.Header.Set("X-Workspace", w)
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	if match != "" {
		req.Header.Set("If-Match", match)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != status || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s %s: expected JSON %d, got %d: %.256s", method, path, status, rec.Code, rec.Body.String())
	}
	var result T
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	nonNull(t, path, reflect.ValueOf(result))
	// JSON decoding alone accepts missing keys, wrong casing and extra keys.
	// Compare the wire value against the independent typed round trip.
	typed, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if json.Unmarshal(rec.Body.Bytes(), &got) != nil || json.Unmarshal(typed, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: field mismatch for %T, got %.1024s, expected %.1024s", path, result, rec.Body.String(), typed)
	}
	return result
}

func get[T any](t *testing.T, h http.Handler, w, path string) T {
	t.Helper()
	return call[T](t, h, w, path, nil, 200, "")
}

func TestStateEventsAndReplay(t *testing.T) {
	h := setup(t)
	s := get[state](t, h, demo, "state")
	if s.ActiveDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(s.A))) || s.Role != "local" || !s.CanCreate {
		t.Fatal("wrong workspace capabilities or active revision")
	}
	if len(s.Cases) != 1 || s.Count != 8 || s.Summary.Accepted != 8 || len(s.Tests) != 0 || s.Workspace != demo {
		t.Fatal("unexpected demo state")
	}
	c := s.Cases[0]
	if len(c.Alerts) != 3 || len(c.EventIDs) != 8 || len(c.Notes) != 0 {
		t.Fatal(c)
	}
	all := get[page](t, h, demo, "events")
	replay := "cases/" + url.PathEscape(c.ID) + "/replay"
	full := get[view](t, h, demo, replay)
	if !reflect.DeepEqual(full.Events, all.Events) || !reflect.DeepEqual(full.Alerts, c.Alerts) ||
		len(full.Nodes) != 7 || len(full.Edges) != 5 || len(full.Findings) == 0 {
		t.Fatal("full replay disagrees with timeline or graph")
	}
	for i, e := range full.Events {
		if e.Workspace != demo || e.ID != c.EventIDs[i] || len(e.Hash) != 64 || e.Schema != 1 {
			t.Fatal(e)
		}
	}
	empty := get[view](t, h, demo, replay+"?until=2026-03-10T08:59:59Z")
	if len(empty.Events)+len(empty.Alerts)+len(empty.Nodes)+len(empty.Edges)+len(empty.Findings) != 0 {
		t.Fatal("future data in empty snapshot")
	}
	missing := get[page](t, h, demo, "events?id=absent")
	if len(missing.Events) != 0 || missing.Next != "" {
		t.Fatal(missing)
	}
}

func TestPreviewAndRegression(t *testing.T) {
	h := setup(t)
	s := get[state](t, h, demo, "state")
	c := s.Cases[0]
	req := object{"case_id": c.ID, "rule": s.B}
	p := call[preview](t, h, demo, "preview", req, 200, "")
	if !slices.Equal(p.Base.Matches, []string{"e03", "e04", "e06"}) || !slices.Equal(p.Candidate.Matches, []string{"e06"}) ||
		!slices.Equal(p.Removed, []string{"e03", "e04"}) || !slices.Equal(p.Retained, p.Candidate.Matches) || len(p.Added) != 0 ||
		p.Base.Snapshot != p.Candidate.Snapshot || len(p.Base.Snapshot) != 64 || len(p.Candidate.Traces) != 8 {
		t.Fatal("invalid preview")
	}
	if len(p.Candidate.Traces["e06"].Predicates) != 2 || len(p.Candidate.Traces["e01"].Predicates) != 0 {
		t.Fatal("missing trace information")
	}
	missed := call[preview](t, h, demo, "preview", object{"case_id": c.ID, "rule": strings.ReplaceAll(s.B, "SheetViewer.exe", "Other.exe")}, 200, "")
	if len(missed.Candidate.Matches)+len(missed.Retained)+len(missed.Added) != 0 {
		t.Fatal("expected empty candidate")
	}
	req["snapshot"] = p.Candidate.Snapshot
	req["positive"] = p.Retained
	req["negative"] = p.Removed
	saved := call[savedTest](t, h, demo, "tests", req, 200, "")
	if saved.ID == "" || saved.CaseID != c.ID || saved.Rule != s.B || saved.Snapshot != p.Candidate.Snapshot ||
		!slices.Equal(saved.Positive, p.Retained) || !slices.Equal(saved.Negative, p.Removed) {
		t.Fatal(saved)
	}
	req["negative"] = []string{}
	other := call[savedTest](t, h, demo, "tests", req, 200, "")
	after := get[state](t, h, demo, "state")
	if !reflect.DeepEqual(after.Cases, s.Cases) || !reflect.DeepEqual(after.Tests, []savedTest{other, saved}) {
		t.Fatal("preview mutated incidents or lost saved tests")
	}
}

func TestCursorBreaksEqualTimesByID(t *testing.T) {
	h := setup(t)
	var input strings.Builder
	for i := 104; i >= 0; i-- {
		fmt.Fprintf(&input, `{"id":"tie-%03d","ts":"2026-03-11T00:00:00.123456789Z","kind":"login"}`+"\n", i)
	}
	input.WriteString("malformed\n")
	w := call[imported](t, h, demo, "imports", object{"data": input.String(), "source": "synthetic", "host": "test"}, 200, "").Workspace
	s := get[state](t, h, w, "state")
	if len(s.Cases) != 0 || s.Count != 105 || s.Summary.Invalid != 1 || len(s.Summary.Issues) != 1 || s.Summary.Issues[0].Line != 106 {
		t.Fatal("expected no incidents and one line error")
	}
	first := get[page](t, h, w, "events")
	second := get[page](t, h, w, "events?cursor="+url.QueryEscape(first.Next))
	if len(first.Events) != 100 || first.Next != "tie-099" || len(second.Events) != 5 || second.Next != "" {
		t.Fatal("cursor page sizes or next token changed")
	}
	for i, e := range slices.Concat(first.Events, second.Events) {
		if e.ID != fmt.Sprintf("tie-%03d", i) || e.Workspace != w {
			t.Fatalf("incorrect row at %d: %s", i, e.ID)
		}
	}
}

func TestRevisionCopy(t *testing.T) {
	h := setup(t)
	s := get[state](t, h, demo, "state")
	revisions := get[[]revision](t, h, demo, "revisions")
	if len(revisions) != 2 || revisions[0].Rule != s.B || revisions[1].Rule != s.A {
		t.Fatal("expected two initial revisions")
	}
	cmp := call[comparison](t, h, demo, "revisions", object{"rule": s.B}, 200, "")
	if cmp.Digest != revisions[0].Digest || !slices.Equal(cmp.Candidate, []string{"e06"}) || len(cmp.Active) != 3 {
		t.Fatal(cmp)
	}
	req := object{"rule": s.B, "snapshot": "stale", "activate": true}
	stale := call[problem](t, h, demo, "revisions", req, 409, cmp.Digest)
	req["snapshot"] = cmp.Snapshot
	wrong := call[problem](t, h, demo, "revisions", req, 400, revisions[1].Digest)
	if stale.Error == "" || wrong.Error == "" || !reflect.DeepEqual(s, get[state](t, h, demo, "state")) {
		t.Fatal("rejected promotions changed state or omitted errors")
	}
	copied := call[struct {
		comparison
		Workspace string `json:"workspace"`
	}](t, h, demo, "revisions", req, 200, cmp.Digest)
	if copied.Workspace == demo || !reflect.DeepEqual(copied.comparison, cmp) {
		t.Fatal("activation must copy the exact preview")
	}
	dest := get[state](t, h, copied.Workspace, "state")
	original := get[state](t, h, demo, "state")
	if dest.A != s.B || dest.B != s.A || len(dest.Cases) != 1 || len(dest.Cases[0].Alerts) != 1 || dest.Cases[0].Alerts[0].EventID != "e06" ||
		!reflect.DeepEqual(original.Cases, s.Cases) || original.A != s.A {
		t.Fatal("activation lost workspace isolation")
	}
}
