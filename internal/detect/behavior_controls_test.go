package detect

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

// The focused unit tests below the matrix check precise window lengths.
// Here each rule receives a short, deterministic positive, a near miss and
// a missing field. Other rules can legitimately match the same history.
func TestBehaviorRuleControls(t *testing.T) {
	process := func(id, sec int, name string) model.Event {
		return syntheticEvent(id, sec, "process_start", map[string]any{"name": name})
	}
	security := func(id, sec int, action string) model.Event {
		return syntheticEvent(id, sec, "security_event", map[string]any{"action": action})
	}
	failures := []model.Event{login(1, 0, "failure"), login(2, 1, "failure"), login(3, 2, "failure"), login(4, 3, "failure"), login(5, 300, "failure")}
	access := []model.Event{login(1, 0, "failure"), login(2, 1, "failure"), login(3, 2, "failure"), login(4, 300, "success")}
	parent := syntheticEvent(1, 0, "process_observed", map[string]any{"name": "nginx"})
	parent.Proc = labDevice + ":41:700"
	shell := process(2, 1, "sh")
	shell.Parent = parent.Proc
	var launches, peers, samples []model.Event
	for i := 1; i <= 12; i++ {
		launches = append(launches, process(i, i, "training-runner"))
	}
	launches = append(launches, process(13, 3601, "training-check"))
	for i := 1; i <= 8; i++ {
		peers = append(peers, syntheticEvent(i, i, "network_connection", map[string]any{"protocol": "tcp", "change": "opened", "dst_ip": fmt.Sprintf("198.51.100.%d", i)}))
	}
	peers[7].TS = syntheticEvent(8, 61, "", nil).TS
	for i := 1; i <= 10; i++ {
		samples = append(samples, syntheticEvent(i, 10*i, "endpoint_health", map[string]any{
			"collection_profile": "standard", "process_scope": "tree", "process_visibility": "polling", "collector_uptime_ms": i * 10000,
			"process_count": 16, "cpu_total_ticks": i * 100, "cpu_idle_ticks": i * 80, "memory_total_bytes": 1000, "memory_available_bytes": 800,
		}))
	}
	samples[9].Attrs["process_count"] = 48
	samples[9].Attrs["cpu_idle_ticks"] = 725
	samples[9].Attrs["memory_available_bytes"] = 50
	lifecycle := unitFailureHistory()
	start := slices.Clone(lifecycle[:3])
	failure := []model.Event{lifecycle[0], lifecycle[1], lifecycle[3]}
	cases := []struct {
		rule    string
		rows    []model.Event
		field   string
		control any
	}{
		{"ssh-failures", failures, "src_ip", "192.0.2.33"},
		{"ssh-success-after-failures", access, "result", "failure"},
		{"privilege-after-login", append(access, process(5, 600, "sudo")), "name", "ordinary"},
		{"privilege-utility", []model.Event{process(1, 0, "visudo")}, "name", "editor"},
		{"web-shell-child", []model.Event{parent, shell}, "name", "formatter"},
		{"novel-process", launches, "name", "training-runner"},
		{"tcp-peer-burst", peers, "dst_ip", "198.51.100.1"},
		{"audit-policy", []model.Event{security(1, 1, "audit_config_changed")}, "action", "selinux_denied"},
		{"policy-denials", []model.Event{security(1, 0, "apparmor_denied"), security(2, 59, "selinux_denied"), security(3, 60, "apparmor_denied")}, "action", "audit_config_changed"},
		{"security-service", []model.Event{serviceEvent(1, 0, "auditd.service", "stopped")}, "change", "started"},
		{"file-integrity", lifecycle[:2], "sha256", nil},
		{"access-policy-file", policyHistory(), "path", "/etc/training-example"},
		{"service-after-file-change", start, "service", "training-other.service"},
		{"service-failure-after-file-change", failure, "service", "training-other.service"},
		{"service-start-then-failure", lifecycle, "change", "stopped"},
		{"process-count-deviation", samples, "process_count", 16},
		{"memory-deviation", samples, "memory_available_bytes", 800},
		{"cpu-deviation", samples, "cpu_idle_ticks", 800},
	}
	for _, tc := range cases {
		t.Run(tc.rule, func(t *testing.T) {
			rule := "fleet-" + tc.rule
			last := len(tc.rows) - 1
			target := tc.rows[last]
			check := func(label string, rows []model.Event, want int) []model.Alert {
				t.Helper()
				var got []model.Alert
				for _, a := range Behavior(rows) {
					if a.RuleID != rule {
						continue
					}
					if a.EventID != target.ID || len(a.EvidenceIDs) == 0 || a.EvidenceIDs[len(a.EvidenceIDs)-1] != a.EventID ||
						a.Weight < 1 || a.Weight > 100 || !slices.Contains([]string{"low", "medium", "high"}, a.Confidence) || a.Recommended == "" ||
						!strings.Contains(a.Reason, target.TS) || !strings.Contains(a.Reason, target.Host) || !strings.Contains(a.Reason, fmt.Sprintf("+%d", a.Weight)) {
						t.Fatalf("%s: unsupported explanation or primary evidence", label)
					}
					got = append(got, a)
				}
				if len(got) != want {
					t.Fatalf("%s: %d hits, want %d", label, len(got), want)
				}
				return got
			}
			hit := check("positive", tc.rows, 1)
			retry := slices.Concat(tc.rows, tc.rows)
			slices.Reverse(retry)
			if !reflect.DeepEqual(hit, check("reversed retries", retry, 1)) {
				t.Fatal("evidence changed with delivery order or duplicates")
			}
			variation := slices.Clone(tc.rows)
			variation[last].Attrs = maps.Clone(target.Attrs)
			if tc.control == nil {
				variation[last].Kind = "file_integrity_observation"
			} else {
				variation[last].Attrs[tc.field] = tc.control
			}
			check("near miss", variation, 0)
			variation[last].Kind = target.Kind
			delete(variation[last].Attrs, tc.field)
			check("missing "+tc.field, variation, 0)
			if len(hit[0].EvidenceIDs) > 1 && rule != "fleet-access-policy-file" && rule != "fleet-file-integrity" {
				variation[last] = target
				variation[last].Workspace = "isolated"
				check("different workspace", variation, 0)
				variation[last] = target
				variation[last].Attrs = maps.Clone(target.Attrs)
				variation[last].Attrs["device_id"] = strings.Repeat("c", 32)
				check("different device", variation, 0)
			}
		})
	}
}

func TestPeerBurstDoesNotBridgeVisibilityLoss(t *testing.T) {
	var peers []model.Event
	for i := 1; i <= 8; i++ {
		peers = append(peers, syntheticEvent(i*2, i*2, "network_connection", map[string]any{
			"protocol": "tcp", "change": "opened", "dst_ip": fmt.Sprintf("198.51.100.%d", i),
		}))
	}
	sample := func(id, uptime int, visibility string) model.Event {
		return syntheticEvent(id, id, "endpoint_health", map[string]any{"collection_profile": "advanced", "network_visibility": visibility, "collector_uptime_ms": uptime})
	}
	rows := append(peers, sample(3, 3000, "polling"), sample(9, 9000, "polling"))
	assertRules(t, rows, "fleet-tcp-peer-burst")
	for _, state := range []string{"disabled", "unsupported", "error"} {
		rows[9] = sample(9, 9000, state)
		assertRules(t, rows)
	}
	rows[9] = sample(9, 10, "polling")
	assertRules(t, rows)
}

func TestProcessCountRequiresComparableVisibility(t *testing.T) {
	for _, change := range [][2]string{{"polling_permission_limited", "polling"}, {"polling", "polling_permission_limited"}} {
		var polls []model.Event
		for i := 1; i <= 9; i++ {
			polls = append(polls, syntheticEvent(i, i*10, "endpoint_health", map[string]any{
				"collection_profile": "advanced", "process_scope": "all", "process_visibility": change[0],
				"collector_uptime_ms": i * 10000, "process_count": 14, "memory_total_bytes": 1000, "memory_available_bytes": 800,
			}))
		}
		polls[8].Attrs["process_visibility"] = change[1]
		polls[8].Attrs["process_count"] = 45
		polls[8].Attrs["memory_available_bytes"] = 50
		// A change to the process sample must not also discard an
		// independent, still comparable memory baseline.
		assertRules(t, polls, "fleet-memory-deviation")
	}
}
