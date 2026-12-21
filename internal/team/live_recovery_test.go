package team

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

// The explicit disposable-cluster opt-in is enforced by clients. Only its
// generated database names are used for this PostgreSQL recovery exercise.
func liveTestDSN(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var database string
	check(t, db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database))
	if !strings.HasPrefix(database, "bluesoc_team_test_") || !name.MatchString(database) {
		t.Fatal("expected a new disposable database")
	}
	return strings.Replace(os.Getenv("BLUESOC_TEST_POSTGRES"), " dbname=postgres ", " dbname="+database+" ", 1)
}

// This verifies a fresh restore of the two application schemas. The SQLite
// projection and device registry are separate parts of an installation.
func TestLivePostgresRecovery(t *testing.T) {
	ctx, src, _ := liveTestClients(t)
	dst, reader := clients(t, ctx)
	original, current := liveVersionedCase(t, ctx, src)
	w := current.Workspace
	_, err := LiveUpdate(ctx, src, "second", current, Patch{Version: 3, Note: ptr("second review")})
	check(t, err)
	_, err = src.ExecContext(ctx, `DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor='guest'`, w)
	check(t, err)
	events, err := LivePage(ctx, src, w, 0, 256)
	check(t, err)
	verifyLiveHistory(t, ctx, src, original, current)

	archive := filepath.Join(t.TempDir(), "team-live.dump")
	run := func(program string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGPASSFILE=/dev/null", "PGCONNECT_TIMEOUT=5"}
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s failed during isolated recovery: %v", program, err)
		}
	}
	run("pg_dump", "--no-password", "--no-owner", "--no-privileges", "--strict-names", "--format=custom",
		"--schema=bluesoc_team", "--schema=bluesoc_live", "--file", archive, "--dbname", liveTestDSN(t, ctx, src))
	run("pg_restore", "--no-password", "--no-owner", "--no-privileges", "--single-transaction", "--exit-on-error",
		"--dbname", liveTestDSN(t, ctx, dst), archive)

	check(t, Migrate(ctx, dst))
	check(t, BindLive(ctx, dst, w, liveTestAuthority, liveTestRules))
	check(t, Seed(ctx, dst, []Grant{{"guest", "viewer", w}}))
	check(t, PublishLive(ctx, dst, w, 2, []model.Case{current}))
	restored, err := LivePage(ctx, reader, w, 0, 256)
	check(t, err)
	if !reflect.DeepEqual(restored, events) {
		t.Fatal("restored ledger differs")
	}
	verifyLiveHistory(t, ctx, reader, original, current)
	if _, err = Role(ctx, reader, "guest", w); err != ErrDenied {
		t.Fatal("restore reinstated a revoked grant")
	}
	for actor, want := range map[string]string{"first": "analyst", "second": "admin"} {
		role, err := Role(ctx, reader, actor, w)
		if err != nil || role != want {
			t.Fatal("wrong role on recovered database")
		}
	}
	state, err := ReconcileWorkspaceState(ctx, reader, w)
	check(t, err)
	if len(state.Findings) != 0 {
		t.Fatal("restored access journal does not reconcile")
	}
	replay, err := AppendLive(ctx, dst, w, liveTestDevice, []LiveRow{liveEvent(t, liveTestDevice, 1, 3000)})
	check(t, err)
	if replay != (LiveReceipt{0, 1, 2}) {
		t.Fatal("replayed event became new after restore")
	}
	next, err := LiveUpdate(ctx, dst, "first", current, Patch{Version: 4, Note: ptr("restored")})
	check(t, err)
	if next.Version != 5 {
		t.Fatal("decision revision did not continue")
	}
	verifyLiveHistory(t, ctx, src, original, current)
}
