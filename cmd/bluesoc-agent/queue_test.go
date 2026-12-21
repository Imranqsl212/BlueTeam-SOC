package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

func syntheticRow(sequence, observed int) string {
	return fmt.Sprintf(`{"sequence":%d,"schema":1,"observed_unix_ms":%d,"kind":"process_observed","process_name":"private-process","host_alias":"private-alias","path":"/private/hidden","label":"synthetic-token"}`+"\n", sequence, observed)
}

func queueFixture(t *testing.T, rows, ack, sequence string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	state := filepath.Join(dir, "collector")
	if err := privatefs.MkdirAll(state); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"ack": ack, "sequence": sequence, "spool.jsonl": rows} {
		if name == "ack" && data == "" {
			continue
		}
		if err := privatefs.WriteFile(filepath.Join(state, name), []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFlushValidatesReceiptBeforeDelivery(t *testing.T) {
	// Pre-create the private state so flush never starts a collector.
	var calls, delivered atomic.Int32
	m, err := fleet.Open(filepath.Join(t.TempDir(), "receiver"), []string{"127.0.0.1", "::1"},
		func(_ context.Context, _ fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
			calls.Add(1)
			delivered.Add(int32(len(rows)))
			return fleet.Receipt{Accepted: len(rows)}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(m.Handler())
	server.TLS = m.TLSConfig()
	server.StartTLS()
	defer server.Close()
	spec := fleet.Spec{Alias: "flush-test", OS: platform(), Arch: runtime.GOARCH, Profile: "minimal"}
	grant, err := m.Grant("flush-lab", spec)
	if err != nil {
		t.Fatal(err)
	}
	id, err := fleet.Enroll(t.Context(), server.URL, m.CAPEM(), grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	c := credentials{Origin: server.URL, CA: m.CAPEM(), Identity: id}
	row := func(seq int) string {
		return fmt.Sprintf(`{"schema":1,"sequence":%d,"observed_unix_ms":1,"device_id":%q,"host_alias":%q,"kind":"connection_test"}`+"\n", seq, id.Device.ID, spec.Alias)
	}
	for _, tc := range []struct {
		label, rows, ack, sequence, wantAck string
		wantPending                         int // -1 means the snapshot must be rejected locally
	}{
		{"future receipt", row(1), "2\n", "1\n", "2\n", -1},
		{"reserved but unpublished", row(1), "2\n", "2\n", "2\n", -1},
		{"receipt in gap", row(1) + row(3), "2\n", "3\n", "2\n", -1},
		{"truncated receipt", row(1), "1", "1\n", "1", -1},
		{"padded receipt", row(1), "01\n", "1\n", "01\n", -1},
		{"unreserved suffix", row(1) + row(2), "", "1\n", "", -1},
		{"empty missing pending records", "", "", "1\n", "", -1},
		{"empty future receipt", "", "2\n", "1\n", "2\n", -1},
		{"empty initial", "", "", "0\n", "", 0},
		{"empty compacted", "", "2\n", "2\n", "2\n", 0},
		{"retained delivered", row(2), "2\n", "2\n", "2\n", 0},
		{"pending after gap", row(1) + row(3), "1\n", "3\n", "3\n", 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := queueFixture(t, tc.rows, tc.ack, tc.sequence)
			if err := c.persist(dir); err != nil {
				t.Fatal(err)
			}
			report, inspection := inspectQueue(dir)
			before, records := calls.Load(), delivered.Load()
			err := run(t.Context(), []string{"flush", "-state", dir})
			if tc.wantPending < 0 {
				if inspection == nil || err == nil || err.Error() != inspection.Error() || calls.Load() != before {
					t.Fatalf("expected local failure %v without heartbeat or delivery, got %v", inspection, err)
				}
			} else if inspection != nil || report.Pending != tc.wantPending || err != nil || calls.Load() != before+1 || int(delivered.Load()-records) != tc.wantPending {
				t.Fatalf("expected one delivery with %d rows, got inspection %v, flush %v", tc.wantPending, inspection, err)
			}
			ack, err := privatefs.ReadFile(filepath.Join(dir, "collector", "ack"), 32)
			if tc.wantAck == "" && !os.IsNotExist(err) || tc.wantAck != "" && (err != nil || string(ack) != tc.wantAck) {
				t.Fatal("unexpected persisted receipt")
			}
		})
	}
}

func TestQueueReadOnlyWhileRunning(t *testing.T) {
	committed := syntheticRow(2, 100)
	// Reservations can have gaps and observations can arrive out of order.
	waiting := syntheticRow(4, 3200) + syntheticRow(7, 1234)
	dir := queueFixture(t, committed+waiting, "2\n", "7\n")
	// Deliberately omit the identity. Diagnostics must not depend on keys.
	lock, err := privatefs.TryLock(filepath.Join(dir, "agent.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	var out bytes.Buffer
	if err = reportQueue([]string{"-state", dir}, &out); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{dir, "private", "synthetic-token", "hidden", "process", "alias", "path", "device"} {
		if strings.Contains(out.String(), secret) {
			t.Fatal("exposed non-aggregate data")
		}
	}
	var fields map[string]any
	if err = json.Unmarshal(out.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"spool_bytes": float64(len(committed + waiting)), "spool_cap_bytes": float64(8 << 20),
		"spool_records": float64(3), "pending_records": float64(2), "pending_bytes": float64(len(waiting)),
		"acknowledged_through": float64(2), "oldest_pending_at": "1970-01-01T00:00:01.234Z",
		"pressure": "normal", "approximate": true,
		"paused": false, "reserved_through": float64(7), "unpublished_sequences": float64(3),
	}
	if len(fields) != len(want) {
		t.Fatal("unexpected report fields")
	}
	for key, value := range want {
		if fields[key] != value {
			t.Fatalf("unexpected %s", key)
		}
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := inspectQueue(dir)
	if err != nil || r.Approximate {
		t.Fatal("an inactive lock is not a writer", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "collector", "spool.jsonl"))
	if err != nil || string(raw) != committed+waiting {
		t.Fatal("queue was changed")
	}
}

func TestQueueBeforeAndAfterReceiptAndCompaction(t *testing.T) {
	rows := syntheticRow(1, 0) + syntheticRow(2, 1)
	dir := queueFixture(t, rows, "", "2\n")
	state := filepath.Join(dir, "collector")
	r, err := inspectQueue(dir)
	if err != nil || r.Ack != 0 || r.Pending != 2 || r.PendingBytes != len(rows) || r.Oldest == nil || *r.Oldest != "1970-01-01T00:00:00.000Z" {
		t.Fatal("missing initial observations", err)
	}
	for _, name := range []string{"agent.lock", "identity.json", "collector/ack", "collector/collector.lock"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("inspection created state")
		}
	}
	if err = privatefs.WriteFile(filepath.Join(state, "ack"), []byte("2\n")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = reportQueue([]string{"-state=" + dir}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"oldest_pending_at":null`) {
		t.Fatal("expected null oldest date")
	}
	r, err = inspectQueue(dir)
	if err != nil || r.Records != 2 || r.Ack != 2 || r.Pending != 0 || r.PendingBytes != 0 || r.Oldest != nil || r.Pressure != "normal" {
		t.Fatal("already delivered rows counted against queued data", err)
	}
	if err = privatefs.WriteFile(filepath.Join(state, "sequence"), []byte("4\n")); err != nil {
		t.Fatal(err)
	}
	if err = privatefs.WriteFile(filepath.Join(state, "spool.jsonl"), []byte(syntheticRow(4, 50))); err != nil {
		t.Fatal(err)
	}
	r, err = inspectQueue(dir)
	if err != nil || r.Records != 1 || r.Ack != 2 || r.Pending != 1 {
		t.Fatal("compacted queue counted sequence gaps", err)
	}
}

func TestQueueRejectsDamagedFilesWithoutDisclosingInputs(t *testing.T) {
	row := syntheticRow(1, 1)
	for _, tc := range []struct{ label, rows, ack, sequence, problem string }{
		{"ack syntax", row, "synthetic-token\n", "1\n", "ack"},
		{"partial receipt", row, "1", "1\n", "ack"},
		{"ambiguous receipt", row, "01\n", "1\n", "ack"},
		{"future receipt", row, "2\n", "1\n", "ack"},
		{"unpublished receipt", row, "2\n", "2\n", "ack"},
		{"gap receipt", row + syntheticRow(3, 2), "2\n", "3\n", "ack"},
		{"reservation", row, "", "wrong\n", "sequence"},
		{"unreserved", row, "", "0\n", "sequence"},
		{"empty", "", "", "1\n", "spool"},
		{"partial", strings.TrimSuffix(row, "\n"), "", "1\n", "incomplete"},
		{"repeated", row + row, "", "2\n", "sequence"},
		{"invalid", `{"sequence":1,"private":"synthetic-token"` + "\n", "", "1\n", "spool"},
		{"duplicate field", `{"sequence":1,"sequence":2,"observed_unix_ms":1}` + "\n", "", "2\n", "spool"},
		{"missing time", `{"sequence":1}` + "\n", "", "1\n", "time"},
		{"invalid time", `{"sequence":1,"observed_unix_ms":253402300800000}` + "\n", "", "1\n", "time"},
		{"oversized", strings.Repeat(" ", 256<<10) + row, "", "1\n", "oversized"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := queueFixture(t, tc.rows, tc.ack, tc.sequence)
			var out bytes.Buffer
			err := reportQueue([]string{"-state", dir}, &out)
			if err == nil || !strings.Contains(err.Error(), tc.problem) || out.Len() != 0 {
				t.Fatal("missing sanitized failure", err)
			}
			for _, secret := range []string{dir, "private-process", "synthetic-token"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("failure exposed input")
				}
			}
		})
	}
}

func TestQueueRejectsUnsafeStateAndOtherOptions(t *testing.T) {
	dir := queueFixture(t, syntheticRow(1, 0), "1\n", "1\n")
	if err := run(context.Background(), []string{"queue", "-state", dir, "-grant", "synthetic-token"}); err == nil || err.Error() != "use queue -state DIR" {
		t.Fatal("accepted unrelated flags")
	}
	if runtime.GOOS == "windows" {
		return
	} // DACL checks live in privatefs.
	spool := filepath.Join(dir, "collector", "spool.jsonl")
	if err := os.Chmod(spool, 0644); err != nil {
		t.Fatal(err)
	}
	err := run(context.Background(), []string{"queue", "-state", dir})
	if err == nil || !strings.Contains(err.Error(), "spool") || strings.Contains(err.Error(), dir) {
		t.Fatal("unsafe spool was accepted or path was printed")
	}
	if err = os.Chmod(spool, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err = inspectQueue(alias); err == nil {
		t.Fatal("followed symlinked agent state")
	}
	temp := t.TempDir()
	if err = os.Chmod(temp, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(dir, "collector"), filepath.Join(temp, "collector")); err != nil {
		t.Fatal(err)
	}
	if _, err = inspectQueue(temp); err == nil {
		t.Fatal("followed symlinked collector state")
	}
	if err = os.Rename(spool, spool+".original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(spool+".original", spool); err != nil {
		t.Fatal(err)
	}
	if _, err = inspectQueue(dir); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatal("followed symlink or leaked path")
	}
}

func TestQueuePressureEstimatesUseNonReclaimableBytes(t *testing.T) {
	high := (spoolLimit*9 + 9) / 10
	for n, want := range map[int]string{
		0: "normal", spoolLimit*3/4 - 1: "normal", spoolLimit * 3 / 4: "elevated",
		high - 1: "elevated", high: "high", spoolLimit - 1: "high", spoolLimit: "full",
	} {
		if got := queuePressure(n, spoolLimit); got != want {
			t.Fatalf("%d bytes, got %s, want %s", n, got, want)
		}
	}
}
