//go:build capacity

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/readers"
	"github.com/lib/pq"
)

// Exercise the real mTLS receiver and both databases. The comparison stream
// is a deterministic fixture here. Network SSE is covered by the timed run.
func TestHotReconciliation(t *testing.T) {
	rows, seconds := 24250, 600
	p := profile(10000)
	timeout := 90 * time.Second
	large := false
	switch os.Getenv("BLUE_SOC_TEAMLOAD_RECONCILE") {
	case "24250":
	case "145500":
		// Only one hot workspace. Use the network lab's directory cap and
		// the soak lab's projection cap. No full deployment or paced load.
		rows, seconds = 145500, 3600
		large = true
		p = stage{Devices: devicesPerSpace, Seconds: 240, Disk: networkTeam().Disk, SQLite: soakTeam().SQLite}
		timeout = time.Duration(p.Seconds) * time.Second
	default:
		t.Skip("set BLUE_SOC_TEAMLOAD_RECONCILE=24250 or 145500 for the private database regression")
	}
	if err := preflight(); err != nil || available() < p.Disk+diskReserve {
		t.Fatal("resource preflight failed")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(112 << 20))
	ctx, stop := context.WithTimeout(t.Context(), timeout)
	defer stop()
	root, err := os.MkdirTemp("/tmp", "bluesoc-reconcile-")
	if err != nil {
		t.Fatal("temporary directory required")
	}
	c := cluster{root: root}
	defer func() {
		if err := c.stop(); err != nil {
			t.Error(err)
		} else if os.RemoveAll(root) != nil {
			t.Error("temporary workspace cleanup failed")
		} else {
			t.Log("private PostgreSQL stopped, temporary workspace removed")
		}
	}()
	if err := c.start(ctx, object{}); err != nil {
		t.Fatal(err)
	}
	l := lab{dir: root, pg: c.db, scope: spaceName(0), accounts: 3, streams: 1}
	defer l.close()
	if err := l.start(ctx, p); err != nil {
		t.Fatal(err)
	}
	var limit int
	if c.db.QueryRowContext(ctx, "SELECT setting::integer FROM pg_settings WHERE name='temp_file_limit'").Scan(&limit) != nil || limit != 8192 {
		t.Fatal("unexpected PostgreSQL temporary file limit")
	}
	// Batch the original timed payloads by device to isolate the final
	// reconciliation without waiting through a timed producer cycle.
	expected := make(map[string]string, rows)
	feed := &stream{}
	if large {
		// Match the in-memory comparison format of the timed subscribers.
		feed.order = make([]string, 0, rows)
		feed.envelopes = make([][sha256.Size]byte, 0, rows)
		l.heartbeats = make(map[string]bool)
		l.timing = &commitSamples{}
	} else {
		feed.records = make([]reference, 0, rows)
	}
	schedule := networkSchedule(seconds)
	budget := budget{}
	started := time.Now()
	batches := 0
	for device := range devicesPerSpace {
		identity, err := l.enroll(ctx, device)
		if err != nil {
			t.Fatal(err)
		}
		var payload []json.RawMessage
		for _, b := range schedule {
			if b.space != 0 || b.device != device {
				continue
			}
			for i, raw := range b.payload(identity.Device) {
				id := identity.Device.ID + ":" + strconv.Itoa(b.first+i)
				converted, err := readers.Convert("endpoint", string(raw))
				if err != nil {
					t.Fatal(err)
				}
				expected[id] = hash(raw)
				envelope := []byte(strings.TrimSuffix(converted, "\n"))
				if large {
					feed.order = append(feed.order, id)
					feed.envelopes = append(feed.envelopes, sha256.Sum256(envelope))
					if b.health {
						l.heartbeats[id] = true
					}
				} else {
					feed.records = append(feed.records, reference{id, hash(envelope)})
				}
				payload = append(payload, raw)
			}
		}
		for len(payload) > 0 {
			n := min(128, len(payload))
			receipt, err := fleet.Send(ctx, l.sensor.URL, l.ca, identity, payload[:n], "1.0.0")
			if err != nil || receipt != (fleet.Receipt{Accepted: n}) {
				t.Fatal("synthetic batch failed", device, err)
			}
			payload = payload[n:]
			batches++
			if large && batches%8 == 0 {
				if err := budget.sample(root, p); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := budget.sample(root, p); err != nil {
			t.Fatal(err)
		}
	}
	if len(expected) != rows || len(feed.records)+len(feed.envelopes) != rows ||
		large && (len(feed.order) != rows || len(l.heartbeats) != devicesPerSpace*seconds/60) {
		t.Fatal("incorrect synthetic partition size")
	}
	t.Logf("synthetic workspace: rows=%d devices=%d mTLS_batches=%d setup_and_delivery_ms=%d fixture_streams=1 network_streams=0",
		rows, devicesPerSpace, batches, time.Since(started).Milliseconds())
	if _, err := c.db.ExecContext(ctx, "ANALYZE bluesoc_live.events"); err != nil {
		t.Fatal("cannot analyze synthetic journal")
	}
	if !large {
		// Force the sorted query plan for both variants. With just one partition
		// PostgreSQL can otherwise use an ordered index scan and mask the issue.
		// This affects only the one private connection used for this test.
		c.db.SetMaxOpenConns(1)
		if _, err := c.db.ExecContext(ctx, "SET enable_indexscan=off"); err != nil {
			t.Fatal("cannot exercise the sorted query plan")
		}
		old, err := c.db.QueryContext(ctx, "SELECT position,event_id,raw,encode(digest,'hex') FROM bluesoc_live.events WHERE workspace=$1 ORDER BY position", l.scope)
		if err == nil {
			for old.Next() {
			}
			err = old.Err()
			old.Close()
		}
		if err != nil {
			var failure *pq.Error
			if !errors.As(err, &failure) || failure.Code != "53400" {
				t.Fatal("unexpected legacy query failure")
			}
			t.Log("forced sorted workspace-wide query exceeded temporary file limit, SQLSTATE", failure.Code)
		} else {
			t.Log("workspace-wide query completed on this query plan")
		}
	}
	out := object{}
	started = time.Now()
	if err := l.reconcile(ctx, expected, []*stream{feed}, out); err != nil || out["ordered_records_verified"] != rows || out["original_hashes_verified"] != rows {
		t.Fatal("hot workspace reconciliation failed", err, out)
	}
	t.Logf("ordered_records_verified=%d reconciliation_ms=%d", rows, time.Since(started).Milliseconds())
	// Corrupt only the sender's expectation. Both stores and the stream still
	// agree, so they cannot serve as each other's sole reference.
	id := ""
	if large {
		id = feed.order[128]
	} else {
		id = feed.records[128].id
	}
	planned := expected[id]
	expected[id] = hash([]byte("intentionally wrong source"))
	control := object{}
	timing := l.timing
	l.timing = nil
	if err := l.reconcile(ctx, expected, []*stream{feed}, control); err == nil || control["failure_kind"] != "source_digest" ||
		control["verified_prefix_lower_bound"] != 128 || control["position"] != 129 {
		t.Fatal("incorrect source expectation was not identified", err, control)
	}
	expected[id], l.timing = planned, timing
	t.Log("rejected incorrect expected source hash at position 129 after 128 verified records")
	// The first item of the second page must be checked, not skipped.
	want := "SSE differs from persisted evidence"
	if large {
		t.Logf("commit samples: events=%d health=%d", len(l.timing.events), len(l.timing.health))
		if len(l.timing.health) != len(l.heartbeats) || len(l.timing.events) != rows-len(l.heartbeats) {
			t.Fatal("incomplete or misclassified commit samples")
		}
		l.timing = nil
		feed.envelopes[128][0] ^= 1
		want = "timed SSE differs from persisted evidence"
	} else {
		feed.records[128].digest = "mismatch"
	}
	control = object{}
	if err := l.reconcile(ctx, expected, []*stream{feed}, control); err == nil || err.Error() != want ||
		control["failure_kind"] != "subscription" || control["position"] != 129 || control["verified_prefix_lower_bound"] != 128 {
		t.Fatal("page-boundary corruption was not identified", err)
	}
	if err := budget.sample(root, p); err != nil {
		t.Fatal(err)
	}
	t.Logf("sampled peak bytes: directory=%d projection=%d", budget.maxDir, budget.maxProjection)
	t.Log("verified", rows, "rows in both databases with 8192 KiB limit and rejected a mismatched second page")
}
