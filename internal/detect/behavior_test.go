package detect

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

// Synthetic endpoint history only. These tests never start a collector or
// read a host's process list, service state, files or sockets.
const labDevice = "beace5dbee4a484caae92dc04fd5c38e"

func syntheticEvent(seq, seconds int, kind string, fields map[string]any) model.Event {
	attrs := map[string]any{"device_id": labDevice, "sequence": json.Number(strconv.Itoa(seq))}
	maps.Copy(attrs, fields)
	stamp := time.Date(2026, 3, 6, 9, 59, 0, 0, time.UTC).Add(time.Duration(seconds) * time.Second).Format(time.RFC3339Nano)
	return model.Event{
		Workspace: "test-synthetic", Source: "test-sensor", Host: "lab-moss", Product: "bluesoc-endpoint",
		TS: stamp, ID: fmt.Sprintf("%s:%d", labDevice, seq), Kind: kind, Attrs: attrs,
	}
}

func assertRules(t *testing.T, events []model.Event, expected ...string) []model.Alert {
	t.Helper()
	got := Behavior(events)
	var ids []string
	index := map[string]model.Event{}
	for _, e := range events {
		index[e.ID] = e
	}
	seen := map[string]bool{}
	for _, a := range got {
		ids = append(ids, a.RuleID)
		if a.ID == "" || seen[a.ID] || a.Revision == "" || a.Weight <= 0 || a.Weight > 100 ||
			!slices.Contains([]string{"low", "medium", "high"}, a.Confidence) || a.Recommended == "" {
			t.Fatalf("incomplete or duplicate alert: %+v", a)
		}
		seen[a.ID] = true
		primary := index[a.EventID]
		if !strings.Contains(a.Reason, primary.Host) || !strings.Contains(a.Reason, primary.TS) ||
			!strings.Contains(a.Reason, fmt.Sprintf("+%d", a.Weight)) || len(a.EvidenceIDs) == 0 ||
			a.EvidenceIDs[len(a.EvidenceIDs)-1] != a.EventID {
			t.Fatalf("missing endpoint, time, score or primary evidence: %+v", a)
		}
		for _, id := range a.EvidenceIDs {
			e, ok := index[id]
			if !ok || primary.Workspace != e.Workspace || primary.Source != e.Source ||
				primary.Host != e.Host || primary.User != e.User || primary.Attrs["device_id"] != e.Attrs["device_id"] {
				t.Fatalf("off-scope citation %q for %+v", id, a)
			}
		}
	}
	if !slices.Equal(ids, expected) {
		t.Fatalf("rules %v, expected %v", ids, expected)
	}
	replay := slices.Clone(events)
	slices.Reverse(replay)
	if !reflect.DeepEqual(got, Behavior(replay)) {
		t.Fatal("arrival order changed the result")
	}
	return got
}

func login(seq, sec int, result string) model.Event {
	return syntheticEvent(seq, sec, "login", map[string]any{
		"service": "sshd", "src_ip": "192.0.2.99", "result": result,
	})
}

func TestBehaviorAuthenticationCorrelation(t *testing.T) {
	events := []model.Event{
		login(5, 0, "failure"), login(6, 10, "failure"), login(7, 290, "failure"),
		login(8, 299, "failure"), login(9, 300, "failure"), login(10, 300, "success"),
	}
	// The fifth failure is exactly on the inclusive window boundary. The
	// subsequent success shares a poll and follows by numeric sequence.
	alerts := assertRules(t, append(events, events[0]), "fleet-ssh-failures", "fleet-ssh-success-after-failures")
	var wanted []string
	for _, row := range events {
		wanted = append(wanted, row.ID)
	}
	if !slices.Equal(alerts[0].EvidenceIDs, wanted[:5]) || !slices.Equal(alerts[1].EvidenceIDs, wanted) {
		t.Fatal("correlation omitted supporting failures")
	}
	assertRules(t, events[:4])
	assertRules(t, append(slices.Clone(events[:4]), login(9, 301, "failure")))
	assertRules(t, []model.Event{login(1, 0, "failure"), login(2, 1, "failure"), login(3, 2, "success"), login(4, 3, "success")})
	long := make([]model.Event, 12)
	for i := range long {
		long[i] = login(i+1, i, "failure")
	}
	assertRules(t, long, "fleet-ssh-failures")
}

func TestBehaviorIsolationAndMissingFields(t *testing.T) {
	before := []model.Event{login(1, 1, "failure"), login(2, 2, "failure"), login(3, 3, "failure")}
	for _, change := range []func(*model.Event){
		func(e *model.Event) { e.Workspace = "test-other" },
		func(e *model.Event) { e.Source = "different-sensor" },
		func(e *model.Event) { e.Host = "lab-grass" },
		func(e *model.Event) { e.User = "other-account" },
		func(e *model.Event) { e.Product = "windows" },
		func(e *model.Event) { e.TS = "unknown" },
		func(e *model.Event) { e.Attrs["device_id"] = strings.Repeat("d", 32) },
		func(e *model.Event) { delete(e.Attrs, "device_id") },
		func(e *model.Event) { e.Attrs["service"] = "other" },
		func(e *model.Event) { e.Attrs["src_ip"] = "192.0.2.100" },
		func(e *model.Event) { e.Attrs["src_ip"] = "unavailable" },
	} {
		e := login(4, 4, "success")
		change(&e)
		assertRules(t, append(before, e))
	}
}

func TestBehaviorSyntheticReaderToPrivilegeSequence(t *testing.T) {
	// These are synthetic projected rows in the collector's schema. No
	// authentication or privilege operation is attempted by this test.
	var spool strings.Builder
	encoder := json.NewEncoder(&spool)
	for i := 1; i <= 5; i++ {
		row := map[string]any{
			"schema": 1, "device_id": labDevice, "host_alias": "test-forest",
			"sequence": i, "observed_unix_ms": 1762000000000 + i*1000,
		}
		if i < 5 {
			row["kind"], row["service"], row["src_ip"] = "login", "sshd", "203.0.113.201"
			row["result"] = "failure"
			if i == 4 {
				row["result"] = "success"
			}
		} else {
			row["kind"], row["name"] = "process_start", "sudo"
			row["pid"], row["ppid"] = 12, 1
			row["proc"], row["parent"] = labDevice+":12:700", ""
			row["process_start_marker"], row["process_start_clock"] = 700, "boot_ticks"
		}
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	data, err := readers.Convert("endpoint", spool.String())
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	summary, err := ingest.Read(strings.NewReader(data), ingest.Settings{
		Workspace: "test-credential-review", Source: "test-collector",
	}, time.Unix(1762000100, 0), func(e model.Event, _ []byte) (string, error) {
		events = append(events, e)
		return "accepted", nil
	})
	if err != nil || summary.Accepted != 5 {
		t.Fatalf("input %v %v", summary, err)
	}
	alerts := assertRules(t, events, "fleet-ssh-success-after-failures", "fleet-privilege-after-login")
	if len(alerts[1].EvidenceIDs) != 5 || !strings.Contains(alerts[1].Reason, "No shared session") {
		t.Fatal("missing linkage caveat or evidence")
	}
	assertRules(t, events[3:]) // Ordinary successful login and sudo.
	events[4].TS = "2026-01-01T00:00:00Z"
	assertRules(t, events, "fleet-ssh-success-after-failures")
}

func TestBehaviorDistinctPeerWindow(t *testing.T) {
	var rows []model.Event
	for i := 1; i <= 8; i++ {
		rows = append(rows, syntheticEvent(i, i, "network_connection", map[string]any{
			"protocol": "tcp", "dst_ip": fmt.Sprintf("198.51.100.%d", i), "change": "opened",
		}))
	}
	got := assertRules(t, rows, "fleet-tcp-peer-burst")
	if len(got[0].EvidenceIDs) != 8 || !strings.Contains(got[0].Reason, "initiator") {
		t.Fatal("peer evidence or direction caveat missing")
	}
	for _, peer := range []string{"198.51.100.1", "::ffff:198.51.100.1", "127.0.0.1", "::1", "0.0.0.0"} {
		rows[7].Attrs["dst_ip"] = peer
		assertRules(t, rows)
	}
	rows[7].Attrs["dst_ip"] = "198.51.100.8"
	for _, change := range []string{"observed", "closed"} {
		rows[7].Attrs["change"] = change
		assertRules(t, rows)
	}
	rows[7].Attrs["change"] = "opened"
	rows[7].TS = syntheticEvent(8, 62, "", nil).TS
	assertRules(t, rows)
}

func TestBehaviorProcessBaselineAndScopedParent(t *testing.T) {
	parent := syntheticEvent(1, 0, "process_observed", map[string]any{"name": "nginx"})
	parent.Proc = labDevice + ":51:300"
	rows := []model.Event{parent}
	for i := 1; i <= 12; i++ {
		rows = append(rows, syntheticEvent(i+1, i, "process_start", map[string]any{"name": "job-runner"}))
	}
	assertRules(t, rows)
	child := syntheticEvent(15, 14, "process_start", map[string]any{"name": "sh"})
	child.Parent = parent.Proc
	alerts := assertRules(t, append(rows, child), "fleet-web-shell-child", "fleet-novel-process")
	if !slices.Equal(alerts[0].EvidenceIDs, []string{parent.ID, child.ID}) || len(alerts[1].EvidenceIDs) != 13 {
		t.Fatal("missing process lineage or baseline evidence")
	}
	exited := syntheticEvent(14, 13, "process_exit", nil)
	exited.Proc = parent.Proc
	assertRules(t, []model.Event{parent, exited, child})
	child.Parent = labDevice + ":51:900"
	assertRules(t, []model.Event{parent, child})
	child.Attrs["name"] = "visudo"
	alerts = assertRules(t, []model.Event{child}, "fleet-privilege-utility")
	if !strings.Contains(alerts[0].Reason, "cannot establish") {
		t.Fatal("utility name was treated as a privilege change")
	}
	child.Kind = "process_observed"
	assertRules(t, []model.Event{parent, child})
}

func TestBehaviorFileAndService(t *testing.T) {
	name := "/etc/systemd/system/sample-export.service"
	base := syntheticEvent(1, 0, "file_integrity_observation", map[string]any{"path": name, "sha256": strings.Repeat("1", 64)})
	change := syntheticEvent(2, 5, "file_integrity_change", map[string]any{"path": name, "sha256": strings.Repeat("2", 64)})
	start := syntheticEvent(3, 305, "service_change", map[string]any{"service": "sample-export.service", "change": "started"})
	got := assertRules(t, []model.Event{base, change, start}, "fleet-file-integrity", "fleet-service-after-file-change")
	if !slices.Equal(got[0].EvidenceIDs, []string{base.ID, change.ID}) ||
		!slices.Equal(got[1].EvidenceIDs, []string{change.ID, start.ID}) {
		t.Fatal("file and service links do not match")
	}
	start.TS = syntheticEvent(3, 306, "", nil).TS
	assertRules(t, []model.Event{base, change, start}, "fleet-file-integrity")
	change.Attrs["path"] = "/etc/sudoers.d/test-role"
	assertRules(t, []model.Event{base, change}, "fleet-access-policy-file")
	start.Attrs["service"], start.Attrs["change"] = "auditd.service", "stopped"
	assertRules(t, []model.Event{start}, "fleet-security-service")
	start.Attrs["service"] = "sample-export.service"
	assertRules(t, []model.Event{base, start})
}

func TestBehaviorPolicyEvents(t *testing.T) {
	events := []model.Event{
		syntheticEvent(1, 0, "security_event", map[string]any{"action": "audit_config_changed"}),
		syntheticEvent(2, 4, "security_event", map[string]any{"action": "apparmor_denied"}),
		syntheticEvent(3, 40, "security_event", map[string]any{"action": "selinux_denied"}),
		syntheticEvent(4, 60, "security_event", map[string]any{"action": "apparmor_denied"}),
	}
	got := assertRules(t, events, "fleet-audit-policy", "fleet-policy-denials")
	if !strings.Contains(got[0].Reason, "Authorization is unknown") || len(got[1].EvidenceIDs) != 3 {
		t.Fatal("missing uncertainty or denial evidence")
	}
	assertRules(t, events[1:3])
}

func TestBehaviorStatisticsAndComparableReadings(t *testing.T) {
	var polls []model.Event
	for i := 0; i < 10; i++ {
		polls = append(polls, syntheticEvent(i+1, i*10, "endpoint_health", map[string]any{
			"collection_profile": "standard", "process_scope": "tree", "process_visibility": "polling",
			"collector_uptime_ms": i * 10000, "process_count": 16,
			"cpu_total_ticks": json.Number(strconv.Itoa((i + 1) * 100)), "cpu_idle_ticks": (i + 1) * 80,
			"memory_total_bytes": 1000, "memory_available_bytes": 800,
		}))
	}
	assertRules(t, polls)
	current := polls[9]
	current.Attrs["process_count"] = 48
	current.Attrs["cpu_idle_ticks"] = 725
	current.Attrs["memory_available_bytes"] = 50
	alerts := assertRules(t, polls, "fleet-process-count-deviation", "fleet-memory-deviation", "fleet-cpu-deviation")
	if len(alerts[0].EvidenceIDs) != 9 || len(alerts[1].EvidenceIDs) != 9 || len(alerts[2].EvidenceIDs) != 10 ||
		!strings.Contains(alerts[2].Reason, "95.0%") || !strings.Contains(alerts[2].Reason, "20.0%") {
		t.Fatal("baseline inputs or counter deltas missing")
	}
	// No warmup, counter reset, a polling gap and changed scope cannot be
	// compared to a complete baseline.
	assertRules(t, polls[2:])
	current.Attrs["collector_uptime_ms"] = 10
	assertRules(t, polls)
	current.Attrs["collector_uptime_ms"] = 90000
	current.Attrs["process_scope"] = "all"
	assertRules(t, polls)
	current.Attrs["process_scope"] = "tree"
	polls[9].TS = syntheticEvent(10, 240, "", nil).TS
	assertRules(t, polls)
}
