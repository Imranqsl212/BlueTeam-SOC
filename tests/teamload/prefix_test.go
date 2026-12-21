package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/app"
)

func TestReceiptPrefixCountsOnlyStartedRows(t *testing.T) {
	// The empty receiver URL fails locally before opening a connection.
	// A batch queued behind the failed send must remain unissued.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	nodes := make([]*partition, spaces)
	nodes[0] = &partition{lab: lab{sensor: &httptest.Server{}}}
	out := object{}
	batches := []batch{{device: 1, rows: 3, first: 1}, {device: 1, rows: 1, health: true, first: 4}}
	if err := networkPass(ctx, 60, nodes, batches, out); err == nil {
		t.Fatal("unexpected fresh receipt")
	}
	q := out["delivery_queues"].([spaces]deliveryQueue)[0]
	if q.StartedRows != 3 || q.Started != 1 || q.ConfirmedRows != 0 || q.Unconfirmed != 1 || q.Unsent != 1 {
		t.Fatal("incorrect in-flight row count", q)
	}
}

// The two ID queries share a small SQL subset. Use an attached in-memory
// schema here so synthetic failures need no running PostgreSQL service.
func receiptFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`ATTACH ':memory:' AS bluesoc_live;
		CREATE TABLE bluesoc_live.events(workspace TEXT,position INTEGER,event_id TEXT,PRIMARY KEY(workspace,position));
		CREATE TABLE events(w TEXT,id TEXT,PRIMARY KEY(w,id))`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestReceiptPrefixesOnInterruptedDispatch(t *testing.T) {
	db := receiptFixture(t)
	nodes := make([]*partition, spaces)
	var queues [spaces]deliveryQueue
	for i := range nodes {
		w := spaceName(i)
		n := &partition{lab: lab{scope: w, pg: db, store: &app.Store{DB: db}}}
		nodes[i] = n
		queues[i] = deliveryQueue{Workspace: i, Planned: 3, Started: 2, StartedRows: 3, Confirmed: 1, ConfirmedRows: 2, Unconfirmed: 1, Unsent: 1}
		// Only the journal has the next unacknowledged record. The delay
		// samples on two streams would mask each other in a global total.
		for _, frames := range []int{3, 1, 2} {
			n.streamsOpen = append(n.streamsOpen, &stream{delay: make([]time.Duration, frames)})
		}
		for j := range 3 {
			id := fmt.Sprintf("private-%02d-%d", i, 3-j)
			n.orderedIDs = append(n.orderedIDs, id)
			if _, err := db.Exec("INSERT INTO bluesoc_live.events VALUES(?,?,?)", w, j+1, id); err != nil {
				t.Fatal(err)
			}
			if j < 2 {
				if _, err := db.Exec("INSERT INTO events VALUES(?,?)", w, id); err != nil {
					t.Fatal(err)
				}
			}
		}
		n.orderedIDs = append(n.orderedIDs, "never-issued")
	}
	out := object{"status": "FAIL", "delivery_queues": queues, "delivery_target_met": false}
	signals := make(chan os.Signal, 1)
	parent, stop := operatorContext(signals)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	signals <- os.Interrupt
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), context.Canceled) {
		t.Fatal("operator signal did not cancel dispatch", context.Cause(ctx))
	}
	checkStoppedReceipts(ctx, nodes, out)
	check := out["receipt_prefix"].(object)
	if check["status"] != "PASS" || check["confirmed_rows"] != 2*spaces || check["verified_in_both"] != 2*spaces ||
		check["sse_short_at_close"] != spaces || check["sse_beyond_receipts"] != spaces || out["status"] != "FAIL" ||
		out["delivery_target_met"] != false || out["ordered_records_verified"] != nil {
		t.Fatal("prefix check confused a partial receipt with a full trial", check)
	}
	for i, row := range check["workspaces"].([]object) {
		if row["workspace_index"] != i || row["verified_in_both"] != 2 ||
			row["postgres"].(receiptScan).Beyond != 1 || row["sqlite"].(receiptScan).Beyond != 0 {
			t.Fatal("unconfirmed tail counted as a fresh receipt", row)
		}
	}
	if err := checkReceiptPrefixes(ctx, nodes, out); err == nil || out["receipt_prefix"].(object)["status"] != "INCOMPLETE" {
		t.Fatal("canceled scan should be incomplete")
	}
	checkStoppedReceipts(ctx, nodes, out)
	if out["receipt_prefix"].(object)["verified_in_both"] != 2*spaces {
		t.Fatal("scan interrupted by a signal was not retried")
	}

	// Equal counts in both stores cannot hide the same incorrect ID.
	for _, query := range []string{
		"UPDATE bluesoc_live.events SET event_id='private-wrong' WHERE workspace=? AND position=2",
		"UPDATE events SET id='private-wrong' WHERE w=? AND id LIKE '%-2'",
	} {
		if _, err := db.Exec(query, spaceName(0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkReceiptPrefixes(t.Context(), nodes, out); err == nil {
		t.Fatal("identical wrong IDs accepted")
	}
	check = out["receipt_prefix"].(object)
	result := check["workspaces"].([]object)
	if check["status"] != "FAIL" || check["verified_in_both"] != 2*spaces-1 || result[spaces-1]["verified_in_both"] != 2 {
		t.Fatal("unaffected workspaces were not checked")
	}
	for _, key := range []string{"postgres", "sqlite"} {
		s := result[0][key].(receiptScan)
		if s.Failure != "identity" || s.FirstFailure != 2 || s.Verified != 1 {
			t.Fatal("incorrect prefix diagnostic", key, s)
		}
	}
	if data, err := json.Marshal(out); err != nil || strings.Contains(string(data), "private-") {
		t.Fatal("receipt report exposed synthetic identities")
	}
	checkStoppedReceipts(ctx, nil, out)
	if out["receipt_prefix"].(object)["status"] != "FAIL" {
		t.Fatal("signal masked an observed ID mismatch")
	}
}

func TestStoppedReceiptsRespectResourceAlarmAndDeadline(t *testing.T) {
	db := receiptFixture(t)
	nodes := make([]*partition, spaces)
	var queues [spaces]deliveryQueue
	for i := range nodes {
		nodes[i] = &partition{lab: lab{scope: spaceName(i), pg: db, store: &app.Store{DB: db}}}
		queues[i].Workspace = i
	}
	signals := make(chan os.Signal, 1)
	parent, stop := operatorContext(signals)
	defer stop()
	limited, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	alarm, fail := context.WithCancelCause(limited)
	fail(errors.New("resource limit"))
	expired, end := context.WithDeadline(parent, time.Now().Add(-time.Second))
	defer end()
	signals <- syscall.SIGTERM
	select {
	case <-parent.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM ignored")
	}
	for _, ctx := range []context.Context{alarm, expired, parent} {
		out := object{"delivery_queues": queues}
		checkStoppedReceipts(ctx, nodes, out)
		if out["receipt_prefix"].(object)["status"] != "INCOMPLETE" {
			t.Fatal("read escaped a resource alarm, deadline or missing wall bound")
		}
	}
}

func TestReceiptPrefixPageBoundaryAndReadFailure(t *testing.T) {
	db := receiptFixture(t)
	const rows = 1025
	if _, err := db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<1025)
		INSERT INTO bluesoc_live.events SELECT 'lab',n,'id-'||n FROM seq;
		INSERT INTO events SELECT workspace,event_id FROM bluesoc_live.events ORDER BY position`); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, rows)
	for i := range ids {
		ids[i] = fmt.Sprintf("id-%d", i+1)
	}
	q := deliveryQueue{StartedRows: rows, ConfirmedRows: rows}
	for _, journal := range []bool{false, true} {
		r := scanReceiptIDs(t.Context(), db, journal, "lab", ids, q)
		if r.Status != "PASS" || r.Verified != rows {
			t.Fatal("incomplete prefix", r)
		}
		// A single in-flight heartbeat can explain exactly one extra
		// record. The next planned but never issued ID must be rejected.
		tail := deliveryQueue{StartedRows: rows - 1, ConfirmedRows: rows - 2, Unconfirmed: 1}
		r = scanReceiptIDs(t.Context(), db, journal, "lab", ids, tail)
		if r.Status != "FAIL" || r.Failure != "unexpected_row" || r.FirstFailure != rows || r.Verified != rows-2 {
			t.Fatal("unissued record mistaken for a pending receipt", r)
		}
	}
	if _, err := db.Exec(`DELETE FROM events WHERE id='id-1025';
		UPDATE bluesoc_live.events SET position=1026 WHERE position=1025`); err != nil {
		t.Fatal(err)
	}
	for journal, kind := range map[bool]string{false: "missing_row", true: "sequence"} {
		r := scanReceiptIDs(t.Context(), db, journal, "lab", ids, q)
		if r.Status != "FAIL" || r.Failure != kind || r.FirstFailure != rows || r.Verified != rows-1 {
			t.Fatal("wrong ID scan result at page boundary", r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := scanReceiptIDs(ctx, db, true, "lab", ids, q); r.Status != "INCOMPLETE" || r.Verified != 0 {
		t.Fatal("unavailable scan classified as a proven disagreement", r)
	}
}
