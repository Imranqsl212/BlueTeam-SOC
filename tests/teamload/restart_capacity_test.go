//go:build capacity

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/team"
)

// Exercise the restart path without a timed producer. Each synthetic
// receiver gets just its first packet and shares the private journal.
func TestPopulatedTeamRestart(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_RESTART") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_RESTART=1 for the disposable Team restart test")
	}
	p := probeTeam()
	if preflight() != nil || available() < p.Disk+diskReserve {
		t.Fatal("resource preflight failed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("/tmp", "bluesoc-restart-")
	if err != nil {
		t.Fatal("private temporary directory required")
	}
	c := cluster{root: root}
	defer func() {
		if err := c.stop(); err != nil {
			t.Error(err)
		} else if os.RemoveAll(root) != nil {
			t.Error("temporary cleanup failed")
		}
	}()
	if err := c.start(ctx, object{}); err != nil {
		t.Fatal(err)
	}
	nodes := make([]*partition, spaces)
	var grants []team.Grant
	for i := range nodes {
		n := &partition{lab: lab{dir: filepath.Join(root, spaceName(i)), scope: spaceName(i), pg: c.db, accounts: 3}, expected: map[string]string{}}
		nodes[i] = n
		if err := os.Mkdir(n.dir, 0700); err != nil {
			t.Fatal("cannot create private receiver root")
		}
		for j := range n.accounts {
			grants = append(grants, n.grant(j))
		}
	}
	if team.Migrate(ctx, c.db) != nil || team.Seed(ctx, c.db, grants) != nil {
		t.Fatal("cannot seed the test identities")
	}
	var queues [spaces]deliveryQueue
	var batches []batch
	total := 0
	for _, b := range networkSchedule(60) {
		if b.device != 0 || b.first != 1 || b.health {
			continue
		}
		n := nodes[b.space]
		defer n.close()
		if err := n.start(ctx, p); err != nil {
			t.Fatal(err)
		}
		d, err := n.enroll(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		n.devices[0] = d
		got, err := fleet.Send(ctx, n.sensor.URL, n.ca, d, b.payload(d.Device), "1.0.0")
		if err != nil || got != (fleet.Receipt{Accepted: b.rows}) {
			t.Fatal("synthetic initial packet failed")
		}
		total += b.rows
		batches = append(batches, b)
		queues[b.space] = deliveryQueue{Workspace: b.space, StartedRows: b.rows, ConfirmedRows: b.rows, Planned: 1, Started: 1, Confirmed: 1}
	}
	if err := prepareRows(nodes, batches, total); err != nil {
		t.Fatal(err)
	}
	if err := nodes[0].interact(ctx, "one", "edit_case", true); err != nil {
		t.Fatal(err)
	}
	originalStore := nodes[0].store
	out := object{"delivery_queues": queues}
	if err := restartTeam(ctx, p, nodes, batches, out); err != nil {
		t.Fatal(err)
	}
	r := out["restart"].(object)
	hot := r["workspaces"].([]object)[0]
	if r["status"] != "PASS" || r["workspaces_verified"] != spaces || r["replayed_duplicate_rows"] != total ||
		r["receipt_prefix"].(object)["verified_in_both"] != total || hot["notes"] != 1 || hot["case_version"] != 2 ||
		originalStore == nodes[0].store || originalStore.DB.PingContext(ctx) == nil {
		t.Fatal("restart did not preserve all rows and decisions using a new store")
	}
	// Simulate a lost first acknowledgment in one workspace. No replay
	// should be attempted there even though its rows exist in both stores.
	q := &queues[0]
	unconfirmed := q.ConfirmedRows
	q.ConfirmedRows, q.Confirmed, q.Unconfirmed = 0, 0, 1
	out = object{"status": "FAIL", "delivery_queues": queues, "receipt_prefix": "original"}
	if err := restartPartialTeam(ctx, p, nodes, batches, out); err != nil {
		t.Fatal(err)
	}
	r = out["restart"].(object)
	if r["status"] != "PASS" || r["partial_delivery"] != true || r["replayed_duplicate_rows"] != total-unconfirmed ||
		r["receipt_prefix"].(object)["verified_in_both"] != total-unconfirmed || out["status"] != "FAIL" || out["receipt_prefix"] != "original" {
		t.Fatal("restart changed an interrupted result or counted unconfirmed rows")
	}
	if data, err := json.Marshal(r); err != nil || strings.Contains(string(data), nodes[0].devices[0].Device.ID) ||
		strings.Contains(string(data), root) || strings.Contains(string(data), nodes[0].tokens["one"]) {
		t.Fatal("restart exposed private test details")
	}
	nodes[0].tokens["one"] = "invalid"
	if err := restartPartialTeam(ctx, p, nodes, batches, out); err == nil || out["restart"].(object)["status"] != "FAIL" {
		t.Fatal("the restart regenerated credentials or accepted an invalid login")
	}
}
