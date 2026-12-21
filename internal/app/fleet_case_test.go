package app

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/readers"
	"bluesoc/internal/team"
)

// Seed one process rule match per UTC window. The timed phase projects a
// connection check from another device, then rolls back to the same baseline.
// This isolates the SQLite cost from PostgreSQL, TLS and the load generator.
func fleetHistory(tb testing.TB, count int) (*Store, fleet.Device) {
	tb.Helper()
	s, d := healthStore(tb, tb.TempDir())
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var packet strings.Builder
	for i := range count {
		packet.Write(syntheticLaunch(d, i+1, "su", obj{"observed_unix_ms": first.Add(time.Duration(i) * 5 * time.Minute).UnixMilli()}))
		packet.WriteByte('\n')
	}
	converted, err := readers.Convert("endpoint", packet.String())
	if err != nil {
		tb.Fatal(err)
	}
	err = s.transaction(tb.Context(), func(tx *sql.Tx) error {
		sum, err := load(tx, ingest.Settings{Workspace: d.Workspace, Source: fleetSource}, strings.NewReader(converted), "", "")
		if err != nil {
			return err
		}
		var got int
		if err := tx.QueryRow("SELECT count(*) FROM incidents WHERE w=?", d.Workspace).Scan(&got); err != nil {
			return err
		}
		if sum.Accepted != count || got != count {
			return fmt.Errorf("seeded %d rows and %d cases, expected %d", sum.Accepted, got, count)
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	d.ID = strings.Repeat("b", 32)
	d.Alias = "lab-mint"
	return s, d
}

func BenchmarkFleetBatchCases(b *testing.B) {
	for _, n := range []int{1, 100, 1000} {
		b.Run(fmt.Sprintf("cases-%d", n), func(b *testing.B) {
			s, d := fleetHistory(b, n)
			cfg := ingest.Settings{Workspace: d.Workspace, Source: fleetSource, LineOffset: n}
			input, err := readers.Convert("endpoint", string(fleetRow(d, 1, "connection_test", nil)))
			if err != nil {
				b.Fatal(err)
			}
			stamps := map[string]string{d.ID + ":1": "2026-02-04T13:00:00Z"}
			for _, mode := range []string{"full", "guarded"} {
				b.Run(mode, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						tx, err := s.DB.Begin()
						if err != nil {
							b.Fatal(err)
						}
						var regrouped bool
						sum, err := loadTracked(tx, cfg, strings.NewReader(input), "", "", stamps, &regrouped)
						if err != nil || sum.Accepted != 1 {
							b.Fatal(sum, err)
						}
						receipt := team.LiveReceipt{Accepted: sum.Accepted, Position: int64(n + 1)}
						if mode == "full" || !reuseProjectedCases(receipt, int64(n), regrouped) {
							if _, err := cases(tx, d.Workspace); err != nil {
								b.Fatal(err)
							}
						}
						if err := tx.Rollback(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func TestProjectionPrefixPlan(t *testing.T) {
	s, d := fleetHistory(t, 1)
	plan, err := s.DB.Query("EXPLAIN QUERY PLAN "+projectionPrefix, d.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		t.Log(detail)
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Error("prefix replay sorted a full workspace")
		}
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestFleetCaseReuseRequiresFreshBatch(t *testing.T) {
	for _, tc := range []struct {
		name            string
		receipt         team.LiveReceipt
		regrouped, want bool
	}{
		{"new batch", team.LiveReceipt{Accepted: 2, Position: 6}, false, true},
		{"replayed device", team.LiveReceipt{Accepted: 2, Position: 6}, true, false},
		{"startup", team.LiveReceipt{Position: 4}, false, false},
		{"startup with pending rows", team.LiveReceipt{Position: 6}, false, false},
		{"catch up", team.LiveReceipt{Accepted: 1, Position: 6}, false, false},
		{"retry", team.LiveReceipt{Duplicates: 2, Position: 4}, false, false},
		{"mixed retry", team.LiveReceipt{Accepted: 2, Duplicates: 1, Position: 6}, false, false},
	} {
		if reuseProjectedCases(tc.receipt, 4, tc.regrouped) != tc.want {
			t.Errorf("%s selected wrong publication path", tc.name)
		}
	}
}

func TestFleetCaseReuseTracksAllPages(t *testing.T) {
	s, d := fleetHistory(t, 1)
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var regrouped bool
	for i, row := range []string{
		string(fleetRow(d, 1, "connection_test", nil)),
		string(healthSample(d, 2, nil)),
		string(syntheticLaunch(d, 3, "su", nil)),
		string(fleetRow(d, 4, "connection_test", nil)),
	} {
		input, err := readers.Convert("endpoint", row)
		if err != nil {
			t.Fatal(err)
		}
		cfg := ingest.Settings{Workspace: d.Workspace, Source: fleetSource, LineOffset: i + 1}
		stamps := map[string]string{fmt.Sprintf("%s:%d", d.ID, i+1): "2026-02-04T13:00:00Z"}
		sum, err := loadTracked(tx, cfg, strings.NewReader(input), "", "", stamps, &regrouped)
		if err != nil || sum.Accepted != 1 {
			t.Fatal(sum, err)
		}
		cs, err := cases(tx, d.Workspace)
		if err != nil {
			t.Fatal(err)
		}
		wantCases := 1
		if i >= 2 {
			wantCases = 2
		}
		if regrouped != (i >= 2) || len(cs) != wantCases {
			t.Fatalf("page %d regrouped %t with %d cases", i+1, regrouped, len(cs))
		}
	}
}
