package detect

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

func watched(id, sec int, kind, name, digest string) model.Event {
	return syntheticEvent(id, sec, "file_integrity_"+kind, map[string]any{"path": name, "sha256": strings.Repeat(digest, 64)})
}

func serviceEvent(id, sec int, unit, change string) model.Event {
	return syntheticEvent(id, sec, "service_change", map[string]any{"service": unit, "change": change})
}

func policyHistory() []model.Event {
	rows := []model.Event{
		watched(1, 0, "observation", "/etc/group", "1"),
		login(2, 1, "failure"), login(3, 5, "failure"), login(4, 10, "failure"), login(5, 20, "success"),
		syntheticEvent(6, 30, "process_start", map[string]any{"name": "usermod"}),
		watched(7, 320, "change", "/etc/group", "2"),
	}
	rows[5].Proc = labDevice + ":42:100"
	for i := range rows {
		rows[i].Source = "authenticated-endpoint"
	}
	return rows
}

func TestLoginUtilityPolicySequenceAndCrossWindowEvidence(t *testing.T) {
	rows := policyHistory()
	rules := []string{"fleet-ssh-success-after-failures", "fleet-privilege-utility", "fleet-access-policy-file"}
	alerts := assertRules(t, append(slices.Clone(rows), rows[4]), rules...)
	file := alerts[2]
	var want []string
	for _, e := range rows {
		want = append(want, e.ID)
	}
	if !slices.Equal(file.EvidenceIDs, want) || !slices.Equal(alerts[1].EvidenceIDs, want[1:6]) ||
		!strings.Contains(file.Reason, "do not establish a shared account") || !strings.Contains(file.Reason, "usermod") || file.Confidence != "low" {
		t.Fatalf("incomplete or overstated evidence: %+v", file)
	}
	// The file alert can have arrived before the older SSH records. Adding the
	// context must enrich the existing key, not double-count its risk.
	plain := assertRules(t, rows[5:], "fleet-privilege-utility", "fleet-access-policy-file")
	if plain[0].ID != alerts[1].ID || plain[1].ID != file.ID {
		t.Fatal("late context changed the incident keys")
	}
	grouped, err := investigate.GroupMinutes(rows, alerts, 1)
	if err != nil || len(grouped) != 3 {
		t.Fatalf("grouped %d cases, err %v", len(grouped), err)
	}
	for _, c := range grouped {
		if c.Alerts[0].ID == file.ID {
			for _, id := range want {
				if !slices.Contains(c.EventIDs, id) {
					t.Fatalf("missing prior-window evidence %s", id)
				}
			}
		}
	}
	// A second update cannot consume the same sequence again.
	again := watched(8, 320, "change", "/etc/group", "3")
	again.Source = rows[0].Source
	next := assertRules(t, append(rows, again), append(rules, "fleet-access-policy-file")...)
	if !slices.Equal(next[3].EvidenceIDs, []string{rows[6].ID, again.ID}) {
		t.Fatal("a consumed login trail was reused")
	}
}

func TestLoginUtilityPolicyNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func([]model.Event) []model.Event
	}{
		{"short failure sequence", func(r []model.Event) []model.Event { return append(r[:1], r[2:]...) }},
		{"different source address", func(r []model.Event) []model.Event { r[4].Attrs["src_ip"] = "198.51.100.4"; return r }},
		{"adjacent user", func(r []model.Event) []model.Event { r[5].User = "lab-guest"; return r }},
		{"different file owner", func(r []model.Event) []model.Event { r[0].User = "lab-guest"; return r }},
		{"replacement alias", func(r []model.Event) []model.Event { r[5].Attrs["device_id"] = strings.Repeat("a", 32); return r }},
		{"other workspace", func(r []model.Event) []model.Event { r[5].Workspace = "second-workspace"; return r }},
		{"new inventory", func(r []model.Event) []model.Event { r[5].Kind = "process_observed"; return r }},
		{"wrong utility for group", func(r []model.Event) []model.Event { r[5].Attrs["name"] = "visudo"; return r }},
		{"metadata only", func(r []model.Event) []model.Event { r[6].Attrs["sha256"] = r[0].Attrs["sha256"]; return r }},
		{"missing baseline", func(r []model.Event) []model.Event { return r[1:] }},
		{"window expired", func(r []model.Event) []model.Event { r[6].TS = syntheticEvent(7, 321, "", nil).TS; return r }},
		{"earlier change", func(r []model.Event) []model.Event { r[6].TS = syntheticEvent(7, 29, "", nil).TS; return r }},
		{"new successful login", func(r []model.Event) []model.Event {
			e := login(8, 25, "success")
			e.Source = r[0].Source
			e.Attrs["src_ip"] = "203.0.113.11"
			return append(r, e)
		}},
		{"lost log visibility", func(r []model.Event) []model.Event {
			e := syntheticEvent(8, 25, "endpoint_health", map[string]any{"security_event_visibility": "error"})
			e.Source = r[0].Source
			return append(r, e)
		}},
		{"lost process visibility", func(r []model.Event) []model.Event {
			e := syntheticEvent(8, 40, "endpoint_health", map[string]any{"process_visibility": "error"})
			e.Source = r[0].Source
			return append(r, e)
		}},
		{"unavailable file", func(r []model.Event) []model.Event {
			e := watched(8, 31, "error", "/etc/group", "")
			e.Source = r[0].Source
			return append(r, e)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := tc.edit(policyHistory())
			for _, a := range Behavior(rows) {
				if a.RuleID == "fleet-access-policy-file" && (len(a.EvidenceIDs) > 2 || strings.Contains(a.Reason, "SSH")) {
					t.Fatalf("unrelated evidence entered the change alert: %+v", a)
				}
			}
		})
	}
}

func TestPolicyCorrelationRequiresComparableDigests(t *testing.T) {
	for _, index := range []int{0, 6} {
		rows := policyHistory()
		rows[index].Attrs["sha256"] = "unknown"
		alerts := assertRules(t, append(slices.Clone(rows), rows[6]),
			"fleet-ssh-success-after-failures", "fleet-privilege-utility", "fleet-access-policy-file")
		file := alerts[2]
		if !slices.Equal(file.EvidenceIDs, []string{rows[0].ID, rows[6].ID}) ||
			!strings.Contains(file.Reason, "do not contain two valid SHA-256 digests") {
			t.Errorf("invalid sample %d attributed a digest change to the login sequence: %v", index, file)
		}
	}
}

func TestHealthOnlySuffixDoesNotRequireTemporalReplay(t *testing.T) {
	rows := policyHistory()
	expected := Behavior(rows)
	var polls []model.Event
	for i := 0; i < HealthLookback*3; i++ {
		p := syntheticEvent(8+i, 31+i*9, "endpoint_health", map[string]any{
			"security_event_visibility": "polling", "process_visibility": "polling",
			"collection_profile": "advanced", "process_scope": "tree", "collector_uptime_ms": (i + 1) * 9000,
		})
		p.Source = rows[0].Source
		polls = append(polls, p)
	}
	if got := Behavior(append(rows, polls...)); !reflect.DeepEqual(got, expected) {
		t.Fatal("unrelated health samples changed the temporal sequence")
	}
	assertRules(t, polls[len(polls)-HealthLookback-1:])
}

func TestServiceTransitionLinksOnlyMatchingUnitAndDropIn(t *testing.T) {
	const unit = "lab-worker.service"
	const file = "/etc/systemd/system/lab-worker.service.d/worker.conf"
	stop := serviceEvent(8, 0, unit, "stopped")
	change := watched(9, 0, "change", file, "2")
	start := serviceEvent(10, 300, unit, "started")
	next := serviceEvent(11, 300, unit, "started")
	rows := []model.Event{stop, change, start, next}
	got := assertRules(t, rows, "fleet-file-integrity", "fleet-service-after-file-change")
	if !slices.Equal(got[1].EvidenceIDs, []string{stop.ID, change.ID, start.ID}) || !strings.Contains(got[1].Reason, "stop preceded") ||
		!strings.Contains(got[1].Reason, "cause are unknown") {
		t.Fatalf("missing service evidence: %+v", got)
	}
	failed := serviceEvent(10, 300, unit, "failed")
	stop.TS = syntheticEvent(8, 1, "", nil).TS
	got = assertRules(t, []model.Event{stop, change, failed, next}, "fleet-file-integrity", "fleet-service-failure-after-file-change")
	if !slices.Equal(got[1].EvidenceIDs, []string{change.ID, stop.ID, failed.ID}) || !strings.Contains(got[1].Reason, "stop followed") {
		t.Fatal("wrong stop ordering")
	}
	for _, other := range []string{
		"/srv/lab-worker.service",
		"/etc/systemd/system/a/../lab-worker.service",
		"/etc/systemd/system/x.wants/lab-worker.service",
		"/etc/systemd/system/lab-worker.service.d/non-config.txt",
		"/etc/systemd/system/lab-worker.service.d/nested/not-direct.conf",
		"/etc/systemd/system/other.service.d/worker.conf",
	} {
		assertRules(t, []model.Event{watched(9, 1, "change", other, "2"), start}, "fleet-file-integrity")
	}
	for _, control := range []model.Event{
		watched(20, 2, "error", file, ""),
		watched(20, 2, "observation", file, "3"),
		syntheticEvent(20, 2, "endpoint_health", map[string]any{"security_event_visibility": "error"}),
	} {
		assertRules(t, []model.Event{change, control, start}, "fleet-file-integrity")
	}
	assertRules(t, []model.Event{watched(1, 0, "observation", file, "2"), change, start}, "fleet-file-integrity")
	neighbor := start
	neighbor.User = "second-account"
	assertRules(t, []model.Event{stop, change, neighbor}, "fleet-file-integrity")
	replacement := serviceEvent(12, 300, unit, "started")
	replacement.Attrs["device_id"] = strings.Repeat("a", 32)
	assertRules(t, []model.Event{stop, change, replacement}, "fleet-file-integrity")
}

func TestEndpointSigmaGroupsCannotCombineAccountsOrReplacementDevices(t *testing.T) {
	const rule = "title: Sample worker\nid: sample\nlogsource:\n  product: bluesoc-endpoint\n  category: process_creation\ndetection:\n  selection:\n    name: worker\n  condition: selection\n"
	evaluator, err := NewIncrementalEvaluator(parsed(t, rule), IncrementalConfig{Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute, GroupBy: []string{"kind"}}})
	if err != nil {
		t.Fatal(err)
	}
	event := func(seq int, device, user string) model.Event {
		e := syntheticEvent(seq, seq, "process_start", map[string]any{"name": "worker", "device_id": device})
		e.User = user
		e.ID = strings.Replace(e.ID, labDevice, device, 1)
		return e
	}
	first := event(1, labDevice, "analyst-a")
	other := event(2, strings.Repeat("b", 32), "analyst-a")
	neighbor := event(3, labDevice, "analyst-b")
	for _, row := range []model.Event{first, other, neighbor} {
		if got := evaluateIncremental(t, evaluator, row); got.Alert != nil {
			t.Fatal("cross-scope threshold", got)
		}
	}
	if _, err = evaluator.Evaluate(context.Background(), event(4, "", "analyst-a")); err == nil {
		t.Fatal("missing endpoint identity was accepted")
	}
	last := event(5, labDevice, "analyst-a")
	got := evaluateIncremental(t, evaluator, last).Alert
	if got == nil || got.Group["device_id"] != labDevice || got.Group["user"] != "analyst-a" || !slices.Equal(got.Alert.EvidenceIDs, []string{first.ID, last.ID}) {
		t.Fatalf("missing endpoint isolation or evidence: %+v", got)
	}
}

func TestEndpointCorrelationUsesNumericSequenceWithinPoll(t *testing.T) {
	const text = `title: Login failures
id: failures
logsource: {product: bluesoc-endpoint, category: authentication}
detection:
  selection: {result: failure}
  condition: selection
`
	// Captured from this synthetic rule before numeric evidence ordering.
	const oldKey = "inc-dabcee63ce50f897cfc9f91c07905164266decec4eece94133d5821b6ae0f0df"
	earlier, later := login(9, 0, "failure"), login(10, 0, "failure")
	for _, order := range [][]model.Event{{earlier, later}, {later, earlier}} {
		evaluator, err := NewIncrementalEvaluator(parsed(t, text), IncrementalConfig{
			MaxSeen: 1, Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute},
		})
		if err != nil {
			t.Fatal(err)
		}
		if r := evaluateIncremental(t, evaluator, order[0]); r.Alert != nil {
			t.Fatal("single failure crossed threshold")
		}
		a := evaluateIncremental(t, evaluator, order[1]).Alert
		if a == nil || !slices.Equal(a.EvidenceIDs, []string{earlier.ID, later.ID}) ||
			!slices.Equal(a.Alert.EvidenceIDs, a.EvidenceIDs) || a.Alert.EventID != later.ID {
			t.Fatalf("evidence did not follow collector order: %+v", a)
		}
		if a.DedupKey != oldKey || a.Alert.ID != oldKey {
			t.Fatal("replay changed the original deduplication key")
		}
		if r := evaluateIncremental(t, evaluator, order[0]); !r.Duplicate || r.Alert != nil {
			t.Fatal("replay emitted a second alert")
		}
	}
}

func TestSecurityServiceFailureEnrichesTheExistingAlert(t *testing.T) {
	file := watched(1, 0, "change", "/etc/systemd/system/auditd.service", "1")
	failure := serviceEvent(2, 30, "auditd.service", "failed")
	direct := assertRules(t, []model.Event{failure}, "fleet-security-service")
	full := assertRules(t, []model.Event{file, failure}, "fleet-file-integrity", "fleet-security-service")
	if full[1].ID != direct[0].ID || !slices.Equal(full[1].EvidenceIDs, []string{file.ID, failure.ID}) ||
		!strings.Contains(full[1].Reason, "interrupt protection") {
		t.Fatalf("critical service failure lost its original identity or supporting evidence: %+v", full)
	}
}

func TestExpireActivityRetainsTheInclusiveBoundary(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	boundary := observation{at: now.Add(-activityWindow)}
	expired := observation{at: boundary.at.Add(-time.Nanosecond)}
	h := deviceHistory{
		failures: map[string]observations{"old": {expired}, "active": {expired, boundary}},
		units: map[string]unitActivity{
			"stale":   {update: expired},
			"stopped": {stop: boundary},
			"updated": {stop: expired, update: boundary},
		},
	}
	h.expireActivity(now)
	if len(h.failures) != 1 || h.failures["active"] == nil || len(h.units) != 2 || h.units["updated"].update != boundary || h.units["stopped"].stop != boundary {
		t.Fatal("expiration discarded in-window evidence or retained inactive entries")
	}
	h.expireActivity(now.Add(activityWindow))
	if len(h.failures)+len(h.units) != 0 {
		t.Fatal("stale groups outlived the next sweep")
	}
}
