package app

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleci"
	"bluesoc/internal/ruleimpact"
	"go.yaml.in/yaml/v3"
)

// One independent JSONL import, deliberately out of order. The two tied
// observations spell the same instant with different offsets. The last
// observation is one nanosecond past the editor's whole-second upper bound.
func TestImpactHistoryAndReviewedCLI(t *testing.T) {
	const base = `title: Night shift
id: dispatch.window-17
logsource:
  product: dockpilot
  category: process_creation
detection:
  transfer:
    job.name|startswith: Harbor
  condition: transfer
`
	const raw = `{"id":"sent-ø","ts":"2026-01-01T01:00:01+01:00","kind":"process_start","job.name":"harbor-final","rack.code":"BLÅ","units":7}
{"id":"tie-z","ts":"2025-12-31T17:00:00.123456789-07:00","kind":"process_start","job.name":"Quay-B","rack.code":"mid-BLÅ","units":7}
{"id":"prior","ts":"2025-12-31T23:59:59Z","kind":"process_start","job.name":"Harbor-A","units":7}
{"id":"after","ts":"2026-01-01T00:00:01.000000001Z","kind":"process_start","job.name":"quay-next","rack.code":"jade","units":7}
{"id":"tie-a","ts":"2026-01-01T05:30:00.123456789+05:30","kind":"process_start","job.name":"HARBOR-C","rack.code":"jade-9","units":7}
{"id":"hold-3","ts":"2026-01-01T00:00:00Z","kind":"process_start","job.name":"Harbor-D","rack.code":"red","units":7}
`
	good := strings.Replace(base, "startswith: Harbor", "startswith: [Harbor, Quay]\n    rack.code|contains: [jade, blå]", 1)
	bad := strings.Replace(good, "[jade, blå]", "red", 1)
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "review.db"), Seed{A: base, B: good, Data: raw}, false)
	projectionCheck(t, err)
	defer s.DB.Close()
	projectionCheck(t, s.Bootstrap(t.Context()))
	var imported struct {
		Workspace string
		Summary   struct{ Accepted, Invalid int }
	}
	fileAPI(t, s, Demo, "POST", "imports", obj{
		"data": raw, "source": "dock-b", "product": "DockPilot", "host": "north",
	}, "", 200, &imported)
	w := imported.Workspace
	if imported.Summary.Accepted != 6 || imported.Summary.Invalid != 0 || w == "" || w == Demo {
		t.Fatal("expected all six rows in a separate workspace")
	}
	var state struct{ Cases []model.Case }
	fileAPI(t, s, w, "GET", "state", nil, "", 200, &state)
	i := slices.IndexFunc(state.Cases, func(c model.Case) bool { return slices.Contains(c.EventIDs, "sent-ø") })
	if i < 0 || len(state.Cases) != 2 {
		t.Fatal("expected separate cases on either side of midnight UTC")
	}
	id := state.Cases[i].ID
	var preview Preview
	fileAPI(t, s, w, "POST", "preview", obj{"case_id": id, "rule": good}, "", 200, &preview)
	saved := Test{CaseID: id, Rule: good, Snapshot: preview.Candidate.Snapshot, Positive: []string{"sent-ø"}, Negative: []string{"hold-3"}}
	fileAPI(t, s, w, "POST", "tests", saved, "", 200, &saved)
	// Reconstruct both snapshot hashes from the six detail responses in
	// known UTC and ID order. Only the offline receipt clock is fixed.
	var live, offline []model.Event
	for _, key := range []string{"prior", "hold-3", "tie-a", "tie-z", "sent-ø", "after"} {
		var row struct{ Event model.Event }
		fileAPI(t, s, w, "GET", "events/detail?id="+url.QueryEscape(key), nil, "", 200, &row)
		if row.Event.ID != key || row.Event.Observed != row.Event.Ingested {
			t.Fatal("unexpected normalized identity or observation clock")
		}
		live = append(live, row.Event)
		row.Event.Observed, row.Event.Ingested = "1970-01-01T00:00:00Z", "1970-01-01T00:00:00Z"
		offline = append(offline, row.Event)
	}
	cli := func(t *testing.T, draft, from, to string, want int) ruleimpact.Report {
		t.Helper()
		manifest, err := yaml.Marshal(obj{
			"schema": "blue-soc-rules/1", "name": "midnight", "disclosure": "reviewed", "coverage": "complete",
			"workspace": w, "source": "dock-b", "product": "DockPilot", "host": "north", "from": from, "to": to,
			"rows": 6, "events_sha256": hash(raw), "events": raw, "base": base, "candidate": good,
			"positive": saved.Positive, "negative": saved.Negative,
		})
		projectionCheck(t, err)
		suite, rule := filepath.Join(dir, "midnight.yaml"), filepath.Join(dir, "draft.yml")
		projectionCheck(t, os.WriteFile(suite, manifest, 0600))
		projectionCheck(t, os.WriteFile(rule, []byte(draft), 0600))
		var stdout, stderr bytes.Buffer
		code := ruleci.Run(t.Context(), []string{"test", "--suite", suite, "--rule", rule, "--format", "json"}, &stdout, &stderr)
		var out struct {
			Schema, Status, Error string
			Suites                []ruleimpact.Report
		}
		if code != want || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &out) != nil || out.Schema != "blue-soc-rules-result/1" {
			t.Fatalf("unexpected CLI result, exit %d want %d", code, want)
		}
		for _, field := range []string{`"expected"`, `"actual"`, "Harbor", "Quay", "jade", "mid-BLÅ", "draft.yml"} {
			if strings.Contains(stdout.String(), field) {
				t.Fatal("unexpected predicate value or filename in CI output")
			}
		}
		if out.Status == "error" && out.Error != "" && len(out.Suites) == 0 {
			return ruleimpact.Report{}
		}
		if len(out.Suites) != 1 || out.Status != out.Suites[0].Status || out.Error != "" {
			t.Fatal("inconsistent CLI result envelope")
		}
		return out.Suites[0]
	}

	const start, end = "2025-12-31T23:59:59.000Z", "2026-01-01T00:00:01.000Z"
	const offsetStart, offsetEnd = "2026-01-01T05:29:59+05:30", "2025-12-31T17:00:01-07:00"
	const midnight = "2026-01-01T00:00:00.000Z"
	for _, tc := range []struct {
		name, rule, from, to, suiteFrom, suiteTo string
		first, until, exit                       int
		limit                                    string
	}{
		{"overnight", good, start, end, offsetStart, offsetEnd, 0, 5, 0, ""},
		{"wrong rack", bad, start, end, offsetStart, offsetEnd, 0, 5, 1, ""},
		{"open start", good, "", end, offsetStart, offsetEnd, 0, 5, 0, ""},
		{"open end", good, midnight, "", midnight, live[5].TS, 1, 6, 0, ""},
		{"omit positive", bad, "", midnight, offsetStart, midnight, 0, 2, 2, "expectations_outside_range"},
		{"omit exclusion", good, end, end, offsetEnd, offsetEnd, 4, 5, 2, "expectations_outside_range"},
		{"unavailable field", strings.Replace(good, "rack.code", "rack.alias", 1), start, end, start, end, 0, 5, 2, "candidate_field_missing"},
		{"numeric attribute", strings.Replace(good, "rack.code|contains: [jade, blå]", "units: '7'", 1), start, end, start, end, 0, 5, 2, "candidate_field_not_string"},
		{"other product", strings.Replace(good, "dockpilot", "portlog", 1), start, end, start, end, 0, 5, 2, "candidate_source_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := runImpact(t, s, w, impactRequest{CaseID: id, Scope: "history", Rule: tc.rule, From: tc.from, To: tc.to})
			cmd := cli(t, tc.rule, tc.suiteFrom, tc.suiteTo, tc.exit)
			r := v.Report
			if r.Status != []string{ruleimpact.Pass, ruleimpact.Regression, ruleimpact.InsufficientData}[tc.exit] ||
				r.Snapshot != hash(encode(live[tc.first:tc.until])) || cmd.Snapshot != hash(encode(offline[tc.first:tc.until])) ||
				len(v.Tests) != 1 || v.Tests[0].ID != saved.ID || v.Tests[0].Snapshot != saved.Snapshot {
				t.Fatal("unexpected outcome, ordered input or frozen test")
			}
			if tc.exit == 0 {
				if v.Action != "copy" || v.Token == "" || !v.Tests[0].Pass {
					t.Fatal("complete check did not permit a reviewed copy")
				}
			} else if v.Action != "inspect" || v.Token != "" {
				t.Fatal("an incomplete or failing check offered confirmation")
			}
			if tc.limit != "" && !slices.Equal(cmd.Limitations, []string{tc.limit}) {
				t.Fatal("unexpected coverage reason")
			}
			// The UI additionally reruns the saved case, even for a narrower
			// history window. One offline suite has no secondary test set.
			if strings.HasPrefix(tc.limit, "candidate_") {
				if !slices.Equal(r.Limitations, []string{tc.limit, "saved_test_incomplete"}) || v.Tests[0].Status != ruleimpact.InsufficientData {
					t.Fatal("missing coverage of the independent saved test")
				}
				r.Limitations = r.Limitations[:1]
			}
			if tc.name == "omit positive" && (!slices.Equal(r.Unexpected, saved.Negative) || len(r.Missed) != 0 ||
				!slices.Equal(v.Tests[0].Missed, saved.Positive) || v.Tests[0].Status != ruleimpact.Regression) {
				t.Fatal("expected partial history with a separate, fully observed frozen regression")
			}
			if tc.name == "wrong rack" && (!slices.Equal(r.Missed, saved.Positive) || !slices.Equal(r.Unexpected, saved.Negative)) {
				t.Fatal("expected both types of regression")
			}
			if tc.name == "overnight" && (!slices.Equal(r.Retained, []string{"tie-a", "sent-ø"}) ||
				!slices.Equal(r.Added, []string{"tie-z"}) || !slices.Equal(r.Removed, []string{"prior", "hold-3"}) ||
				len(r.Buckets) != 2 || r.Buckets[0].Hour != "2025-12-31T23:00:00Z" || r.Buckets[1].Hour != "2026-01-01T00:00:00Z") {
				t.Fatal("unexpected match sets or UTC buckets")
			}
			r.Snapshot = cmd.Snapshot
			for _, change := range r.Changes {
				for _, predicates := range [][]ruleimpact.Condition{change.Before, change.After} {
					for j := range predicates {
						predicates[j].Expected = ""
					}
				}
			}
			if !reflect.DeepEqual(r, cmd) {
				t.Fatal("API and CLI differ after accounting for receipt clocks, private operands and independent tests")
			}
		})
	}

	var before, after []impactSummary
	fileAPI(t, s, w, "GET", "rule-impact", nil, "", 200, &before)
	for _, tc := range []struct{ name, rule, from, to string }{
		{"operator", strings.Replace(good, "|contains", "|regex", 1), start, end},
		{"numeric comparison", strings.Replace(good, "rack.code|contains: [jade, blå]", "units|gte: '7'", 1), start, end},
		{"numeric literal", strings.Replace(good, "rack.code|contains: [jade, blå]", "units: 7", 1), start, end},
		{"wildcard", strings.Replace(good, "Harbor", "Harbor*", 1), start, end},
		{"expression", strings.Replace(good, "condition: transfer", "condition: transfer or other", 1), start, end},
		{"category", strings.Replace(good, "process_creation", "parcel_update", 1), start, end},
		{"different rule", strings.Replace(good, "window-17", "window-18", 1), start, end},
		{"no zone", good, "2025-12-31T23:59:59", end},
		{"reversed bounds", good, end, start},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := impactRequest{CaseID: id, Scope: "history", Rule: tc.rule, From: tc.from, To: tc.to}
			fileAPI(t, s, w, "POST", "rule-impact", in, "", 400, nil)
			if report := cli(t, tc.rule, tc.from, tc.to, 2); report.Status != "" {
				t.Fatal("invalid syntax or bounds produced an offline verdict")
			}
		})
	}
	fileAPI(t, s, w, "GET", "rule-impact", nil, "", 200, &after)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("a rejected comparison changed saved review history")
	}
}
