package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A sender issues only one batch at a time per workspace and stops that
// queue at the first non-fresh receipt. Its successful receipts therefore
// name a prefix of the independently checked orderedIDs, even on cancellation.
// An in-flight batch may have committed without a reply. Report that tail
// separately and never count it as acknowledged.
type receiptScan struct {
	Status       string `json:"status"`
	Rows         int    `json:"rows_read"`
	Verified     int    `json:"verified_prefix_lower_bound"`
	Beyond       int    `json:"rows_beyond_receipts"`
	FirstFailure int    `json:"first_failure_position,omitempty"`
	Failure      string `json:"failure_kind,omitempty"`
}

// Compare each store independently against the sender. Both stores could
// otherwise agree on the same wrong IDs. Bound PostgreSQL sorts and scan
// SQLite in insertion order, skipping any unrelated workspace's rowids.
func scanReceiptIDs(ctx context.Context, db *sql.DB, journal bool, scope string, ids []string, q deliveryQueue) receiptScan {
	scan := receiptScan{Status: "PASS"}
	fail := func(status, kind string, position int) {
		if scan.Status == "PASS" {
			scan.Status, scan.Failure, scan.FirstFailure = status, kind, position
		}
	}
	const page = 1024
	query := "SELECT rowid,id FROM events NOT INDEXED WHERE w=? AND rowid>? ORDER BY rowid LIMIT ?"
	if journal {
		query = "SELECT position,event_id FROM bluesoc_live.events WHERE workspace=$1 AND position>$2 ORDER BY position LIMIT $3"
	}
	var after int64
	for {
		rows, err := db.QueryContext(ctx, query, scope, after, page)
		if err != nil {
			fail("INCOMPLETE", "query", scan.Rows+1)
			return scan
		}
		before := scan.Rows
		for rows.Next() {
			var id string
			if err := rows.Scan(&after, &id); err != nil {
				rows.Close()
				fail("INCOMPLETE", "scan", scan.Rows+1)
				return scan
			}
			scan.Rows++
			i := scan.Rows
			if i > q.ConfirmedRows {
				scan.Beyond++
			}
			switch {
			case journal && after != int64(i):
				fail("FAIL", "sequence", i)
			case i > q.StartedRows || i > len(ids):
				fail("FAIL", "unexpected_row", i)
			case id != ids[i-1]:
				fail("FAIL", "identity", i)
			case i <= q.ConfirmedRows && scan.Status == "PASS":
				scan.Verified++
			}
		}
		if err := rows.Close(); err != nil || rows.Err() != nil {
			fail("INCOMPLETE", "cursor", scan.Rows+1)
			return scan
		}
		if scan.Rows-before < page {
			break
		}
	}
	if scan.Rows < q.ConfirmedRows {
		fail("FAIL", "missing_row", scan.Rows+1)
	}
	return scan
}

// Call after the issuers and SSE readers join and before closing the stores.
// This diagnostic covers identities only. It never awards full-trial credit
// for an interrupted run or replaces byte, clock and subscription checks.
func checkReceiptPrefixes(ctx context.Context, nodes []*partition, out object) error {
	start := time.Now()
	report := object{"status": "INCOMPLETE", "scope": "Ordered IDs of fresh receipts only. SSE shortfalls and excess frames are measured separately per subscriber at close."}
	out["receipt_prefix"] = report
	defer func() { report["elapsed_ms"] = milliseconds(time.Since(start)) }()
	queues, ok := out["delivery_queues"].([spaces]deliveryQueue)
	if !ok || len(nodes) != spaces {
		return errors.New("missing receipt queues for ordered ID check")
	}
	var confirmed, verified, missing, extra, pgTail, sqliteTail int
	status := "PASS"
	var workspaces []object
	for i, n := range nodes {
		q := queues[i]
		inFlight := q.StartedRows - q.ConfirmedRows
		if n == nil || n.scope != spaceName(i) || q.Workspace != i || q.ConfirmedRows < 0 || q.StartedRows > len(n.orderedIDs) ||
			q.Unconfirmed < 0 || q.Unconfirmed > 1 || q.Started != q.Confirmed+q.Unconfirmed ||
			inFlight < q.Unconfirmed || inFlight > q.Unconfirmed*hotBatch {
			return errors.New("invalid workspace receipt prefix")
		}
		pg := scanReceiptIDs(ctx, n.pg, true, n.scope, n.orderedIDs, q)
		local := scanReceiptIDs(ctx, n.store.DB, false, n.scope, n.orderedIDs, q)
		pgTail += pg.Beyond
		sqliteTail += local.Beyond
		for _, check := range []receiptScan{pg, local} {
			if check.Status == "FAIL" || status == "PASS" {
				status = check.Status
			}
		}
		short, over := 0, 0
		for _, f := range n.streamsOpen {
			short += max(0, q.ConfirmedRows-len(f.delay))
			over += max(0, len(f.delay)-q.ConfirmedRows)
		}
		both := min(pg.Verified, local.Verified)
		workspaces = append(workspaces, object{"workspace_index": i, "confirmed_rows": q.ConfirmedRows,
			"postgres": pg, "sqlite": local, "verified_in_both": both,
			"sse_short_at_close": short, "sse_beyond_receipts": over})
		confirmed += q.ConfirmedRows
		verified += both
		missing += short
		extra += over
	}
	report["workspaces"] = workspaces
	report["confirmed_rows"], report["verified_in_both"] = confirmed, verified
	report["sse_short_at_close"], report["sse_beyond_receipts"] = missing, extra
	report["status"] = status
	if status != "PASS" {
		return errors.New("receipt ID check failed or incomplete")
	}
	// These IDs matched issued rows beyond the fresh receipts. SQLite may
	// catch up to a committed journal tail only when the application reopens.
	report["postgres_rows_without_receipt"] = pgTail
	report["sqlite_rows_without_receipt"] = sqliteTail
	return nil
}

// A signal may arrive during delivery or interrupt the first scan. Retry
// only an incomplete read, never an observed discrepancy or a completed scan.
func checkStoppedReceipts(ctx context.Context, nodes []*partition, out object) {
	previous, _ := out["receipt_prefix"].(object)
	deadline, bounded := ctx.Deadline()
	interrupted := bounded && errors.Is(context.Cause(ctx), context.Canceled)
	if previous != nil && (!interrupted || previous["status"] != "INCOMPLETE") {
		return
	}
	if interrupted {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(context.WithoutCancel(ctx), minDeadline(deadline, time.Now().Add(30*time.Second)))
		defer cancel()
	}
	_ = checkReceiptPrefixes(ctx, nodes, out)
}
