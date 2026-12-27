package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	gw "bluesoc/internal/servicegateway"
	"bluesoc/internal/team"
)

// Reconciliation is read-only at the executor. A transport interruption or
// absent control must never be treated as evidence of an active or removed rule.
func (s *Store) reconcileGateway(ctx context.Context, w, sid string, g gw.State) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		a, err := readAction(tx, w, sid, "", "")
		if err != nil || a == nil || !a.Proposal.live() {
			return err
		}
		p := &a.Proposal
		before := p.Status
		reason := ""
		switch {
		case p.Status != "pending" && a.Binding != s.labSignature(w, sid):
			p.Status = "unconfirmed"
			reason = "The configured lab binding changed. The previous action requires independent verification."
		case g.Mode == gw.Conflict:
			p.Status = "conflict"
			reason = "The gateway configuration changed. The operator's revision was preserved."
		case p.Status == "pending":
			switch {
			case !p.timely(time.Now()):
				p.Status, p.EndReason, p.Ended = "expired", "approval_expired", now()
				reason = "The confirmation window ended without approval."
			case g.Verified && (g.Mode != gw.Observe || g.Version != p.PolicyVersion):
				p.Status = "stale"
				reason = "The observed gateway version changed."
			default:
				valid, err := s.pendingValid(ctx, tx, w, a)
				if err != nil {
					return err
				}
				if !valid {
					p.Status = "stale"
					reason = "The case, source, profile or role assignment changed. Review a new proposal."
				}
			}
		case !g.Verified:
			p.Status = "unconfirmed"
			reason = "Await an independent gateway verification before drawing conclusions."
		case a.SecondVersion != "" && g.Controls.SecondVersion != "" && g.Controls.SecondVersion != a.SecondVersion:
			p.Status = "conflict"
			reason = "The second site's control revision changed. No replacement was sent."
		case p.Started != "" && g.OperationID == p.Operation && !g.StartedAt.IsZero() && serviceStamp(g.StartedAt) != p.Started:
			p.Status = "conflict"
			reason = "The operation start changed. No replacement was sent."
		case confirmedActive(g, *p):
			if a.ActiveVersion != "" && a.ActiveVersion != g.Version {
				p.Status = "conflict"
				reason = "Another gateway revision is active."
			} else {
				p.Status, p.Started = "active", serviceStamp(g.StartedAt)
				a.ActiveVersion = g.Version
				a.SecondVersion = g.Controls.SecondVersion
				a.StopRequested = ""
				reason = "Verified one limited login read, an admitted order and an unchanged second service."
			}
		case confirmedEnd(g, *p):
			a.SecondVersion = g.Controls.SecondVersion
			p.Started, p.Ended, p.EndReason = serviceStamp(g.StartedAt), serviceStamp(g.EndedAt), g.EndReason
			p.Status = "rolled_back"
			if g.EndReason == "expired" {
				p.Status = "expired"
			}
			reason = "The login read is admitted in observation mode. Orders and the second service passed."
		case g.OperationID == p.Operation:
			p.Status = "unconfirmed"
			reason = "The executor receipt is missing one or more required controls."
		case g.Mode == gw.Observe && g.Version == p.PolicyVersion && p.Started == "":
			p.Status = "stale"
			reason = "The executor reports the original revision. Review a new proposal before trying again."
		default:
			p.Status = "conflict"
			reason = "The reported operation differs from the approved operation. No replacement was sent."
		}
		if before == p.Status {
			return nil
		}
		if g.Version != "" {
			a.LastVersion = g.Version
		}
		if p.Started != "" {
			a.Effect, err = s.computeEffect(ctx, tx, w, a, time.Now())
			if err != nil {
				return err
			}
		}
		return a.save(tx, w, "gateway", p.Status, reason)
	})
}

func (s *Store) decideAction(r *http.Request, w string, in actionInput, g gw.State, client *gw.Client) error {
	ctx := r.Context()
	actor, _ := serviceActor(ctx)
	rights := s.serviceCapabilities(ctx, w)
	var a *actionRecord
	var send bool
	// Commit the exact approved intent before an executor call. Never enqueue
	// pending decisions for automatic delivery after a reboot.
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = readAction(tx, w, "shop", in.caseID, in.id)
		if err != nil {
			return err
		}
		p := &a.Proposal
		if p.Revision != in.revision {
			return stale
		}
		var action, reason string
		switch in.action {
		case "cancel":
			if !rights.Approve && (!rights.Propose || p.Proposer != actor) {
				return team.ErrDenied
			}
			if p.Status == "cancelled" {
				return nil
			}
			if p.Status != "pending" {
				return stale
			}
			p.Status, p.EndReason, p.Ended = "cancelled", "cancelled", now()
			action, reason = "cancelled", "Proposal withdrawn before dispatch."
		case "approve":
			if !rights.Approve || s.teamDB != nil && p.Proposer == actor {
				return team.ErrDenied
			}
			if p.Approved != "" && p.Approver == actor && p.Status != "stale" {
				return nil
			}
			if p.Status != "pending" || g.Mode != gw.Observe || !g.Verified || g.Version != p.PolicyVersion {
				return stale
			}
			current, err := s.pendingValid(ctx, tx, w, a)
			if err != nil {
				return err
			}
			if !current {
				return stale
			}
			p.Status, p.Approver, p.Approved = "applying", actor, now()
			action, reason = "approved", "The reviewed profile, evidence, role assignments and gateway version matched."
			send = true
		case "rollback":
			if !rights.Approve {
				return team.ErrDenied
			}
			if p.Status == "rolled_back" || p.Status == "expired" && p.Started != "" {
				return nil
			}
			if p.Status != "active" || !confirmedActive(g, *p) || g.Version != a.ActiveVersion {
				return stale
			}
			p.Status = "rolling_back"
			a.StopRequested = now()
			action, reason = "rollback_requested", "Restore observation for this operation only."
			send = true
		default:
			return team.ErrInvalid
		}
		if err = a.save(tx, w, actor, action, reason); err != nil {
			return err
		}
		return writeAudit(tx, r, w, "services/protection/"+in.action+"/"+p.ID)
	})
	if err != nil || !send {
		return err
	}

	// A fresh check at dispatch closes the gap between the review screen and
	// the action. For Team, current actor grants and case version stay locked
	// through the bounded local call. No SQLite transaction spans that call.
	called := false
	var receipt gw.State
	dispatch := func() {
		if ctx.Err() != nil {
			return
		}
		p := a.Proposal
		if in.action == "approve" {
			if !p.timely(time.Now()) || s.teamDB != nil && !s.serviceAuth.ActiveGrant(p.Proposer, "analyst", w) {
				return
			}
			called = true
			receipt, _ = client.Apply(ctx, gw.Request{OperationID: p.Operation, ExpectedVersion: p.PolicyVersion, DurationSeconds: p.Duration})
		} else {
			called = true
			receipt, _ = client.Rollback(ctx, p.Operation)
		}
	}
	if in.action == "approve" {
		_, err = s.checkReview(ctx, w, a, actor, dispatch)
	} else if s.teamDB != nil {
		err = team.WithServiceApprover(ctx, s.teamDB, w, actor, dispatch)
	} else {
		dispatch()
	}
	if !called {
		// Never retry a failed admission. If this bookkeeping write is
		// interrupted, the next independent read reconciles the saved intent.
		if ctx.Err() == nil {
			fix := s.transaction(ctx, func(tx *sql.Tx) error {
				if in.action == "approve" {
					a.Proposal.Status = "stale"
				} else {
					a.Proposal.Status = "active"
					a.StopRequested = ""
				}
				return a.save(tx, w, "gateway", "admission_changed", "The final grant or evidence check failed. No command was sent.")
			})
			if fix != nil {
				return fix
			}
		}
		if err != nil && (!errors.Is(err, team.ErrDenied) || in.action == "rollback") {
			return err
		}
		return stale
	}
	// Persist the first bounded acknowledgement, including an uncertain
	// outcome. A separate Status query follows even if the reply was lost.
	if ctx.Err() == nil {
		if err = s.reconcileGateway(ctx, w, a.Proposal.Service, receipt); err != nil {
			return err
		}
	}
	return nil
}
