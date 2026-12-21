package teamapi_test

import (
	"database/sql"
	"encoding/json"
	"testing"

	"bluesoc/internal/team"
)

const reconcilePath = "team/reconcile"

func accessSnapshot(t *testing.T, db *sql.DB, workspace string) string {
	t.Helper()
	var grants, journal string
	check(t, db.QueryRowContext(t.Context(), `SELECT
	 coalesce((SELECT string_agg(actor||':'||role, ',' ORDER BY actor) FROM bluesoc_team.grants WHERE workspace=$1),''),
	 coalesce((SELECT string_agg(id::text||':'||actor||':'||action||':'||coalesce(old_role,'')||':'||coalesce(new_role,''), ',' ORDER BY id) FROM bluesoc_team.grant_audit WHERE workspace=$1),'')`, workspace).Scan(&grants, &journal))
	return grants + "|" + journal
}

func requireFinding(t *testing.T, report team.ReconciliationReport, kind string) {
	t.Helper()
	for _, finding := range report.Findings {
		if finding.Kind == kind {
			return
		}
	}
	t.Fatalf("expected %q finding in %+v", kind, report.Findings)
}

func TestTeamGrantReconciliation(t *testing.T) {
	t.Run("authorization and read only clean snapshot", func(t *testing.T) {
		a, b, db, other := grantNodes(t)
		before := accessSnapshot(t, db, demo)
		var report team.ReconciliationReport
		check(t, json.Unmarshal(a.call(t, "admin", demo, "GET", reconcilePath, nil, 200), &report))
		if report.SchemaVersion != 2 || report.Completeness != "complete" || report.GrantCount != 5 || report.JournalCount != 5 || len(report.Findings) != 0 {
			t.Fatalf("unexpected clean report: %+v", report)
		}
		for _, actor := range []string{"reader", "editor", "reviewer"} {
			a.call(t, actor, demo, "GET", reconcilePath, nil, 403)
		}
		a.call(t, "", demo, "GET", reconcilePath, nil, 401)
		b.call(t, "admin", other, "GET", reconcilePath, nil, 403)
		a.call(t, "admin", demo, "GET", reconcilePath+"?workspace="+other, nil, 400)
		if after := accessSnapshot(t, db, demo); after != before {
			t.Fatalf("reconciliation changed grants or audit history\nbefore=%s\nafter=%s", before, after)
		}
	})

	t.Run("missing journal entry", func(t *testing.T) {
		a, _, db, _ := grantNodes(t)
		changeGrant(t, db, `DELETE FROM bluesoc_team.grant_audit WHERE workspace=$1 AND actor='reader'`, demo)
		before := accessSnapshot(t, db, demo)
		var report team.ReconciliationReport
		check(t, json.Unmarshal(a.call(t, "admin", demo, "GET", reconcilePath, nil, 200), &report))
		requireFinding(t, report, "missing_journal")
		if after := accessSnapshot(t, db, demo); after != before {
			t.Fatal("read-only reconciliation changed the damaged fixture")
		}
	})

	t.Run("missing effective grant", func(t *testing.T) {
		a, _, db, _ := grantNodes(t)
		_, err := db.ExecContext(t.Context(), `ALTER TABLE bluesoc_team.grants DISABLE TRIGGER grant_changes`)
		check(t, err)
		defer func() {
			if _, err := db.ExecContext(t.Context(), `ALTER TABLE bluesoc_team.grants ENABLE TRIGGER grant_changes`); err != nil {
				t.Error("could not restore the grant trigger in disposable test DB")
			}
		}()
		changeGrant(t, db, `DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor='reader'`, demo)
		_, err = db.ExecContext(t.Context(), `ALTER TABLE bluesoc_team.grants ENABLE TRIGGER grant_changes`)
		check(t, err)
		before := accessSnapshot(t, db, demo)
		var report team.ReconciliationReport
		check(t, json.Unmarshal(a.call(t, "admin", demo, "GET", reconcilePath, nil, 200), &report))
		requireFinding(t, report, "missing_grant")
		if after := accessSnapshot(t, db, demo); after != before {
			t.Fatal("read-only reconciliation inserted or changed a grant")
		}
	})

	t.Run("conflicting latest role", func(t *testing.T) {
		a, _, db, _ := grantNodes(t)
		changeGrant(t, db, `UPDATE bluesoc_team.grant_audit SET new_role='admin' WHERE id=(SELECT max(id) FROM bluesoc_team.grant_audit WHERE workspace=$1 AND actor='reader')`, demo)
		before := accessSnapshot(t, db, demo)
		var report team.ReconciliationReport
		check(t, json.Unmarshal(a.call(t, "admin", demo, "GET", reconcilePath, nil, 200), &report))
		requireFinding(t, report, "conflicting_state")
		if after := accessSnapshot(t, db, demo); after != before {
			t.Fatal("read-only reconciliation repaired or changed conflicting records")
		}
	})
}
