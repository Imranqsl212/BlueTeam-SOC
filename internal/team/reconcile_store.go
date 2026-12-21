package team

import (
	"context"
	"database/sql"
)

// ReconcileWorkspace reads the schema version, effective grants, and grant
// journal from one repeatable, read-only snapshot. It never writes grants or
// repairs the journal. Only an administrator with a current database grant
// can inspect this workspace report.
func ReconcileWorkspace(ctx context.Context, db *sql.DB, operator, workspace string) (ReconciliationReport, error) {
	return reconcileWorkspace(ctx, db, operator, workspace, true)
}

// ReconcileWorkspaceState is for trusted internal startup checks. Do not
// expose it directly at an API boundary; callers must apply their own access
// policy before returning a report.
func ReconcileWorkspaceState(ctx context.Context, db *sql.DB, workspace string) (ReconciliationReport, error) {
	return reconcileWorkspace(ctx, db, "", workspace, false)
}

func reconcileWorkspace(ctx context.Context, db *sql.DB, operator, workspace string, authorize bool) (ReconciliationReport, error) {
	if !name.MatchString(workspace) || authorize && !actorID(operator) {
		return ReconciliationReport{}, ErrDenied
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	defer tx.Rollback()
	if authorize {
		var role string
		if err := tx.QueryRowContext(ctx, `SELECT role FROM bluesoc_team.grants WHERE actor=$1 AND workspace=$2`, operator, workspace).Scan(&role); err != nil {
			if err == sql.ErrNoRows {
				return ReconciliationReport{}, ErrDenied
			}
			return ReconciliationReport{}, safeError(ctx, err)
		}
		if role != "admin" {
			return ReconciliationReport{}, ErrDenied
		}
	}
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT version FROM bluesoc_team.meta WHERE singleton`).Scan(&version); err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	grants := []Grant{}
	rows, err := tx.QueryContext(ctx, `SELECT actor,role,workspace FROM bluesoc_team.grants WHERE workspace=$1 ORDER BY actor`, workspace)
	if err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.Actor, &g.Role, &g.Workspace); err != nil {
			rows.Close()
			return ReconciliationReport{}, safeError(ctx, err)
		}
		grants = append(grants, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ReconciliationReport{}, safeError(ctx, err)
	}
	if err := rows.Close(); err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	journal := []GrantAuditRecord{}
	rows, err = tx.QueryContext(ctx, `SELECT id::text,workspace,actor,action,coalesce(old_role,''),coalesce(new_role,'')
		FROM bluesoc_team.grant_audit WHERE workspace=$1 ORDER BY id`, workspace)
	if err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	for rows.Next() {
		var e GrantAuditRecord
		if err := rows.Scan(&e.ID, &e.Workspace, &e.Actor, &e.Action, &e.Old, &e.New); err != nil {
			rows.Close()
			return ReconciliationReport{}, safeError(ctx, err)
		}
		journal = append(journal, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ReconciliationReport{}, safeError(ctx, err)
	}
	if err := rows.Close(); err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	report := ReconcileGrantSnapshot(version, grants, journal)
	if err := tx.Commit(); err != nil {
		return ReconciliationReport{}, safeError(ctx, err)
	}
	return report, nil
}
