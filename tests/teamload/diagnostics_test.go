package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

func TestReconciliationDiagnostics(t *testing.T) {
	raw := []byte("private synthetic content")
	id := "synthetic-private-id"
	d := hash(raw)
	expected := map[string]string{id: d}
	record := journalRow{position: 129, id: id, digest: d, raw: raw}
	if e := record.check(129, id, d, raw, expected); e != nil {
		t.Fatal(e)
	}
	cases := []struct {
		reason string
		change func(*journalRow)
	}{
		{"journal sequence", func(r *journalRow) { r.position++ }},
		{"projection ID", func(r *journalRow) { r.id += "x" }},
		{"projection digest", func(r *journalRow) { r.digest = "x" }},
		{"journal bytes", func(r *journalRow) { r.raw = []byte("other") }},
	}
	for _, tc := range cases {
		r := record
		tc.change(&r)
		checkDiagnostic(t, r.check(129, id, d, raw, expected), tc.reason)
	}
	checkDiagnostic(t, record.check(129, id, d, raw, nil), "unplanned journal ID")
	checkDiagnostic(t, record.check(129, id, d, []byte("other"), expected), "projection checksum")
	for _, tc := range []struct {
		e    error
		part string
	}{
		{nil, "ended before"}, {context.DeadlineExceeded, "deadline"}, {context.Canceled, "cancelled"},
		{errors.New("private synthetic content"), "failed"},
		{&pq.Error{Code: "57014", Message: id}, "SQLSTATE 57014"},
	} {
		checkDiagnostic(t, readError("journal cursor", 129, tc.e), tc.part)
	}
}

func checkDiagnostic(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) || !strings.Contains(err.Error(), "129") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected bounded diagnostic %q with row position", part)
	}
}

func TestMissingCommitDoesNotImplyDifferentBytes(t *testing.T) {
	now := time.Unix(100, 0)
	var g clockGaps
	var samples commitSamples
	for i, v := range []sql.NullTime{{}, {Time: now.Add(-time.Second), Valid: true}, {Time: now.Add(time.Second), Valid: true}} {
		g.measure(&journalRow{position: 129 + i, ingested: now, committed: v}, &samples, false)
	}
	out := object{"ordered_records_verified": 131}
	if err := g.finish(out); err == nil || g.first != 129 || g.missing != 1 || g.reversed != 1 || len(samples.events) != 1 || out["ordered_records_verified"] != 131 || out["commit_clock_gaps"] == nil {
		t.Fatal("failed to distinguish clock and evidence completeness")
	}
}
