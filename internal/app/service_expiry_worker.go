package app

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type expiryTarget struct{ w, sid, revision string }

// Only a confirmed operator policy can wake an idle worker. No timer runs in
// ordinary workspaces. Configuration changes wake a disabled worker as well.
func (s *Store) serviceExpiryWorker(ctx context.Context) {
	for ctx.Err() == nil {
		work, backlog, err := s.sweepServices(ctx, time.Now().UTC())
		var tick <-chan time.Time
		var timer *time.Timer
		if work || err != nil {
			period := time.Minute
			if backlog && err == nil {
				period = 5 * time.Second
			}
			timer = time.NewTimer(period)
			tick = timer.C
		}
		select {
		case <-ctx.Done():
		case <-s.expiryWake:
		case <-tick:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (s *Store) sweepServices(ctx context.Context, at time.Time) (bool, bool, error) {
	if s.teamDB != nil {
		return false, false, nil
	}
	var targets []expiryTarget
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var enabled bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='service_retention')`).Scan(&enabled); err != nil || !enabled {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.w,p.sid,p.revision FROM service_retention p JOIN service_spaces s USING(w)
              WHERE s.profile='lite' AND p.hours>0 ORDER BY p.swept,p.w,p.sid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t expiryTarget
			if err := rows.Scan(&t.w, &t.sid, &t.revision); err != nil {
				return err
			}
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil || len(targets) == 0 {
		return false, false, err
	}
	var first error
	var backlog bool
	for _, target := range targets {
		if ctx.Err() != nil {
			return true, backlog, ctx.Err()
		}
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		more, err := s.expireTarget(bounded, target, at)
		cancel()
		backlog = backlog || more
		if err != nil && ctx.Err() == nil {
			if first == nil {
				first = err
			}
			note, stop := context.WithTimeout(ctx, 500*time.Millisecond)
			// Only the current policy may be marked. The failed transaction
			// has already returned all three representations to their owner.
			_, _ = s.DB.ExecContext(note, `UPDATE service_retention SET paused='storage' WHERE w=? AND sid=? AND revision=? AND hours>0 AND paused<>'storage'`,
				target.w, target.sid, target.revision)
			stop()
		}
	}
	return true, backlog, first
}

func (s *Store) expireTarget(ctx context.Context, target expiryTarget, at time.Time) (bool, error) {
	var more bool
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		st, err := s.storageHeader(ctx, tx, target.w, target.sid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Hours == 0 || st.revision != target.revision || st.Profile != "lite" {
			return nil
		}
		if st.Paused != "" && st.Paused != "storage" {
			return nil
		}
		plan, err := dueExpiry(ctx, tx, st.Workspace, st.Service, expireBefore(at, st.Hours))
		if err != nil {
			return err
		}
		more = len(plan.batch) == expiryBatch
		return s.expireServiceBatch(ctx, tx, st, plan, at)
	})
	return more, err
}
