package app

import (
	"context"
	"database/sql"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// The executor owns the deadline. This observer records external changes even
// when nobody has the case open. It cannot issue an apply or a rollback.
func (s *Store) watchGateway(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		check, cancel := context.WithTimeout(ctx, 7*time.Second)
		_ = s.observeGatewayState(check)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Store) observeGatewayState(ctx context.Context) error {
	lab := s.services.Lab
	if lab == nil || !s.protectionMu.TryLock() {
		return nil
	}
	defer s.protectionMu.Unlock()
	w := lab.Workspace
	var current *actionRecord
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		current, err = readAction(tx, w, "shop", "", "")
		return err
	})
	if err != nil || current == nil {
		return err
	}
	p := current.Proposal
	if p.live() {
		switch {
		case p.Status == "pending":
			// A foreground review rechecks grants and the case. Expiring a
			// proposal requires neither a user session nor a gateway request.
			if !p.timely(time.Now()) {
				err = s.reconcileGateway(ctx, w, "shop", gw.State{})
			}
		case current.Binding != s.labSignature(w, "shop"):
			// Never consult another configured executor about an old action.
			err = s.reconcileGateway(ctx, w, "shop", gw.State{Mode: gw.Unconfirmed})
		default:
			state, _ := gw.NewClient(lab.Socket).Status(ctx)
			err = s.reconcileGateway(ctx, w, "shop", state)
		}
	}
	if err != nil {
		return err
	}
	return s.captureRecentEffects(ctx, w, time.Now())
}

// The last access records can arrive after a successful rollback. Wait for
// a reader checkpoint past the end before persisting a comparable window.
// Limit work even if many operations were performed in a very short time.
func (s *Store) captureRecentEffects(ctx context.Context, w string, at time.Time) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM
			(SELECT id, status, plan FROM service_actions WHERE w=? AND sid='shop' ORDER BY rowid DESC LIMIT 8)
			WHERE status IN ('rolled_back','expired') AND json_extract(plan,'$.proposal.started_at')<>''
			AND json_extract(plan,'$.proposal.ended_at')>=? AND json_extract(plan,'$.effect.comparable')=0`,
			w, serviceStamp(at.Add(-2*time.Minute)))
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			a, err := readAction(tx, w, "shop", "", id)
			if err != nil {
				return err
			}
			if a.Binding != s.labSignature(w, "shop") {
				continue
			}
			effect, err := s.computeEffect(ctx, tx, w, a, at)
			if err != nil {
				return err
			}
			if effect.Comparable {
				a.Effect = effect
				if err := a.save(tx, w, "reader", "effect_confirmed", "Compared equal access-log intervals after the reader reached the end of the measurement."); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
