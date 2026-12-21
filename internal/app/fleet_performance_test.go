package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// Synthetic normalized collector inputs. The benchmark exercises the real
// delivery callback, conversion, SQLite commit and correlation without a
// transport, network listener or a running collector.
func healthStore(t testing.TB, dir string) (*Store, fleet.Device) {
	t.Helper()
	s, err := Open(filepath.Join(dir, "health.db"), Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	d := fleet.Device{ID: strings.Repeat("d", 32), Workspace: fleetTestSpace,
		Spec: fleet.Spec{Alias: "lab-sage", OS: "linux", Arch: "amd64", Profile: "standard"}}
	if _, err := s.EnableFleet(t.Context(), filepath.Join(dir, "registry"), d.Workspace, "127.0.0.1", "https://127.0.0.1:8443", ""); err != nil {
		t.Fatal(err)
	}
	return s, d
}

func healthSample(d fleet.Device, sequence int, extra obj) json.RawMessage {
	attrs := obj{
		"os": d.OS, "arch": "x86_64", "collector_version": "0.2.1", "logical_cpus": 2,
		"collector_uptime_ms": sequence * 1000, "collector_cpu_user_ms": 9, "collector_cpu_system_ms": 1,
		"collector_max_rss_bytes": 524288, "collector_resource_visibility": "available",
		"collection_profile": d.Profile, "process_visibility": "polling", "process_scope": "tree",
		"process_error": nil, "process_count": 4, "metrics_visibility": "available",
		"cpu_total_ticks": sequence * 100, "cpu_idle_ticks": sequence * 80,
		"memory_total_bytes": 10000, "memory_available_bytes": 7000,
		"disk_total_bytes": 100000, "disk_available_bytes": 50000,
		"network_visibility": "disabled", "security_event_visibility": "disabled", "software_visibility": "disabled",
	}
	for k, v := range extra {
		attrs[k] = v
	}
	return fleetRow(d, sequence, "endpoint_health", attrs)
}

func acceptSamples(t *testing.T, s *Store, d fleet.Device, rows ...json.RawMessage) {
	t.Helper()
	got, err := s.receiveFleet(t.Context(), d, rows)
	if err != nil || got != (fleet.Receipt{Accepted: len(rows)}) {
		t.Fatal(got, err)
	}
}

func checkHealthReplay(t *testing.T, s *Store, d fleet.Device) []model.Case {
	t.Helper()
	var before []model.Case
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		before, err = cases(tx, d.Workspace)
		if err != nil {
			return err
		}
		if err = correlateDevice(tx, d.Workspace, defaultFleetRule, d.ID); err != nil {
			return err
		}
		after, err := cases(tx, d.Workspace)
		if err == nil && encode(before) != encode(after) {
			return errors.New("incremental results differ from complete replay")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return before
}

func TestFleetHealthRestartRollbackAndAnalystState(t *testing.T) {
	dir := t.TempDir()
	if !t.Run("baseline", func(t *testing.T) {
		s, d := healthStore(t, dir)
		for seq := 1; seq <= 12; seq++ {
			acceptSamples(t, s, d, healthSample(d, seq, nil))
		}
	}) {
		return
	}
	s, d := healthStore(t, dir)
	spike := healthSample(d, 13, obj{"process_count": 18, "memory_available_bytes": 100, "cpu_idle_ticks": 961})
	conflict := healthSample(d, 1, obj{"process_count": 22})
	if _, err := s.receiveFleet(t.Context(), d, []json.RawMessage{spike, conflict}); !errors.Is(err, fleet.ErrConflict) {
		t.Fatal("expected conflict", err)
	}
	if len(checkHealthReplay(t, s, d)) != 0 {
		t.Fatal("rolled-back anomaly persisted")
	}
	got, err := s.receiveFleet(t.Context(), d, []json.RawMessage{healthSample(d, 12, nil), spike})
	if err != nil || got != (fleet.Receipt{Accepted: 1, Duplicates: 1}) {
		t.Fatal(got, err)
	}
	before := checkHealthReplay(t, s, d)
	if len(before) != 3 {
		t.Fatalf("expected count, CPU and memory deviations, got %d", len(before))
	}
	var countCase model.Case
	for _, c := range before {
		if len(c.Alerts) != 1 || c.Alerts[0].EventID != d.ID+":13" {
			t.Fatal("missing primary observation")
		}
		a := c.Alerts[0]
		want := 9
		switch a.RuleID {
		case "fleet-process-count-deviation":
			countCase = c
		case "fleet-cpu-deviation":
			want = 10
		case "fleet-memory-deviation":
		default:
			t.Fatal(a.RuleID)
		}
		if len(a.EvidenceIDs) != want || a.EvidenceIDs[0] != fmt.Sprintf("%s:%d", d.ID, 14-want) {
			t.Fatal("missing baseline or interval anchor", a.EvidenceIDs)
		}
	}
	rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "PATCH", "cases/"+countCase.ID, "",
		obj{"version": countCase.Version, "note": "Capacity test", "owner": "lab", "disposition": "investigating"})
	if rec.Code != 200 {
		t.Fatal("case update", rec.Code)
	}
	var normal []json.RawMessage
	for i := 14; i <= 25; i++ {
		normal = append(normal, healthSample(d, i, nil))
	}
	acceptSamples(t, s, d, normal...)
	quiet := checkHealthReplay(t, s, d)
	if len(quiet) != 3 {
		t.Fatal("quiet interval lost a case")
	}
	for _, c := range quiet {
		if c.ID == countCase.ID && c.Version != countCase.Version+1 {
			t.Fatal("quiet samples changed the investigation")
		}
	}
	second := healthSample(d, 26, obj{"process_count": 21})
	acceptSamples(t, s, d, second, healthSample(d, 27, nil))
	updated := checkHealthReplay(t, s, d)
	if len(updated) != 3 || !slices.ContainsFunc(updated, func(c model.Case) bool {
		return c.ID == countCase.ID && c.Owner == "lab" && c.Disposition == "investigating" &&
			slices.Equal(c.Notes, []string{"Capacity test"}) && len(c.Alerts) == 2 && c.Alerts[1].EventID == d.ID+":26"
	}) {
		t.Fatal("new anomaly lost existing alerts or operator decisions")
	}
	if receipt, err := s.receiveFleet(t.Context(), d, []json.RawMessage{second}); err != nil || receipt.Duplicates != 1 ||
		encode(checkHealthReplay(t, s, d)) != encode(updated) {
		t.Fatal("duplicate changed the incident", err)
	}
}

func TestFleetHealthLateAndMixedBatches(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	var rows []json.RawMessage
	for i := 1; i <= 7; i++ {
		rows = append(rows, healthSample(d, i, nil))
	}
	acceptSamples(t, s, d, append(rows, healthSample(d, 9, obj{"process_count": 30}))...)
	if len(checkHealthReplay(t, s, d)) != 0 {
		t.Fatal("seven prior samples are insufficient")
	}
	// Only a replay can detect the prior spike when its eighth prerequisite
	// is backfilled. The new row itself is unremarkable.
	acceptSamples(t, s, d, healthSample(d, 8, nil))
	cs := checkHealthReplay(t, s, d)
	if len(cs) != 1 || cs[0].Alerts[0].EventID != d.ID+":9" || len(cs[0].Alerts[0].EvidenceIDs) != 9 {
		t.Fatal("late evidence did not rebuild the baseline")
	}
	process := fleetRow(d, 10, "process_start", obj{
		"proc": d.ID + ":7:302", "parent": "", "pid": 7, "ppid": 1,
		"process_start_marker": 302, "process_start_clock": "boot_ticks", "name": "su",
	})
	acceptSamples(t, s, d, healthSample(d, 11, nil), process)
	cs = checkHealthReplay(t, s, d)
	if len(cs) != 2 || !slices.ContainsFunc(cs, func(c model.Case) bool { return c.Alerts[0].RuleID == "endpoint-privilege-tool" }) {
		t.Fatal("mixed batch skipped process rule evaluation")
	}
}

func TestFleetHealthScopeAndReset(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	other := d
	other.ID = strings.Repeat("b", 32)
	at := time.Date(2026, 2, 6, 10, 0, 0, 0, time.UTC)
	sample := func(d fleet.Device, n, uptime, count int) json.RawMessage {
		return healthSample(d, n, obj{
			"observed_unix_ms":    at.Add(time.Duration(n) * 2 * time.Minute).UnixMilli(),
			"collector_uptime_ms": uptime, "process_count": count,
		})
	}
	for i := 1; i <= 9; i++ {
		acceptSamples(t, s, d, sample(d, i, i*1000, 4))
	}
	acceptSamples(t, s, other, sample(other, 10, 10000, 120))
	acceptSamples(t, s, d, sample(d, 10, 1, 120))
	if len(checkHealthReplay(t, s, d)) != 0 || len(checkHealthReplay(t, s, other)) != 0 {
		t.Fatal("learned from a different identity or prior collector session")
	}
	for i := 11; i <= 19; i++ {
		acceptSamples(t, s, d, sample(d, i, i*1000, 4))
	}
	acceptSamples(t, s, d, sample(d, 20, 20000, 90))
	cs := checkHealthReplay(t, s, d)
	if len(cs) != 1 || cs[0].Alerts[0].EventID != d.ID+":20" || !slices.Contains(cs[0].EventIDs, d.ID+":12") {
		t.Fatal("lost cross-window evidence at inclusive two-minute gaps")
	}
}

func TestFleetLoadKeepsAllRowsBeyondOfflineLimit(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	var data strings.Builder
	// Exercise the normalized store directly. The wire protocol retains its
	// own independent limits on a single delivery.
	for i := 1; i <= maxRows+1; i++ {
		fmt.Fprintf(&data, `{"id":"%s:%d","kind":"connection_test","device_id":"%s","ts":"2026-02-06T10:00:00Z"}`+"\n", d.ID, i, d.ID)
	}
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		sum, err := load(tx, ingest.Settings{Workspace: d.Workspace, Source: fleetSource, Host: d.Alias, Product: "bluesoc-endpoint"}, strings.NewReader(data.String()), "", "")
		if err == nil && sum.Accepted != maxRows+1 {
			return fmt.Errorf("accepted %d rows", sum.Accepted)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	err = s.DB.QueryRow("SELECT count(*) FROM events JOIN originals USING(w,id) WHERE w=?", d.Workspace).Scan(&count)
	if err != nil || count != maxRows+1 {
		t.Fatal("normalized or original events missing", count, err)
	}
}

func BenchmarkFleetHealthPoll(b *testing.B) {
	for _, size := range []int{100, 3000} {
		b.Run(fmt.Sprintf("history-%d", size), func(b *testing.B) {
			s, d := healthStore(b, b.TempDir())
			history := make([]json.RawMessage, size)
			for i := range history {
				history[i] = healthSample(d, i+1, nil)
			}
			if got, err := s.receiveFleet(b.Context(), d, history); err != nil || got.Accepted != size {
				b.Fatal("seed", got, err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 1; i <= b.N; i++ {
				got, err := s.receiveFleet(b.Context(), d, []json.RawMessage{healthSample(d, size+i, nil)})
				if err != nil || got.Accepted != 1 {
					b.Fatal("poll", got, err)
				}
			}
		})
	}
}
