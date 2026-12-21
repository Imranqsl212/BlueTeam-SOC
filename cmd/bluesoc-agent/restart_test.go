package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

// After a restart, reject a damaged tail before committing a valid prefix.
// The synthetic sink sits behind the real TLS decoder. No collector runs.
func TestRestartValidatesEntireSpoolBeforeAdvancingAck(t *testing.T) {
	var calls, delivered atomic.Int32
	_, _, c := renewalFixture(t, filepath.Join(t.TempDir(), "receiver"),
		func(_ context.Context, _ fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
			calls.Add(1)
			delivered.Add(int32(len(rows)))
			return fleet.Receipt{Accepted: len(rows)}, nil
		})
	d := c.Identity.Device
	row := func(seq int) string {
		return fmt.Sprintf(`{"sequence":%d,"schema":1,"observed_unix_ms":1,"device_id":%q,"host_alias":%q,"kind":"connection_test"}`, seq, d.ID, d.Alias)
	}
	var prefix strings.Builder
	for seq := 1; seq <= 129; seq++ {
		fmt.Fprintln(&prefix, row(seq))
	}
	// Sequence 1 was acknowledged. Reservations 130 and 131 were skipped.
	// A second batch is necessary to reach the last published row.
	last := row(132)
	for _, tc := range []struct{ name, ack, reserved, tail string }{
		{"partial row", "1\n", "132\n", last[:len(last)-1]},
		{"missing final newline", "1\n", "132\n", last},
		{"CRLF tail", "1\n", "132\n", last + "\r\n"},
		{"carriage return inside row", "1\n", "132\n", strings.Replace(last, ",", ",\r", 1) + "\n"},
		{"partial ack", "1", "132\n", last + "\n"},
		{"partial reservation", "1\n", "132", last + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := prefix.String() + tc.tail
			dir := queueFixture(t, raw, tc.ack, tc.reserved)
			state := filepath.Join(dir, "collector")
			// The associated log cursor is owned by the collector. The
			// agent may neither advance nor clear it during recovery.
			cursor := filepath.Join(state, "log.pending")
			if err := privatefs.WriteFile(cursor, []byte("synthetic-checkpoint")); err != nil {
				t.Fatal(err)
			}
			before := calls.Load()
			_, inspection := inspectQueue(dir)
			delivery := c.drain(t.Context(), dir, spoolLimit)
			assertSaved := func(name, want string) {
				t.Helper()
				got, err := privatefs.ReadFile(filepath.Join(state, name), spoolLimit)
				if err != nil || string(got) != want {
					t.Errorf("unexpected change to %s", name)
				}
			}
			assertSaved("ack", tc.ack)
			assertSaved("sequence", tc.reserved)
			assertSaved("spool.jsonl", raw)
			assertSaved("log.pending", "synthetic-checkpoint")
			if inspection == nil || delivery == nil || delivery.Error() != inspection.Error() || calls.Load() != before {
				t.Fatalf("damaged snapshot reached delivery: queue=%v drain=%v receiver calls=%d", inspection, delivery, calls.Load()-before)
			}

			// Restore the complete synthetic snapshot and reopen it. The
			// prior receipt and the two reservation gaps are still valid.
			for name, value := range map[string]string{
				"ack": "1\n", "sequence": "132\n", "spool.jsonl": prefix.String() + last + "\n",
			} {
				if err := privatefs.WriteFile(filepath.Join(state, name), []byte(value)); err != nil {
					t.Fatal(err)
				}
			}
			report, err := inspectQueue(dir)
			if err != nil || report.Ack != 1 || report.Pending != 129 || report.Unpublished != 2 {
				t.Fatal("wrong restored snapshot", report, err)
			}
			priorRows := delivered.Load()
			if err := c.drain(t.Context(), dir, spoolLimit); err != nil || calls.Load() != before+2 || delivered.Load() != priorRows+129 {
				t.Fatal("restored suffix was not delivered in two batches", err)
			}
			assertSaved("ack", "132\n")
			assertSaved("log.pending", "synthetic-checkpoint")
		})
	}
}
