package detect

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

const (
	testUnit   = "training-reports.service"
	testDropIn = "/etc/systemd/system/training-reports.service.d/example.conf"
)

func unitFailureHistory() []model.Event {
	return []model.Event{
		watched(7, -900, "observation", testDropIn, "a"),
		watched(8, 0, "change", testDropIn, "b"),
		serviceEvent(9, 299, testUnit, "started"),
		serviceEvent(10, 300, testUnit, "failed"),
	}
}

func TestServiceFailureAfterVerifiedChangeAndStart(t *testing.T) {
	// Encode original synthetic records through the same schema-1 reader as
	// Fleet. No service manager or monitored filesystem is involved.
	var spool strings.Builder
	encoder := json.NewEncoder(&spool)
	for _, e := range unitFailureHistory() {
		stamp, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil {
			t.Fatal(err)
		}
		fields := maps.Clone(e.Attrs)
		fields["schema"], fields["host_alias"] = 1, e.Host
		fields["kind"], fields["observed_unix_ms"] = e.Kind, stamp.UnixMilli()
		if strings.HasPrefix(e.Kind, "file_integrity_") {
			fields["bytes"], fields["modified_unix_ms"] = 71, stamp.UnixMilli()
		}
		if err := encoder.Encode(fields); err != nil {
			t.Fatal(err)
		}
	}
	rows := normalizedRows(t, "endpoint", spool.String(), 4)
	alerts := assertRules(t, rows, "fleet-file-integrity", "fleet-service-after-file-change", "fleet-service-start-then-failure")
	failed := alerts[2]
	want := []string{rows[0].ID, rows[1].ID, rows[2].ID, rows[3].ID}
	if !slices.Equal(failed.EvidenceIDs, want) || failed.Weight != pattern || failed.Confidence != "medium" ||
		!strings.Contains(failed.Reason, testUnit) || strings.Contains(failed.Reason, testDropIn) ||
		!strings.Contains(failed.Reason, "cause are unknown") || !strings.Contains(failed.Recommended, "journal") {
		t.Fatalf("incomplete or overstated failure evidence: %+v", failed)
	}
	// Earlier samples may occupy different incident buckets.
	cases, err := investigate.GroupMinutes(rows, alerts, 1)
	if err != nil || len(cases) != 3 {
		t.Fatalf("grouped %d cases, error %v", len(cases), err)
	}
	for _, c := range cases {
		if c.Alerts[0].ID == failed.ID {
			for _, id := range want {
				if !slices.Contains(c.EventIDs, id) {
					t.Fatalf("missing linked service evidence %s", id)
				}
			}
		}
	}
	replay := []model.Event{rows[3], rows[1], rows[3], rows[2], rows[0], rows[1]}
	if got := Behavior(replay); !reflect.DeepEqual(got, alerts) {
		t.Fatalf("late observations or duplicate delivery changed alerts: %+v", got)
	}
}

func TestServiceFailureConsumesOneRunAndPreservesCriticalIdentity(t *testing.T) {
	rows := unitFailureHistory()
	// A single poll can contain ordered updates, starts and failures.
	rows[2].TS, rows[3].TS = rows[1].TS, rows[1].TS
	repeat := serviceEvent(11, 1, testUnit, "failed")
	assertRules(t, append(rows, repeat), "fleet-file-integrity", "fleet-service-after-file-change", "fleet-service-start-then-failure")
	rows[0].Attrs["path"], rows[1].Attrs["path"] = "/lib/systemd/system/auditd.service", "/lib/systemd/system/auditd.service"
	rows[2].Attrs["service"], rows[3].Attrs["service"] = "auditd.service", "auditd.service"
	direct := assertRules(t, rows[3:], "fleet-security-service")
	all := assertRules(t, rows, "fleet-file-integrity", "fleet-service-after-file-change", "fleet-security-service")
	if all[2].ID != direct[0].ID || all[2].Weight != direct[0].Weight || len(all[2].EvidenceIDs) != 4 ||
		!strings.Contains(all[2].Reason, "interrupt protection") {
		t.Fatalf("critical failure was replaced or counted twice: %+v", all)
	}
}

func TestServiceFailureControls(t *testing.T) {
	baseline := unitFailureHistory()
	// A clean rollout has no failure. A reported change without an earlier
	// digest still gets the existing service alert, with no four-event link.
	good := assertRules(t, baseline[:3], "fleet-file-integrity", "fleet-service-after-file-change")
	partial := assertRules(t, baseline[1:], "fleet-file-integrity", "fleet-service-after-file-change")
	if good[0].Confidence != "high" || partial[0].Confidence != "medium" || good[0].ID != partial[0].ID {
		t.Fatal("digest availability must change confidence without changing the file alert identity")
	}
	for _, tc := range []struct {
		name string
		edit func([]model.Event)
	}{
		{"no digest change", func(r []model.Event) { r[1].Attrs["sha256"] = r[0].Attrs["sha256"] }},
		{"invalid digest", func(r []model.Event) { r[0].Attrs["sha256"] = "unknown" }},
		{"different drop-in", func(r []model.Event) { r[0].Attrs["path"] = strings.Replace(testDropIn, "example", "other", 1) }},
		{"other service", func(r []model.Event) { r[3].Attrs["service"] = "unrelated.service" }},
		{"same host replacement", func(r []model.Event) { r[2].Attrs["device_id"] = strings.Repeat("c", 32) }},
		{"other workspace", func(r []model.Event) { r[2].Workspace = "adjacent" }},
		{"other source", func(r []model.Event) { r[2].Source = "other-collector" }},
		{"other host", func(r []model.Event) { r[3].Host = "other-lab" }},
		{"other user", func(r []model.Event) { r[0].User = "other-account" }},
		{"one second late", func(r []model.Event) { r[3].TS = syntheticEvent(10, 301, "", nil).TS }},
		{"earlier failure", func(r []model.Event) { r[3].TS = syntheticEvent(10, 20, "", nil).TS }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := unitFailureHistory()
			tc.edit(rows)
			assertNoLinkedFailure(t, rows)
		})
	}
	for name, extra := range map[string]model.Event{
		"clean stop":       serviceEvent(12, 299, testUnit, "stopped"),
		"another start":    serviceEvent(12, 299, testUnit, "started"),
		"new baseline":     watched(12, 299, "observation", testDropIn, "b"),
		"file unavailable": watched(12, 299, "error", testDropIn, ""),
		"lost visibility":  syntheticEvent(12, 299, "endpoint_health", map[string]any{"security_event_visibility": "error"}),
		"fresh update":     watched(12, 299, "change", testDropIn, "c"),
	} {
		t.Run(name, func(t *testing.T) {
			assertNoLinkedFailure(t, append(unitFailureHistory(), extra))
		})
	}
}

func assertNoLinkedFailure(t *testing.T, rows []model.Event) {
	t.Helper()
	for _, a := range Behavior(rows) {
		if a.RuleID == "fleet-service-start-then-failure" {
			t.Fatalf("unrelated activity was linked: %+v", a)
		}
	}
}
