package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRetentionWindow(t *testing.T) {
	issued := time.Date(2026, 4, 30, 17, 51, 0, 0, time.UTC)
	now := issued.Add(52 * time.Second).In(time.FixedZone("local", 6*3600))
	req := RetentionRequest{KeepDays: 30, KeepLatest: 1}
	cutoff, err := retentionCutoff(now, req)
	if err != nil || cutoff.Format(time.RFC3339) != "2026-03-31T17:51:00Z" {
		t.Fatal(cutoff, err)
	}
	for _, bad := range []RetentionRequest{
		{}, {KeepDays: 29, KeepLatest: 1}, {KeepDays: 3651, KeepLatest: 1},
		{KeepDays: 30, KeepLatest: 0}, {KeepDays: 30, KeepLatest: 1001},
		{KeepDays: 30, KeepLatest: 1, Cutoff: "2026-03-31T17:51:00Z"},
		{KeepDays: 30, KeepLatest: 1, Confirm: "incomplete"},
	} {
		if _, err := retentionCutoff(now, bad); err != ErrInvalid {
			t.Fatal("accepted invalid request", bad, err)
		}
	}
	if _, err := retentionCutoff(now, RetentionRequest{KeepDays: 3650, KeepLatest: 1000}); err != nil {
		t.Fatal(err)
	}
	req.Confirm = strings.Repeat("1", 64)
	for _, bad := range []string{"2026-03-31T17:51:01Z", "2026-03-31T17:51:00.1Z", "2026-03-31T18:51:00+01:00", "invalid"} {
		req.Cutoff = bad
		if _, err := retentionCutoff(now, req); err != ErrInvalid {
			t.Fatal("accepted invalid cutoff", bad)
		}
	}
	req.Cutoff = cutoff.Format(time.RFC3339)
	if _, err := retentionCutoff(issued.Add(retentionTTL-time.Nanosecond), req); err != nil {
		t.Fatal(err)
	}
	for _, instant := range []time.Time{issued.Add(-time.Nanosecond), issued.Add(retentionTTL)} {
		if _, err := retentionCutoff(instant, req); err != ErrStale {
			t.Fatal("future or expired cutoff", err)
		}
	}
}

func confirmation(plan RetentionResult) RetentionRequest {
	return RetentionRequest{KeepDays: plan.KeepDays, KeepLatest: plan.KeepLatest, Cutoff: plan.Cutoff, Confirm: plan.Digest}
}

func TestPostgresRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a, b := clients(t, ctx)
	check(t, Migrate(ctx, a))
	check(t, Seed(ctx, a, append(slices.Clone(grants), Grant{"pat", "admin", "blue"}, Grant{"sam", "admin", "amber"})))
	exec := func(stmt string, args ...any) {
		t.Helper()
		_, err := a.ExecContext(ctx, stmt, args...)
		check(t, err)
	}
	count := func(stmt string) int {
		t.Helper()
		var n int
		check(t, a.QueryRowContext(ctx, stmt).Scan(&n))
		return n
	}
	policy := RetentionRequest{KeepDays: 30, KeepLatest: 2}
	preview := func(actor string) RetentionResult {
		t.Helper()
		res, err := RetainHistory(ctx, a, actor, "blue", policy)
		check(t, err)
		if res.Applied || res.Removed != 0 || len(res.Digest) != 64 || !strings.HasSuffix(res.Cutoff, "Z") {
			t.Fatal(res)
		}
		return res
	}
	reject := func(actor, w string, r RetentionRequest, expected error) {
		t.Helper()
		res, err := RetainHistory(ctx, b, actor, w, r)
		if err != expected || res != (RetentionResult{}) {
			t.Fatal("unexpected response", res, err)
		}
	}
	for _, user := range []string{"riley", "kim", "nora", "unknown", "local"} {
		reject(user, "blue", policy, ErrDenied)
	}
	empty := preview("sam")
	noop, err := RetainHistory(ctx, b, "sam", "blue", confirmation(empty))
	check(t, err)
	if empty.Eligible != 0 || noop.Applied || noop.Removed != 0 {
		t.Fatal(noop)
	}

	first, second, other := fixture(), fixture(), fixture()
	second.ID = "case-02"
	other.Workspace = "amber"
	for _, c := range []struct{ id, w string }{{first.ID, "blue"}, {second.ID, "blue"}, {other.ID, "amber"}} {
		base := fixture()
		base.ID, base.Workspace = c.id, c.w
		for v := 1; v <= 6; v++ {
			_, err := Update(ctx, a, "sam", base, Patch{Version: v, Note: ptr("private note"), Owner: ptr("assigned"), Disposition: ptr("investigating")})
			check(t, err)
		}
	}
	// Revision 3 is recent. Versions 6 and 7 have the oldest timestamps
	// despite being the newest revisions. Protect all three in each case.
	exec(`UPDATE bluesoc_team.history SET at=CASE
		WHEN version=3 THEN clock_timestamp()
		WHEN version>5 THEN '2000-01-01T00:00:00Z'::timestamptz
		ELSE '2001-01-01T00:00:00Z'::timestamptz END`)
	before, err := Read(ctx, a, "sam", first)
	check(t, err)
	plan := preview("sam")
	if plan.Eligible != 6 || plan.More {
		t.Fatal(plan)
	}
	raw, err := json.Marshal(plan)
	check(t, err)
	if strings.Contains(string(raw), "private note") || strings.Contains(string(raw), first.ID) {
		t.Fatal("plan exposed row content")
	}
	req := confirmation(plan)
	reject("pat", "blue", req, ErrStale)
	reject("sam", "amber", req, ErrStale)
	bad := req
	bad.Confirm = strings.Repeat("0", 64)
	reject("sam", "blue", bad, ErrStale)
	bad = req
	bad.KeepLatest++
	reject("sam", "blue", bad, ErrStale)
	bad = req
	at, err := time.Parse(time.RFC3339, bad.Cutoff)
	check(t, err)
	bad.Cutoff = at.Add(-time.Minute).Format(time.RFC3339)
	reject("sam", "blue", bad, ErrStale)
	revoked := confirmation(preview("pat"))
	exec("UPDATE bluesoc_team.grants SET role='viewer' WHERE workspace='blue' AND actor='pat'")
	reject("pat", "blue", revoked, ErrDenied)
	grantCount := count("SELECT count(*) FROM bluesoc_team.grant_audit")
	exec("UPDATE bluesoc_team.history SET note='amended' WHERE workspace='blue' AND case_id='case-01' AND version=2")
	reject("sam", "blue", req, ErrStale)
	req = confirmation(preview("sam"))
	// A journal failure must roll back the entire batch.
	exec("ALTER TABLE bluesoc_team.retention_audit ADD CONSTRAINT reject_audit CHECK (false)")
	reject("sam", "blue", req, ErrStore)
	exec("ALTER TABLE bluesoc_team.retention_audit DROP CONSTRAINT reject_audit")
	if count("SELECT count(*) FROM bluesoc_team.history") != 18 || count("SELECT count(*) FROM bluesoc_team.retention_audit") != 0 {
		t.Fatal("failed confirmation changed persistent data")
	}
	type outcome struct {
		result RetentionResult
		err    error
	}
	ch := make(chan outcome, 2)
	for _, pool := range []*sql.DB{a, b} {
		go func() {
			out, err := RetainHistory(ctx, pool, "sam", "blue", req)
			ch <- outcome{out, err}
		}()
	}
	var applied, stale int
	for range 2 {
		got := <-ch
		switch got.err {
		case ErrStale:
			stale++
		case nil:
			if !got.result.Applied || got.result.Removed != 6 || got.result.Digest != req.Confirm {
				t.Fatal(got.result)
			}
			applied++
		default:
			t.Fatal(got.err)
		}
	}
	if applied != 1 || stale != 1 {
		t.Fatal("plan reused", applied, stale)
	}
	if count("SELECT count(*) FROM bluesoc_team.history WHERE workspace='amber'") != 6 ||
		count("SELECT count(*) FROM bluesoc_team.history WHERE workspace='blue'") != 6 ||
		count("SELECT count(*) FROM bluesoc_team.history WHERE workspace='blue' AND version IN (3,6,7)") != 6 ||
		count("SELECT count(*) FROM bluesoc_team.grant_audit") != grantCount {
		t.Fatal("wrong protected records")
	}
	after, err := Read(ctx, b, "sam", first)
	check(t, err)
	if !reflect.DeepEqual(before, after) || len(after.Notes) != 6 {
		t.Fatal("current decision changed")
	}
	var logged string
	check(t, b.QueryRowContext(ctx, `SELECT digest FROM bluesoc_team.retention_audit
		WHERE cutoff=$1 AND keep_days=30 AND keep_latest=2 AND workspace='blue' AND operator='sam' AND removed=6`, req.Cutoff).Scan(&logged))
	if logged != req.Confirm || count("SELECT count(*) FROM bluesoc_team.retention_audit") != 1 {
		t.Fatal("missing or duplicate audit")
	}
	if next := preview("sam"); next.Eligible != 0 || next.More {
		t.Fatal(next)
	}
}

func TestPostgresRetentionBounded(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	a, b := clients(t, ctx)
	check(t, Migrate(ctx, a))
	check(t, Seed(ctx, a, grants))
	c := fixture()
	_, err := Read(ctx, a, "sam", c)
	check(t, err)
	_, err = a.ExecContext(ctx, `INSERT INTO bluesoc_team.history(workspace,case_id,version,actor,role,at,owner)
		SELECT 'blue','case-01',v,'sam','admin','2000-01-01T00:00:00Z','owner'
		FROM generate_series(2,503) AS v;
		UPDATE bluesoc_team.decisions SET version=503 WHERE workspace='blue'`)
	check(t, err)
	policy := RetentionRequest{KeepDays: 3650, KeepLatest: 1}
	plan, err := RetainHistory(ctx, a, "sam", "blue", policy)
	check(t, err)
	if !plan.More || plan.Eligible != 500 {
		t.Fatal(plan)
	}
	// Appending a new decision invalidates a preview even when the first
	// five hundred old revisions remain exactly the same.
	_, err = Update(ctx, b, "sam", c, Patch{Version: 503, Owner: ptr("fresh")})
	check(t, err)
	if _, err := RetainHistory(ctx, a, "sam", "blue", confirmation(plan)); err != ErrStale {
		t.Fatal(err)
	}
	for _, want := range []int{500, 2} {
		plan, err = RetainHistory(ctx, b, "sam", "blue", policy)
		check(t, err)
		if plan.More != (want == 500) || plan.Eligible != want {
			t.Fatal(plan)
		}
		applied, err := RetainHistory(ctx, a, "sam", "blue", confirmation(plan))
		check(t, err)
		if applied.Removed != want || !applied.Applied || applied.Digest != plan.Digest {
			t.Fatal(applied)
		}
	}
	var audit, remaining, latest int
	check(t, a.QueryRowContext(ctx, `SELECT (SELECT sum(removed) FROM bluesoc_team.retention_audit),
		count(*),max(version) FROM bluesoc_team.history`).Scan(&audit, &remaining, &latest))
	if audit != 502 || remaining != 1 || latest != 504 {
		t.Fatal(audit, remaining, latest)
	}
}
