package investigate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

func TestSnapshotRequiresVisibleAlertEvidence(t *testing.T) {
	first := event("first", "09:00:00Z", "process_start", "parent", "")
	trigger := event("trigger", "09:00:01Z", "process_start", "child", "parent")
	later := event("later", "09:00:30Z", "login", "", "")
	a := alert(trigger.ID)
	a.EvidenceIDs = []string{first.ID, trigger.ID, later.ID}
	a.Reason = "Forward context marker"
	rows := []model.Event{first, trigger, later}
	v := Snapshot(rows, []model.Alert{a}, trigger.TS)
	data, _ := json.Marshal(v)
	if len(v.Events) != 2 || len(v.Edges) != 1 || len(v.Alerts) != 0 || len(v.Findings) != 0 || strings.Contains(string(data), later.ID) || strings.Contains(string(data), a.Reason) {
		t.Fatal("future-dependent alert or finding escaped cutoff")
	}
	full := Snapshot(rows, []model.Alert{a}, later.TS)
	if len(full.Alerts) != 1 || len(full.Findings) != 1 || !slices.Equal(full.Alerts[0].EvidenceIDs, a.EvidenceIDs) {
		t.Fatal("full evidence did not restore the alert")
	}
	for _, field := range []string{"workspace", "source", "host", "user"} {
		other := later
		switch field {
		case "workspace":
			other.Workspace = "other"
		case "source":
			other.Source = "other"
		case "host":
			other.Host = "other"
		case "user":
			other.User = "other"
		}
		v := Snapshot([]model.Event{first, trigger, other}, []model.Alert{a}, "")
		if len(v.Alerts) != 0 || len(v.Findings) != 0 {
			t.Fatal("off-scope alert evidence", field)
		}
	}
}

func TestSnapshotProcessLifetimeAndEndpointLabels(t *testing.T) {
	start := event("start", "09:00:00Z", "process_start", "instance", "")
	before := event("before", "09:00:01Z", "process_start", "child", "instance")
	exit := event("exit", "09:00:02Z", "process_exit", "instance", "")
	later := event("later", "09:00:03Z", "process_start", "unrelated", "instance")
	rows := []model.Event{later, exit, before, start}
	for i := range rows {
		rows[i].Product = "bluesoc-endpoint"
		rows[i].Attrs = map[string]any{"name": "training-" + rows[i].ID, "device_id": "training-device"}
	}
	v := Snapshot(rows, nil, "")
	if len(v.Edges) != 1 || v.Edges[0].EventID != before.ID {
		t.Fatalf("unexpected link beyond process exit: %+v", v.Edges)
	}
	if len(v.Nodes) != 3 || v.Nodes[0].Label != "training-start" || v.Nodes[1].Label != "training-before" {
		t.Fatalf("missing endpoint process label: %+v", v.Nodes)
	}
	rows[1].Attrs["device_id"] = "replacement"
	v = Snapshot(rows, nil, "")
	if len(v.Edges) != 2 {
		t.Fatal("unrelated exit invalidated a still-visible process")
	}
	rows[0].Attrs["device_id"] = "replacement"
	v = Snapshot(rows, nil, "")
	if len(v.Edges) != 1 || v.Edges[0].EventID != before.ID {
		t.Fatal("graph joined across offline endpoint device IDs")
	}
	rows[3].Attrs["name"] = "<unavailable>"
	if got := Snapshot(rows, nil, "").Nodes[0].Label; got != start.Proc {
		t.Fatal("unavailable name replaced stable process ID")
	}
}

func TestSnapshotAmbiguousTriggerIDFailsClosed(t *testing.T) {
	a := event("same", "09:00:00Z", "login", "", "")
	b := a
	b.Workspace = "other"
	// An alert carries its event ID, but no workspace. Do not attach it
	// twice when a mixed set is supplied to the reconstruction helper.
	rows := []model.Event{a, b}
	if got := Snapshot(rows, []model.Alert{alert("same")}, ""); len(got.Alerts) != 0 {
		t.Fatal("ambiguous event ID duplicated an alert")
	}
	if got := Group(rows, []model.Alert{alert("same")}); len(got) != 0 {
		t.Fatal("one unscoped alert created cases in two workspaces")
	}
}

func TestGroupRequiresUnambiguousScopedEvidence(t *testing.T) {
	prior := event("prior", "09:04:59Z", "login", "", "")
	trigger := event("trigger", "09:05:00Z", "login", "", "")
	for _, e := range []*model.Event{&prior, &trigger} {
		e.Product = "bluesoc-endpoint"
		e.Attrs = map[string]any{"device_id": "lab-original"}
	}
	a := alert(trigger.ID)
	a.EvidenceIDs = []string{prior.ID, trigger.ID}
	a.Reason = "Requires prior observation"
	valid := []model.Event{trigger, prior}
	for _, minutes := range []int{1, 5} {
		got, err := GroupMinutes(valid, []model.Alert{a}, minutes)
		if err != nil || len(got) != 1 || !slices.Equal(got[0].EventIDs, []string{trigger.ID, prior.ID}) {
			t.Fatalf("valid prior-window evidence was lost: %v %v", got, err)
		}
	}
	for _, field := range []string{"workspace", "source", "host", "user", "device", "missing", "ambiguous"} {
		other := prior
		rows := []model.Event{trigger}
		switch field {
		case "workspace":
			other.Workspace = "another-workspace"
		case "source":
			other.Source = "other-feed"
		case "host":
			other.Host = "other-host"
		case "user":
			other.User = "other-account"
		case "device":
			other.Attrs = map[string]any{"device_id": "lab-replacement"}
		case "missing":
			other.ID = "unreferenced"
		case "ambiguous":
			other.Workspace = "another-workspace"
			rows = append(rows, prior)
		}
		rows = append(rows, other)
		if got := Group(rows, []model.Alert{a}); len(got) != 0 {
			t.Errorf("%s evidence or its explanation reached the case", field)
		}
		if got := Snapshot(rows, []model.Alert{a}, ""); len(got.Alerts) != 0 {
			t.Errorf("%s evidence reached replay", field)
		}
	}
}

func TestScopedRetryAndContext(t *testing.T) {
	trigger := event("trigger", "09:05:00Z", "login", "", "")
	neighbor := event("ambiguous", "09:05:01Z", "login", "", "")
	foreign := neighbor
	foreign.Workspace = "other"
	rows := []model.Event{neighbor, trigger, foreign}
	good := alert(trigger.ID)
	bad := good
	bad.EvidenceIDs = []string{neighbor.ID}
	bad.Reason = "Unresolved context"
	for _, attempts := range [][]model.Alert{{bad, good}, {good, bad}} {
		cases := Group(rows, attempts)
		if len(cases) != 1 || !slices.Equal(cases[0].EventIDs, []string{trigger.ID}) ||
			len(cases[0].Alerts) != 1 || cases[0].Alerts[0].Reason != good.Reason {
			t.Errorf("ambiguous context affected the valid case: %+v", cases)
		}
		view := Snapshot(rows, attempts, "")
		if len(view.Alerts) != 1 || view.Alerts[0].Reason != good.Reason {
			t.Errorf("invalid retry suppressed or replaced valid evidence: %+v", view.Alerts)
		}
	}
}
