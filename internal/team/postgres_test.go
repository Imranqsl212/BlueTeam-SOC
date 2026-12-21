package team

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	_ "github.com/lib/pq"
)

var grants = []Grant{{"riley", "analyst", "blue"}, {"sam", "admin", "blue"}, {"kim", "viewer", "blue"}, {"nora", "approver", "blue"}, {"riley", "viewer", "amber"}, {"morgan", "admin", "amber"}}

func fixture() model.Case {
	return model.Case{ID: "case-01", Workspace: "blue", Source: "fixture", Host: "station", User: "training",
		Start: "2026-03-10T09:00:00Z", End: "2026-03-10T09:05:00Z", EventIDs: []string{"evt1", "evt2"},
		Alerts:  []model.Alert{{ID: "a1", EventID: "evt2", RuleID: "rule", Revision: "A", Reason: "matching image"}},
		Version: 99, Owner: "private", Disposition: "closed", Notes: []string{"local only"}}
}

func ptr(s string) *string { return &s }

// Require an explicit Unix socket on a disposable test cluster. Create a new
// database per run and never migrate the control DB.
func clients(t *testing.T, ctx context.Context) (*sql.DB, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("BLUESOC_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set BLUESOC_TEST_POSTGRES for a private disposable PostgreSQL Unix socket")
	}
	if !regexp.MustCompile(`^host=/[A-Za-z0-9_./-]+ port=[0-9]{1,5} user=[A-Za-z0-9_-]+ dbname=postgres sslmode=disable$`).MatchString(dsn) {
		t.Fatal("expected a disposable local Unix test socket as in docs/team-store.md")
	}
	open := func(input string) *sql.DB {
		db, err := sql.Open("postgres", input)
		if err != nil {
			t.Fatal("failed to open local PostgreSQL test pool")
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	control := open(dsn)
	dbname := "bluesoc_team_test_" + strings.ToLower(rand.Text())
	if _, err := control.ExecContext(ctx, "CREATE DATABASE "+dbname); err != nil {
		t.Fatal("failed to prepare isolated test database")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := control.ExecContext(cleanup, "DROP DATABASE "+dbname); err != nil {
			t.Error("could not clean up isolated test database")
		}
	})
	private := strings.Replace(dsn, " dbname=postgres ", " dbname="+dbname+" ", 1)
	return open(private), open(private)
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first, second := clients(t, ctx)
	exec := func(stmt string) {
		t.Helper()
		if _, err := first.ExecContext(ctx, stmt); err != nil {
			t.Fatal("test setup statement failed")
		}
	}
	created := make(chan error, 2)
	for _, pool := range []*sql.DB{first, second} {
		go func() { created <- Migrate(ctx, pool) }()
	}
	check(t, <-created)
	check(t, <-created)
	exec(`ALTER TABLE bluesoc_team.grants ADD CONSTRAINT test_seed CHECK (actor <> 'sam')`)
	if err := Seed(ctx, first, grants); err != ErrStore {
		t.Fatal("expected failed bootstrap")
	}
	if _, err := Role(ctx, second, "riley", "blue"); err != ErrDenied {
		t.Fatal("partial bootstrap")
	}
	exec(`ALTER TABLE bluesoc_team.grants DROP CONSTRAINT test_seed`)
	check(t, Seed(ctx, first, grants))
	check(t, Seed(ctx, second, []Grant{{"kim", "admin", "blue"}}))
	role, err := Role(ctx, first, "kim", "blue")
	check(t, err)
	if role != "viewer" {
		t.Fatal("bootstrap replay altered grants")
	}
	if spaces, err := List(ctx, second, "riley", "analyst"); err != nil || !slices.Equal(spaces, []string{"blue"}) {
		t.Fatal("workspace list")
	}
	digest := strings.Repeat("a0", 32)
	check(t, BindEvidence(ctx, first, "blue", digest))
	check(t, BindEvidence(ctx, second, "blue", strings.ToUpper(digest)))
	if BindEvidence(ctx, second, "blue", strings.Repeat("b", 64)) != ErrStale {
		t.Fatal("workspace evidence drift accepted")
	}
	check(t, BindEvidence(ctx, first, "blue", digest))
	check(t, BindEvidence(ctx, first, "amber", strings.Repeat("b", 64)))
	original := fixture()
	c, err := Read(ctx, first, "kim", original)
	check(t, err)
	if c.Version != 1 || c.Disposition != "open" || c.Owner != "" || len(c.Notes) != 0 || c.Notes == nil {
		t.Fatal("local decision leaked into Team")
	}
	for _, actor := range []string{"kim", "nora", "morgan", "unknown", "Riley"} {
		if _, err := Update(ctx, first, actor, c, Patch{Version: 1, Note: ptr("denied")}); err != ErrDenied {
			t.Fatal("unauthorized edit")
		}
	}
	if _, err := Read(ctx, first, "morgan", c); err != ErrDenied {
		t.Fatal("cross-workspace read")
	}
	if _, err := History(ctx, first, "morgan", "blue", c.ID); err != ErrDenied {
		t.Fatal("cross-workspace history")
	}
	if _, err := Role(ctx, first, "sam", "Blue"); err != ErrDenied {
		t.Fatal("workspace case folding")
	}
	next, err := Update(ctx, first, "riley", original, Patch{Version: 1, Owner: ptr("  riley "), Disposition: ptr("investigating"), Note: ptr("  synthetic note  ")})
	check(t, err)
	other, err := Read(ctx, second, "sam", original)
	check(t, err)
	if next.Version != 2 || next.Owner != "riley" || next.Disposition != "investigating" || !slices.Equal(next.Notes, []string{"synthetic note"}) || other.Version != 2 || !slices.Equal(other.Notes, next.Notes) {
		t.Fatal("independent read mismatch")
	}
	if _, err := Update(ctx, second, "sam", original, Patch{Version: 1, Owner: ptr("stale")}); err != ErrStale {
		t.Fatal("stale writer")
	}
	if _, err := Update(ctx, second, "sam", original, Patch{Version: 2, Owner: ptr("ignored"), Disposition: ptr("wrong")}); err != ErrInvalid {
		t.Fatal("invalid update")
	}
	// Force history insertion to fail after the decision UPDATE has run.
	exec(`ALTER TABLE bluesoc_team.history ADD CONSTRAINT test_history CHECK (note <> 'rollback')`)
	if _, err := Update(ctx, second, "sam", original, Patch{Version: 2, Note: ptr("rollback")}); err != ErrStore {
		t.Fatal("audit failure not returned safely")
	}
	after, err := Read(ctx, first, "kim", original)
	check(t, err)
	if !reflect.DeepEqual(after, next) {
		t.Fatal("failed update committed")
	}
	changed := fixture()
	changed.EventIDs = append(changed.EventIDs, "late")
	if _, err := Read(ctx, second, "sam", changed); err != ErrStale {
		t.Fatal("changed snapshot accepted")
	}
	if _, err := Update(ctx, second, "sam", changed, Patch{Version: 2, Owner: ptr("")}); err != ErrStale {
		t.Fatal("changed snapshot written")
	}
	amber := fixture()
	amber.Workspace = "amber"
	isolated, err := Read(ctx, second, "morgan", amber)
	check(t, err)
	if isolated.Version != 1 || len(isolated.Notes) != 0 {
		t.Fatal("same case id leaked across workspaces")
	}
	if _, err := Reads(ctx, first, "riley", []model.Case{c, amber}); err != ErrDenied {
		t.Fatal("mixed workspace batch")
	}
	if _, err := Reads(ctx, first, "riley", []model.Case{c, c}); err != ErrInvalid {
		t.Fatal("duplicate case id")
	}
	batch := make([]model.Case, 300)
	for i := range batch {
		batch[i] = fixture()
		batch[i].ID = fmt.Sprintf("case-load-%03d", len(batch)-i)
	}
	if _, err := Reads(ctx, first, "riley", append(batch, changed)); err != ErrStale {
		t.Fatal("partial drift accepted")
	}
	batch[0].Host = "new-bind"
	got, err := Reads(ctx, second, "kim", append(batch, c))
	check(t, err)
	if len(got) != 301 || got[300].Version != 2 {
		t.Fatal("batch mismatch")
	}
	for i, want := range batch {
		if got[i].ID != want.ID || got[i].Version != 1 || batch[i].Version != 99 {
			t.Fatal("batch ordering or caller mutation")
		}
	}
	t.Run("competing writers", func(t *testing.T) { checkWriters(t, ctx, first, second, original) })
	t.Run("bounded history", func(t *testing.T) {
		separate := fixture()
		separate.ID = "case-window"
		for v := 1; v <= 101; v++ {
			_, err := Update(ctx, first, "sam", separate, Patch{Version: v, Owner: ptr(fmt.Sprintf("owner-%d", v))})
			check(t, err)
		}
		// Force fresh sessions after successful commits.
		second.SetMaxIdleConns(0)
		defer second.SetMaxIdleConns(2)
		c, err := Read(ctx, second, "kim", separate)
		check(t, err)
		if c.Version != 102 || c.Owner != "owner-101" {
			t.Fatal("state lost on reconnect")
		}
		data, err := History(ctx, second, "kim", "blue", separate.ID)
		check(t, err)
		window := data.([]Change)
		if len(window) != 100 || window[0].Version != 3 || window[99].Version != 102 {
			t.Fatal("incorrect history window")
		}
		var count int
		if err := first.QueryRowContext(ctx, `SELECT count(*) FROM bluesoc_team.history WHERE workspace=$1 AND case_id=$2`, separate.Workspace, separate.ID).Scan(&count); err != nil || count != 101 {
			t.Fatal("older revisions missing")
		}
	})
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := Read(canceled, first, "riley", c); err != context.Canceled {
		t.Fatal("unexpected cancellation result")
	}
	exec(`UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='sam'`)
	if _, err := Update(ctx, second, "sam", original, Patch{Version: 3, Note: ptr("demoted")}); err != ErrDenied {
		t.Fatal("role change ignored")
	}
	exec(`DELETE FROM bluesoc_team.grants`)
	check(t, Migrate(ctx, first))
	check(t, Seed(ctx, second, grants))
	if _, err := Read(ctx, first, "riley", original); err != ErrDenied {
		t.Fatal("revocation overwritten by bootstrap")
	}
	exec(`UPDATE bluesoc_team.meta SET version=100`)
	if err := Migrate(ctx, second); err != ErrStore {
		t.Fatal("future migration version accepted")
	}
}

func checkWriters(t *testing.T, ctx context.Context, first, second *sql.DB, original model.Case) {
	t.Helper()
	// Release two clients onto the same revision simultaneously.
	start := make(chan struct{})
	writers := make(chan error, 2)
	for actor, pool := range map[string]*sql.DB{"sam": first, "riley": second} {
		go func() {
			<-start
			_, err := Update(ctx, pool, actor, original, Patch{Version: 2, Note: ptr(actor)})
			writers <- err
		}()
	}
	close(start)
	a, b := <-writers, <-writers
	if !(a == nil && b == ErrStale || b == nil && a == ErrStale) {
		t.Fatal("expected one winner and one conflict")
	}
	latest, err := Read(ctx, second, "nora", original)
	check(t, err)
	history, err := History(ctx, first, "kim", "blue", original.ID)
	check(t, err)
	edits := history.([]Change)
	if len(edits) != 2 || edits[0].Version != 2 || edits[0].Actor != "riley" || edits[0].Role != "analyst" || *edits[0].Note != "synthetic note" || *edits[0].Owner != "riley" || *edits[0].Disposition != "investigating" {
		t.Fatal("initial audit mismatch")
	}
	if latest.Version != 3 || len(latest.Notes) != 2 || edits[1].Version != 3 || edits[1].Actor != latest.Notes[1] || edits[1].Owner != nil || edits[1].Disposition != nil {
		t.Fatal("wrong winner or partial history")
	}
	if _, err := time.Parse(time.RFC3339Nano, edits[1].At); err != nil || !strings.HasSuffix(edits[1].At, "Z") {
		t.Fatal("invalid audit time")
	}
}
