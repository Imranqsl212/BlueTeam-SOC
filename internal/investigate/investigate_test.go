package investigate

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

func event(id, ts, kind, proc, parent string) model.Event {
	return model.Event{Workspace: "w", Source: "s", Host: "machine", User: "person",
		ID: id, TS: "2026-03-10T" + ts, Kind: kind, Proc: proc, Parent: parent}
}

func alert(id string) model.Alert {
	return model.Alert{EventID: id, ID: "alert-" + id, RuleID: "rule", Revision: "A"}
}

func exercise() ([]model.Event, []model.Alert) {
	events := []model.Event{
		event("e01", "09:00:00Z", "login", "", ""),
		event("e02", "09:00:05Z", "process_start", "p1", ""),
		event("e03", "09:00:10Z", "process_start", "p2", "p1"),
		event("e04", "09:00:20Z", "process_start", "p3", "p1"),
		event("e06", "09:00:40Z", "process_start", "p5", "p4"),
		event("e05", "09:00:30Z", "process_start", "p4", ""),
		event("e07", "09:00:45Z", "file_create", "p5", ""),
		event("e08", "09:00:50Z", "dns_query", "p5", ""),
	}
	events[4].Attrs = map[string]any{"Image": "C:\\Lab\\LedgerExport.exe"}
	events[5].Attrs = map[string]any{"Image": "C:\\Lab\\SheetViewer.exe"}
	events[6].Attrs = map[string]any{"path": "C:\\Lab\\summary.csv"}
	events[7].Attrs = map[string]any{"domain": "reports.example.invalid"}
	return events, []model.Alert{alert("e06"), alert("e04"), alert("e03")}
}

func TestGroup(t *testing.T) {
	events, alerts := exercise()
	got := Group(events, alerts)
	if len(got) != 1 {
		t.Fatal(got)
	}
	c := got[0]
	if c.Start != "2026-03-10T09:00:00Z" || c.End != "2026-03-10T09:05:00Z" ||
		strings.Join(c.EventIDs, " ") != "e01 e02 e03 e04 e05 e06 e07 e08" ||
		len(c.Alerts) != 3 || c.Alerts[0].EventID != "e03" || c.Alerts[2].EventID != "e06" {
		t.Fatal(c)
	}
	slices.Reverse(events)
	if !reflect.DeepEqual(got, Group(events, append(alerts, alert("e03")))) {
		t.Fatal("retry or arrival order altered group")
	}
	if partial := Group(events[3:], alerts); len(partial) != 1 || partial[0].ID != c.ID {
		t.Fatal("late context changed group identity")
	}
}

func TestFixedBucketsAndIsolation(t *testing.T) {
	events := []model.Event{
		event("earlier", "11:04:59.999999999+02:00", "login", "", ""),
		event("next", "09:05:00Z", "login", "", ""),
		event("later", "09:05:00.000000001Z", "login", "", ""),
		event("a", "09:05:00Z", "login", "", ""),
	}
	alerts := []model.Alert{alert("next"), alert("earlier")}
	c := Group(events, alerts)
	if len(c) != 2 || c[0].Start != "2026-03-10T09:00:00Z" || c[1].Start != c[0].End ||
		strings.Join(c[0].EventIDs, " ") != "earlier" || strings.Join(c[1].EventIDs, " ") != "a next later" {
		t.Fatal(c)
	}
	for i, field := range []string{"host", "workspace", "user", "source"} {
		e := events[1]
		e.ID = field
		*[]*string{&e.Host, &e.Workspace, &e.User, &e.Source}[i] = "other"
		events = append(events, e)
		alerts = append(alerts, alert(e.ID))
	}
	b := alert("next")
	b.Revision = "B"
	other := alert("next")
	other.RuleID = "another"
	groups := Group(events, append(alerts, b, other))
	if len(groups) != 8 {
		t.Fatal(groups)
	}
	ids := map[string]bool{}
	for _, g := range groups {
		if ids[g.ID] || len(g.Alerts) != 1 || (g.Alerts[0].EventID != "next" && len(g.EventIDs) != 1) {
			t.Fatal(g)
		}
		ids[g.ID] = true
	}
}

func TestReplay(t *testing.T) {
	events, alerts := exercise()
	for _, test := range []struct {
		until                                  string
		events, alerts, nodes, edges, findings int
	}{
		{"2026-03-10T09:00:50Z", 8, 3, 7, 5, 3},
		{"2026-03-10T09:00:42Z", 6, 3, 5, 3, 3},
		{"2026-03-10T09:00:35Z", 5, 2, 4, 2, 2},
		{"2026-03-10T09:00:20Z", 4, 2, 3, 2, 2},
		{"2026-03-10T09:00:19.999999999Z", 3, 1, 2, 1, 1},
		{"2026-03-10T08:00:00Z", 0, 0, 0, 0, 0},
		{"invalid", 0, 0, 0, 0, 0},
	} {
		got := Snapshot(events, alerts, test.until)
		if len(got.Events) != test.events || len(got.Alerts) != test.alerts || len(got.Nodes) != test.nodes ||
			len(got.Edges) != test.edges || len(got.Findings) != test.findings {
			t.Fatalf("%s: %+v", test.until, got)
		}
		b, _ := json.Marshal(got)
		for _, later := range []string{"e01", "e02", "e03", "e04", "e05", "e06", "e07", "e08"}[test.events:] {
			if strings.Contains(string(b), later) {
				t.Fatalf("future %s at %s: %s", later, test.until, b)
			}
		}
		if test.events < 8 && strings.Contains(string(b), "reports.example.invalid") ||
			test.events < 7 && strings.Contains(string(b), "summary.csv") {
			t.Fatal("future artifact", string(b))
		}
	}
	b, _ := json.Marshal(Snapshot(nil, nil, ""))
	if string(b) != `{"events":[],"alerts":[],"nodes":[],"edges":[],"findings":[]}` {
		t.Fatal(string(b))
	}
}

func TestGraphAndEvidence(t *testing.T) {
	events, alerts := exercise()
	v := Snapshot(events, alerts, "")
	if v.Events[4].ID != "e05" || events[4].ID != "e06" {
		t.Fatal("sort or input mutation")
	}
	links := []string{}
	nodes := map[string]string{}
	for _, n := range v.Nodes {
		if nodes[n.ID] != "" {
			t.Fatal("duplicate", n)
		}
		nodes[n.ID] = n.EventID
	}
	for _, e := range v.Edges {
		if nodes[e.To] != e.EventID || e.Reason == "" {
			t.Fatal("unexplained", e)
		}
		links = append(links, nodes[e.From]+"-"+nodes[e.To])
	}
	if strings.Join(links, " ") != "e02-e03 e02-e04 e05-e06 e06-e07 e06-e08" {
		t.Fatal(links)
	}
	f := v.Findings[0]
	if strings.Join(f.EventIDs, " ") != "e05 e06 e07 e08" {
		t.Fatal(f)
	}
	for _, want := range []string{"SheetViewer.exe", "LedgerExport.exe", "summary.csv", "reports.example.invalid",
		"DNS query", "neither a completed connection nor a file transfer", "authorized network or proxy logs"} {
		if !strings.Contains(f.Claim, want) {
			t.Fatal(f)
		}
	}
}

func TestGraphRequiresScopedUniquePriorStart(t *testing.T) {
	parent := event("parent", "09:00:05Z", "process_start", "x", "")
	child := event("child", "09:00:06Z", "process_start", "y", "x")
	otherParent, otherChild := parent, child
	otherParent.ID, otherChild.ID = "otherParent", "otherChild"
	otherParent.Host, otherChild.Host = "other", "other"
	isolated := Snapshot([]model.Event{parent, otherChild}, nil, "")
	if len(isolated.Edges) != 0 {
		t.Fatal(isolated)
	}
	both := Snapshot([]model.Event{otherChild, child, otherParent, parent}, nil, "")
	if len(both.Edges) != 2 || both.Edges[0].From != both.Nodes[1].ID || both.Edges[1].From != both.Nodes[0].ID {
		t.Fatal(both)
	}
	reuse := event("another", "09:00:07Z", "process_start", "x", "")
	ambiguous := []model.Event{parent, child, reuse}
	if len(Snapshot(ambiguous, nil, "").Edges) != 0 || len(Snapshot(ambiguous, nil, child.TS).Edges) != 1 {
		t.Fatal("ambiguous identity or future start leaked")
	}
	if len(Snapshot([]model.Event{child, reuse}, nil, "").Edges) != 0 {
		t.Fatal("joined to later start")
	}
	parent.Proc = ""
	child.Parent = ""
	if len(Snapshot([]model.Event{parent, child}, nil, "").Edges) != 0 {
		t.Fatal("matched missing identity")
	}
}

func TestArtifactWithNoLineageOrPath(t *testing.T) {
	v := Snapshot([]model.Event{
		event("start", "09:00:02Z", "process_start", "unique", "gone"),
		event("write", "09:00:03Z", "file_create", "unique", ""),
	}, nil, "")
	if len(v.Edges) != 1 || v.Nodes[1].Label != "file_create" ||
		len(v.Findings) != 1 || strings.Join(v.Findings[0].EventIDs, " ") != "start write" ||
		strings.Contains(v.Findings[0].Claim, "parent") {
		t.Fatal(v)
	}
}
