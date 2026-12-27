package team

import (
	"context"
	"database/sql"

	"bluesoc/internal/serviceid"
	"github.com/lib/pq"
)

// ServiceDecision supports case selection and assignment counts.
// Notes and owner names are loaded by LiveReads for the final selection.
type ServiceDecision struct {
	Version  int
	Closed   bool
	Assigned bool
}

func ServiceDecisions(ctx context.Context, db *sql.DB, actor, w string, ids []string) (map[string]ServiceDecision, error) {
	if !serviceid.Workspace(w) || len(ids) == 0 || len(ids) > 100000 {
		return nil, ErrInvalid
	}
	for _, id := range ids {
		if !name.MatchString(id) {
			return nil, ErrInvalid
		}
	}
	return transact(ctx, db, func(tx *sql.Tx) (map[string]ServiceDecision, error) {
		if _, err := grant(ctx, tx, actor, w); err != nil {
			return nil, err
		}
		if err := requireProjection(ctx, tx, w, true); err != nil {
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT d.case_id,d.version,d.disposition IN ('closed','benign'),d.owner<>'',
			d.evidence IS NOT DISTINCT FROM s.digest `+liveDecisionVersions+` AND d.case_id=ANY($2::text[])`, w, pq.Array(ids))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := make(map[string]ServiceDecision, len(ids))
		for rows.Next() {
			var id string
			var d ServiceDecision
			var current bool
			if err := rows.Scan(&id, &d.Version, &d.Closed, &d.Assigned, &current); err != nil {
				return nil, err
			}
			if !current || d.Version < 1 {
				return nil, ErrStale
			}
			out[id] = d
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(out) != len(ids) {
			return nil, ErrStale
		}
		return out, nil
	})
}
