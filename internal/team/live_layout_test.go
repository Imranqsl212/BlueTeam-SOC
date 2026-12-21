package team

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lib/pq"
)

func TestLiveJournalSeparateWriteLocks(t *testing.T) {
	ctx, db, writer := liveTestClients(t)
	writer.SetMaxOpenConns(1)
	var first, other, leaf string
	one := liveEvent(t, liveTestDevice, 1, 1000)
	for i := range 20 {
		w := fmt.Sprintf("fleet-layout-%02d", i)
		check(t, BindLive(ctx, db, w, liveTestAuthority, liveTestRules))
		_, err := AppendLive(ctx, db, w, liveTestDevice, []LiveRow{one})
		check(t, err)
		var name string
		check(t, db.QueryRowContext(ctx, `SELECT c.relname FROM bluesoc_live.events e
			JOIN pg_catalog.pg_class c ON c.oid=e.tableoid WHERE workspace=$1 AND position=1`, w).Scan(&name))
		if first == "" {
			leaf, first = name, w
		} else if name != leaf {
			other = w
			break
		}
	}
	if other == "" {
		t.Fatal("all workspace inserts used one relation")
	}
	tx, err := db.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	// A table SHARE lock conflicts with INSERT on the chosen leaf only.
	// The same row identity is valid in both workspaces.
	_, err = tx.ExecContext(ctx, "LOCK TABLE ONLY bluesoc_live."+pq.QuoteIdentifier(leaf)+" IN SHARE MODE")
	check(t, err)
	_, err = writer.ExecContext(ctx, "SET lock_timeout = '300ms'")
	check(t, err)
	two := liveEvent(t, liveTestDevice, 2, 2000)
	got, err := AppendLive(ctx, writer, other, liveTestDevice, []LiveRow{two})
	check(t, err)
	if got != (LiveReceipt{Accepted: 1, Position: 2}) {
		t.Fatal("unrelated leaf did not advance")
	}
	if _, err = AppendLive(ctx, writer, first, liveTestDevice, []LiveRow{two}); err != ErrStore {
		t.Fatal("locked leaf unexpectedly accepted a write")
	}
	check(t, tx.Rollback())
	if head, err := LiveHead(ctx, writer, first); err != nil || head != 1 {
		t.Fatal("failed write moved the head")
	}
	got, err = AppendLive(ctx, writer, first, liveTestDevice, []LiveRow{one, two})
	check(t, err)
	if got != (LiveReceipt{Accepted: 1, Duplicates: 1, Position: 2}) {
		t.Fatalf("retry: %+v", got)
	}
}

func TestLiveLegacyJournalRemainsInPlace(t *testing.T) {
	ctx, db, reader := liveTestClients(t)
	_, err := db.ExecContext(ctx, strings.Replace(liveSchema, liveEventPartitions, "", 1))
	check(t, err)
	w := liveTestWorkspace
	check(t, BindLive(ctx, db, w, liveTestAuthority, liveTestRules))
	row := liveEvent(t, liveTestDevice, 1, 1000)
	_, err = AppendLive(ctx, db, w, liveTestDevice, []LiveRow{row})
	check(t, err)
	var oid int64
	check(t, db.QueryRowContext(ctx, "SELECT tableoid FROM bluesoc_live.events").Scan(&oid))
	check(t, BindLive(ctx, reader, w, liveTestAuthority, liveTestRules))
	var intact bool
	check(t, reader.QueryRowContext(ctx, `SELECT tableoid=$1 AND tableoid='bluesoc_live.events'::regclass AND raw=$2
	    FROM bluesoc_live.events WHERE position=1`, oid, row.Raw).Scan(&intact))
	if !intact {
		t.Fatal("startup rewrote a legacy journal")
	}
	got, err := AppendLive(ctx, reader, w, liveTestDevice, []LiveRow{row})
	check(t, err)
	if got != (LiveReceipt{Duplicates: 1, Position: 1}) {
		t.Fatal("legacy replay changed the journal")
	}
}

func TestLiveIncompletePartitionRestore(t *testing.T) {
	ctx, db, reader := liveTestClients(t)
	w := liveTestWorkspace
	check(t, BindLive(ctx, db, w, liveTestAuthority, liveTestRules))
	_, err := db.ExecContext(ctx, "DROP TABLE bluesoc_live.events_p15 CASCADE")
	check(t, err)
	if BindLive(ctx, reader, w, liveTestAuthority, liveTestRules) != ErrStore {
		t.Fatal("accepted partial partition restore")
	}
}
