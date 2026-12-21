package bundle

import (
	"bytes"
	"maps"
	"slices"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

func TestPortableReplay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edges  int
		change func(*Case)
	}{
		{"control", 5, func(*Case) {}},
		{"exit", 3, func(c *Case) {
			addExit(c, "e09", "2026-03-10T09:00:43Z")
		}},
		{"tied parent", 5, func(c *Case) {
			c.Events[5].ID = "a-parent"
			c.Events[5].TS = c.Events[4].TS
		}},
		{"exit between tied artifacts", 4, func(c *Case) {
			c.Events[7].TS = c.Events[6].TS
			addExit(c, "e07-private-exit", c.Events[6].TS)
		}},
		{"same image and time", 5, func(c *Case) {
			c.Events[2].ID = "z-private-first"
			c.Events[3].ID = "a-private-second"
			c.Events[3].TS = c.Events[2].TS
			c.Negative = []string{c.Events[2].ID, c.Events[3].ID}
		}},
		{"mixed IDs at one timestamp", 5, func(c *Case) {
			// Exercise prefix ties, ID lengths, and input names resembling
			// generated aliases, including an ID in the positive labels.
			for i, id := range []string{"event-00002", "a-private-ancestor", "e000001", "e01",
				"e01-private-z-child", "e01-private-parent", "event-00001", "e010"} {
				c.Events[i].ID, c.Events[i].TS = id, c.Events[0].TS
			}
			c.Positive = []string{c.Events[4].ID}
			c.Negative = []string{c.Events[2].ID, c.Events[3].ID}
		}},
		{"PID reused after exit", 4, func(c *Case) {
			// A late file refers to the old instance. Only the DNS query
			// belongs to the next instance with the same numeric PID.
			c.Events[4].Attrs["ProcessId"] = 3407
			addExit(c, "e09", "2026-03-10T09:00:43Z")
			// An ignored parent must not consume a process alias and
			// renumber the next instance on canonical re-export.
			c.Events[len(c.Events)-1].Parent = "private-unused-parent"
			next := c.Events[4]
			next.ID, next.TS = "e10", "2026-03-10T09:00:44Z"
			next.Parent, next.Proc = "", "private-replacement"
			next.Attrs = map[string]any{"Image": `C:\Lab\LedgerExport.exe`, "ProcessId": 3407}
			c.Events[7].Proc = next.Proc
			c.Events = append(c.Events, next)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sample(t)
			tc.change(&c)
			checkPortableReplay(t, c, tc.edges)
			slices.Reverse(c.Events)
			checkPortableReplay(t, c, tc.edges)
		})
	}
}

func addExit(c *Case, id, stamp string) {
	exit := c.Events[4]
	exit.ID, exit.Kind, exit.TS, exit.Parent = id, "process_exit", stamp, ""
	exit.Attrs = map[string]any{"note": "private-exit-note", "ProcessId": 3407}
	c.Events = append(c.Events, exit)
}

func TestPortableReplayDeviceScope(t *testing.T) {
	c := sample(t)
	// Two devices report the same process ID. Dropping device scope would
	// create a file link at :52, then hide it again at :53 due to ambiguity.
	for _, row := range []struct{ id, stamp, device, kind string }{
		{"e10", "51", "private-device-one", "process_start"},
		{"e11", "52", "private-device-two", "file_create"},
		{"e12", "53", "private-device-two", "process_start"},
	} {
		e := c.Events[1]
		e.ID, e.TS, e.Kind = row.id, "2026-03-10T09:00:"+row.stamp+"Z", row.kind
		e.Product, e.Proc = "bluesoc-endpoint", "private-process"
		e.Attrs = map[string]any{"device_id": row.device}
		c.Events = append(c.Events, e)
	}
	if data, err := Export(c); err != nil {
		if data != nil || err.Error() == "" {
			t.Fatal("expected a diagnostic and no data for unsupported scope")
		}
		return
	}
	checkPortableReplay(t, c, 5)
}

func replayTriggers(t *testing.T, events []model.Event, rule string) []model.Alert {
	t.Helper()
	a, err := detect.Parse(rule)
	if err != nil {
		t.Fatal(err)
	}
	var alerts []model.Alert
	for _, e := range events {
		if a.Eval(e).Match {
			alerts = append(alerts, model.Alert{EventID: e.ID, RuleID: a.ID, Revision: a.Digest})
		}
	}
	return alerts
}

func checkPortableReplay(t *testing.T, original Case, wantEdges int) {
	t.Helper()
	data := exported(t, original)
	for _, marker := range []string{"private-", "a-parent", "reports.example.invalid", "summary.csv", "Lab", "p5", "ProcessId"} {
		if bytes.Contains(data, []byte(marker)) {
			t.Errorf("found private marker %q", marker)
		}
	}
	reopened, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, exported(t, reopened)) {
		t.Error("re-export changed the canonical representation")
	}
	if len(original.Events) != len(reopened.Events) {
		t.Fatal("event count changed")
	}
	// The wire array follows frozen input order. No label, image, time
	// or private identifier is needed to recover the bijection in this test.
	ids, used := map[string]string{}, map[string]bool{}
	nodeIDs := map[string]string{}
	cuts := map[string]bool{"": true}
	for i, e := range original.Events {
		id := reopened.Events[i].ID
		if id == "" || used[id] {
			t.Fatalf("invalid pseudonym %q", id)
		}
		ids[e.ID], used[id] = id, true
		if exit := reopened.Events[i]; e.Kind == "process_exit" && (exit.Parent != "" || len(exit.Attrs) != 0) {
			t.Error("exit carried unrelated details")
		}
		nodeIDs["event-"+e.ID] = "event-" + id
		stamp, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil {
			t.Fatal(err)
		}
		cuts[e.TS], cuts[stamp.Add(-time.Nanosecond).Format(time.RFC3339Nano)] = true, true
	}
	sameID := func(x, y string) bool { return ids[x] == y }
	if !slices.EqualFunc(original.Positive, reopened.Positive, sameID) ||
		!slices.EqualFunc(original.Negative, reopened.Negative, sameID) {
		t.Error("test labels changed")
	}
	sameTrigger := func(a, b model.Alert) bool { return sameID(a.EventID, b.EventID) }
	if !slices.EqualFunc(replayTriggers(t, original.Events, original.B), replayTriggers(t, reopened.Events, reopened.B), sameTrigger) {
		t.Error("candidate matches changed")
	}
	left, right := replayTriggers(t, original.Events, original.A), replayTriggers(t, reopened.Events, reopened.A)
	for _, cut := range slices.Sorted(maps.Keys(cuts)) {
		before := investigate.Snapshot(original.Events, left, cut)
		after := investigate.Snapshot(reopened.Events, right, cut)
		if cut == "" {
			t.Logf("edges %d -> %d", len(before.Edges), len(after.Edges))
			if len(before.Edges) != wantEdges {
				t.Fatalf("fixture expected %d edges", wantEdges)
			}
		}
		if !slices.EqualFunc(before.Events, after.Events, func(a, b model.Event) bool {
			return ids[a.ID] == b.ID && a.Kind == b.Kind && a.TS == b.TS
		}) {
			t.Errorf("event order or kind changed at %q", cut)
		}
		if !slices.EqualFunc(before.Alerts, after.Alerts, sameTrigger) {
			t.Errorf("alert triggers changed at %q", cut)
		}
		// Display labels and claim text intentionally contain redacted values.
		if !slices.EqualFunc(before.Nodes, after.Nodes, func(a, b investigate.Node) bool {
			return nodeIDs[a.ID] == b.ID && ids[a.EventID] == b.EventID && a.Kind == b.Kind
		}) {
			t.Errorf("nodes changed at %q", cut)
		}
		for i, e := range before.Edges {
			before.Edges[i].From, before.Edges[i].To, before.Edges[i].EventID = nodeIDs[e.From], nodeIDs[e.To], ids[e.EventID]
		}
		if !slices.Equal(before.Edges, after.Edges) {
			t.Errorf("edges changed at %q: %d -> %d", cut, len(before.Edges), len(after.Edges))
		}
		if !slices.EqualFunc(before.Findings, after.Findings, func(a, b investigate.Finding) bool {
			return slices.EqualFunc(a.EventIDs, b.EventIDs, sameID)
		}) {
			t.Errorf("evidence citations changed at %q", cut)
		}
	}
}
