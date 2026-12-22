package app

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

// Use the wire shape so an older server's missing field cannot be confused
// with a server that knows there is no process-start evidence yet.
func TestFleetProcessStartObservation(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	other := d
	other.ID = strings.Repeat("e", 32)
	other.Alias = "lab-moss"
	read := func(device fleet.Device, want string) {
		t.Helper()
		byID := deviceMap(device)
		if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
			return readFleetPage(t.Context(), tx, device.Workspace, byID)
		}); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Stamp *string `json:"last_process_start"`
		}
		if err := json.Unmarshal([]byte(encode(byID[device.ID])), &got); err != nil {
			t.Fatal(err)
		}
		if got.Stamp == nil {
			t.Fatal("fleet response cannot distinguish a heartbeat from a process start")
		}
		if want == "" {
			if *got.Stamp != "" {
				t.Fatalf("reported a process start without evidence: %q", *got.Stamp)
			}
			return
		}
		ts, err := time.Parse(time.RFC3339Nano, *got.Stamp)
		if err != nil || ts.UTC().Format(time.RFC3339Nano) != want {
			t.Fatalf("last process start %q, want %s", *got.Stamp, want)
		}
	}
	read(d, "")
	acceptSamples(t, s, d, healthSample(d, 1, nil), fleetRow(d, 2, "connection_test", nil))
	read(d, "")
	baseline := strings.Replace(string(syntheticLaunch(d, 3, "baseline", nil)), `"process_start"`, `"process_observed"`, 1)
	acceptSamples(t, s, d, json.RawMessage(baseline))
	read(d, "")
	acceptSamples(t, s, other, syntheticLaunch(other, 10, "other", nil))
	read(d, "")
	read(other, "2026-02-04T12:05:06Z")
	acceptSamples(t, s, d, syntheticLaunch(d, 6, "sleep", nil))
	read(d, "2026-02-04T12:05:02Z")
	acceptSamples(t, s, d, syntheticLaunch(d, 4, "late", nil), healthSample(d, 7, nil))
	read(d, "2026-02-04T12:05:02Z")
	read(other, "2026-02-04T12:05:06Z")
	isolated := d
	isolated.Workspace = "fleet-unrelated"
	read(isolated, "")
}

func TestFleetProcessStartSeek(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	rows, err := s.DB.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+fleetPageStats, d.Workspace, encode([]string{d.ID}))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var node, parent, aux int
		var detail string
		if err := rows.Scan(&node, &parent, &aux, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(details, " ")
	if !strings.Contains(plan, "fleet_starts (w=? AND <expr>=?)") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("expected a bounded reverse seek per device, got %s", plan)
	}
}
