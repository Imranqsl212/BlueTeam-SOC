package team

import (
	"bluesoc/internal/serviceid"
	"context"
	"database/sql"
)

// ServiceAdminEpoch binds a reviewed change to the exact current grant.
// Removing and restoring an admin role invalidates its earlier previews.
func ServiceAdminEpoch(ctx context.Context, db *sql.DB, w, actor string) (int64, error) {
	if !serviceid.Workspace(w) {
		return 0, ErrDenied
	}
	return transact(ctx, db, func(tx *sql.Tx) (int64, error) {
		role, err := grant(ctx, tx, actor, w)
		if err != nil {
			return 0, err
		}
		if role != "admin" {
			return 0, ErrDenied
		}
		var seq int64
		var same bool
		err = tx.QueryRowContext(ctx, `SELECT id,coalesce(new_role,'')='admin' FROM bluesoc_team.grant_audit
			WHERE workspace=$1 AND actor=$2 ORDER BY id DESC LIMIT 1`, w, actor).Scan(&seq, &same)
		if err != nil {
			return 0, err
		}
		if seq <= 0 || !same {
			return 0, ErrStale
		}
		if err = requireProjection(ctx, tx, w, true); err != nil {
			return 0, err
		}
		return seq, nil
	})
}
