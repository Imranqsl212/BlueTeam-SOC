package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/fleet"
	"bluesoc/internal/readers"
	"github.com/lib/pq"
)

func TestDriverPin(t *testing.T) {
	digest := hash([]byte("driver"))
	for _, test := range []struct {
		actual, pin     string
		provided, valid bool
	}{
		{digest, digest, true, true}, {digest, "", false, true}, {digest, "", true, false},
		{digest, strings.ToUpper(digest), true, false}, {digest, hash([]byte("different driver")), true, false},
		{"", "", false, false}, {strings.Repeat("z", 64), "", false, false},
	} {
		info := object{"executable_sha256": test.actual}
		if (checkDriver(info, test.pin, test.provided) == nil) != test.valid || info["pin_supplied"] != test.provided {
			t.Fatal("invalid executable pin result")
		}
	}
}

func TestSQLiteProjectionStreamsArrivalOrder(t *testing.T) {
	store, err := app.Open(filepath.Join(t.TempDir(), "projection.db"), app.Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	db, ctx := store.DB, t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO spaces VALUES('lab','synthetic','','','{}')`); err != nil {
		t.Fatal(err)
	}
	// Key order is intentionally the reverse of arrival order.
	for _, id := range []string{"z", "a"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO events VALUES('lab',?,'timestamp','checksum','{"ingested":"journal"}')`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO originals VALUES('lab',?,?)`, id, []byte("fixture-"+id)); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+projectionScan, "lab")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	for plan.Next() {
		var a, b, c int
		var detail string
		if err := plan.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Fatal("projection ordered using temporary sort")
		}
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, projectionScan, "lab")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, want := range []string{"z", "a"} {
		var id, digest, stamp, ingested string
		var raw []byte
		if !rows.Next() || rows.Scan(&id, &digest, &raw, &stamp, &ingested) != nil ||
			id != want || digest != "checksum" || string(raw) != "fixture-"+want || stamp != "timestamp" || ingested != "journal" {
			t.Fatal("unexpected streaming projection row")
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected projection tail")
	}
}

func TestPrefixAndReadFailureKinds(t *testing.T) {
	p := newProof()
	p.verified = 128
	p.originals = 128
	p.byKind["connection_test"] = 128
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{errors.New("private contents"), "read_error"},
		{nil, "early_end"},
		{&pq.Error{Code: "57014", Message: "private statement timeout"}, "statement_timeout"},
		{&pq.Error{Code: "57014", Message: "private"}, "query_cancelled"},
		{errors.Join(context.DeadlineExceeded, &pq.Error{Code: "57014", Message: "private"}), "deadline"},
		{context.Canceled, "cancelled"},
	} {
		out := object{}
		p.finish(out, time.Now(), readError("journal cursor", 129, tc.err))
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "private") || out["failure_kind"] != tc.kind || out["position"] != 129 ||
			out["verified_prefix_lower_bound"] != 128 || out["elapsed_ms"] == nil || out["status"] != "FAIL" {
			t.Fatal("missing or unbounded diagnostic", tc.kind)
		}
	}
}

func TestSourceHashAndClockProof(t *testing.T) {
	d := fleet.Device{ID: strings.Repeat("a", 32), Spec: fleet.Spec{Alias: "synthetic"}}
	r := journalRow{position: 129, id: d.ID + ":1", ingested: time.Unix(1234, 56000).UTC()}
	ingested := r.ingested.Format(time.RFC3339Nano)
	for _, b := range []batch{{device: 0, first: 1, rows: 1}, {device: 1, first: 1, rows: 1}, {device: 0, first: 1, rows: 1, health: true}} {
		row := b.payload(d)[0]
		planned := hash(row)
		envelope, err := readers.Convert("endpoint", string(row))
		if err != nil {
			t.Fatal(err)
		}
		r.raw = []byte(strings.TrimSuffix(envelope, "\n"))
		p := newProof()
		stamp := time.UnixMilli(1769947200000).UTC().Format("2006-01-02T15:04:05.000000000Z")
		if err := p.checkOriginal(&r, planned, stamp, ingested); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ plan, stamp, ingested, kind string }{
			{hash([]byte("wrong expected row")), stamp, ingested, "source_digest"},
			{planned, stamp + "0", ingested, "event_time"},
			{planned, stamp, ingested + "0", "ingest_time"},
		} {
			var detail *verificationError
			err := p.checkOriginal(&r, tc.plan, tc.stamp, tc.ingested)
			if !errors.As(err, &detail) || detail.category != tc.kind || detail.position != 129 || p.originals != 1 {
				t.Fatal("invalid source or timing not identified", tc.kind, err)
			}
		}
	}
}
