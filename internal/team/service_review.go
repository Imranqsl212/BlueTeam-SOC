package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"

	"bluesoc/internal/serviceid"
)

// ServiceReview pins the projected case, the named proposing principal and
// the currently eligible approvers. Removing and restoring the same role
// changes its grant audit sequence and invalidates a pending approval.
type ServiceReview struct {
	Workspace, CaseID, Proposer, Approver, Epoch string
	Version                                      int
	Approvers                                    []string
}

// ReviewService returns a digest at proposal time. Only a second, named,
// approved actor with the same digest may dispatch a bounded operation.
// The callback cannot read or write the evidence store. Shared grant and
// decision locks order a concurrent revocation or evidence change before or
// after dispatch. The caller records intent durably before reaching here.
func ReviewService(ctx context.Context, db *sql.DB, r ServiceReview, dispatch func()) (string, error) {
	return reviewService(ctx, db, r, dispatch, nil)
}

// CommitServiceFilter holds the same grant, projection and decision locks as
// ReviewService until a prepared local filter transaction has committed. The
// callback can only finish that existing SQLite transaction. All validation
// and SQL statements must run before acquiring these shared locks.
func CommitServiceFilter(ctx context.Context, db *sql.DB, r ServiceReview, commit func() error) (string, error) {
	if commit == nil || r.Approver == "" || r.Epoch == "" {
		return "", ErrDenied
	}
	return reviewService(ctx, db, r, nil, commit)
}

func reviewService(ctx context.Context, db *sql.DB, r ServiceReview, dispatch func(), commit func() error) (string, error) {
	if !serviceid.Workspace(r.Workspace) || !name.MatchString(r.CaseID) || !actorID(r.Proposer) || r.Version < 1 ||
		len(r.Approvers) == 0 || len(r.Approvers) > 64 || slices.Contains(r.Approvers, r.Proposer) ||
		r.Approver != "" && !slices.Contains(r.Approvers, r.Approver) ||
		dispatch != nil && (r.Approver == "" || r.Epoch == "") {
		return "", ErrDenied
	}
	return transact(ctx, db, func(tx *sql.Tx) (string, error) {
		h := sha256.New()
		ids := append(slices.Clone(r.Approvers), r.Proposer)
		slices.Sort(ids)
		eligible := false
		for i, id := range ids {
			if i > 0 && ids[i-1] == id || !actorID(id) {
				return "", ErrDenied
			}
			role, err := grant(ctx, tx, id, r.Workspace)
			if err == ErrDenied && id != r.Proposer && id != r.Approver {
				continue
			}
			if err != nil {
				return "", err
			}
			expected := "approver"
			if id == r.Proposer {
				expected = "analyst"
			}
			if role != expected {
				if id == r.Proposer || id == r.Approver {
					return "", ErrDenied
				}
				continue
			}
			var seq int64
			var matches bool
			if err = tx.QueryRowContext(ctx, `SELECT id,coalesce(new_role,'')=$3 FROM bluesoc_team.grant_audit
       WHERE workspace=$1 AND actor=$2 ORDER BY id DESC LIMIT 1`, r.Workspace, id, role).Scan(&seq, &matches); err != nil {
				return "", err
			}
			if seq <= 0 || !matches {
				return "", ErrStale
			}
			if expected == "approver" {
				eligible = true
			}
			fmt.Fprintf(h, "%s\t%s\t%s\t%d\n", r.Workspace, id, role, seq)
		}
		if !eligible {
			return "", ErrDenied
		}
		digest := hex.EncodeToString(h.Sum(nil))
		if r.Epoch != "" && r.Epoch != digest {
			return "", ErrStale
		}
		if err := requireProjection(ctx, tx, r.Workspace, true); err != nil {
			return "", err
		}
		var version int
		var disposition string
		err := tx.QueryRowContext(ctx, `SELECT version,disposition FROM bluesoc_team.decisions
     WHERE workspace=$1 AND case_id=$2 FOR SHARE`, r.Workspace, r.CaseID).Scan(&version, &disposition)
		if err == sql.ErrNoRows {
			return "", ErrStale
		}
		if err != nil {
			return "", err
		}
		if version != r.Version || disposition == "closed" || disposition == "benign" {
			return "", ErrStale
		}
		if err = ctx.Err(); err != nil {
			return "", err
		}
		if dispatch != nil {
			dispatch()
		}
		if commit != nil {
			if err := commit(); err != nil {
				return "", err
			}
		}
		return digest, nil
	})
}

// WithServiceApprover permits cleanup of an already active action even
// when a case has since closed or the original analyst has left the team.
func WithServiceApprover(ctx context.Context, db *sql.DB, w, actor string, dispatch func()) error {
	if !serviceid.Workspace(w) || dispatch == nil {
		return ErrDenied
	}
	_, err := transact(ctx, db, func(tx *sql.Tx) (bool, error) {
		role, err := grant(ctx, tx, actor, w)
		if err != nil {
			return false, err
		}
		if role != "approver" {
			return false, ErrDenied
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		dispatch()
		return true, nil
	})
	return err
}
