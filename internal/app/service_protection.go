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

type serviceProtection struct {
	Available   bool            `json:"available"`
	Reason      string          `json:"reason"`
	Profile     string          `json:"profile"`
	Route       string          `json:"route"`
	Duration    int             `json:"duration_seconds"`
	Policy      gw.State        `json:"policy"`
	Proposal    *actionProposal `json:"proposal,omitempty"`
	History     []actionEntry   `json:"history"`
	Preview     servicePreview  `json:"preview"`
	Effect      serviceEffect   `json:"effect"`
	CanPropose  bool            `json:"can_propose"`
	CanApprove  bool            `json:"can_approve"`
	CanCancel   bool            `json:"can_cancel"`
	CanRollback bool            `json:"can_rollback"`
}

type actionInput struct {
	action, id, revision, caseID, version string
}

// Only a preconfigured profile and the reviewed case can be selected.
// No client-supplied configuration, upstream, route, argument or duration.
func readProtectionRequest(r *http.Request, p []string) (actionInput, error) {
	var in actionInput
	switch {
	case r.Method == http.MethodGet && len(p) == 3:
		if r.URL.RawQuery != "" {
			q := r.URL.Query()
			in.caseID = q.Get("case")
			if len(q) != 1 || len(q["case"]) != 1 || !oneCase(in.caseID) {
				return in, team.ErrInvalid
			}
		}
	case r.Method == http.MethodPost && len(p) == 4 && r.URL.RawQuery == "":
		in.action = p[3]
		switch in.action {
		case "observe":
			if err := adminBody(r, map[string]any{}); err != nil {
				return in, err
			}
		case "propose":
			if err := adminBody(r, map[string]any{"case_id": &in.caseID, "policy_version": &in.version}); err != nil || !oneCase(in.caseID) || len(in.version) != 64 {
				return in, team.ErrInvalid
			}
		case "approve", "rollback", "cancel":
			var confirm bool
			if err := adminBody(r, map[string]any{"id": &in.id, "revision": &in.revision, "confirm": &confirm}); err != nil || !confirm || len(in.id) != 24 || len(in.revision) != 64 {
				return in, team.ErrInvalid
			}
		default:
			return in, sql.ErrNoRows
		}
	default:
		return in, sql.ErrNoRows
	}
	return in, nil
}

func (s *Store) protectionAPI(r *http.Request, w string, p []string) (any, error) {
	ctx := r.Context()
	sid := p[1]
	in, err := readProtectionRequest(r, p)
	if err != nil {
		return nil, err
	}
	// Check service and case ownership before any socket read or control.
	var enabled bool
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		item, _, err := serviceByID(tx, w, sid)
		if err != nil {
			return err
		}
		if in.id != "" {
			a, err := readAction(tx, w, sid, "", in.id)
			if err != nil {
				return err
			}
			if a.Proposal.Revision != in.revision {
				return stale
			}
			in.caseID = a.Proposal.CaseID
		}
		if in.caseID != "" {
			if _, err = serviceIssue(ctx, tx, w, sid, in.caseID); err != nil {
				return err
			}
		}
		enabled = sid == "shop" && s.services.labService(w, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		if in.action != "" {
			return nil, team.ErrDenied
		}
		return serviceProtection{Policy: gw.State{Mode: "unavailable"}, Reason: "unavailable", History: []actionEntry{}}, nil
	}
	rights := s.serviceCapabilities(ctx, w)
	switch in.action {
	case "observe":
		if !rights.Manage {
			return nil, team.ErrDenied
		}
	case "propose":
		if !rights.Propose {
			return nil, team.ErrDenied
		}
	case "approve", "rollback":
		if !rights.Approve {
			return nil, team.ErrDenied
		}
	case "cancel":
		if !rights.Propose && !rights.Approve {
			return nil, team.ErrDenied
		}
	}

	// Serialize the single lab command stream. Do not hold SQLite while waiting
	// for nginx, its probes or an executor acknowledgement.
	s.protectionMu.Lock()
	defer s.protectionMu.Unlock()
	if _, err = s.authorize(ctx, w); err != nil {
		return nil, err
	}
	client := gw.NewClient(s.services.Lab.Socket)
	policy, _ := client.Status(ctx)
	if err = s.reconcileGateway(ctx, w, sid, policy); err != nil {
		return nil, err
	}
	switch in.action {
	case "observe":
		if !policy.Verified || policy.Mode != gw.Observe {
			return nil, stale
		}
		if err = s.observeLab(r, w, policy); err != nil {
			return nil, err
		}
		policy, _ = client.Status(ctx)
	case "propose":
		if err = s.proposeAction(r, w, in, policy); err != nil {
			return nil, err
		}
	case "approve", "cancel", "rollback":
		if err = s.decideAction(r, w, in, policy, client); err != nil {
			return nil, err
		}
		// Always read the independently verified revision after dispatch,
		// including a lost response. Never repeat a mutation on an error.
		policy, _ = client.Status(ctx)
		if err = s.reconcileGateway(ctx, w, sid, policy); err != nil {
			return nil, err
		}
	}
	return s.readProtection(ctx, w, sid, in.caseID, policy)
}

func (s *Store) readProtection(ctx context.Context, w, sid, caseID string, policy gw.State) (serviceProtection, error) {
	out := serviceProtection{Available: true, Profile: gw.Profile, Route: gw.Route, Duration: s.services.Lab.Seconds,
		Policy: policy, Reason: policy.Reason, Effect: serviceEffect{Reason: "insufficient_data"}}
	actor, _ := serviceActor(ctx)
	rights := s.serviceCapabilities(ctx, w)
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		at := time.Now()
		a, err := readAction(tx, w, sid, caseID, "")
		if err != nil {
			return err
		}
		latest, err := readAction(tx, w, sid, "", "")
		if err != nil {
			return err
		}
		out.History, err = actionHistory(tx, w, sid, caseID)
		if err != nil {
			return err
		}
		out.Preview, err = s.previewGateway(ctx, tx, w, at)
		if err != nil {
			return err
		}
		observing := policy.Verified && policy.Mode == gw.Observe
		if a != nil {
			p := a.Proposal
			out.Proposal = &p
			if caseID == "" {
				caseID = p.CaseID
			}
			if p.Status == "pending" {
				out.Preview = a.Forecast
				out.CanCancel = rights.Approve || rights.Propose && actor == p.Proposer
				out.CanApprove = rights.Approve && observing && policy.Version == p.PolicyVersion && p.timely(at) &&
					(s.teamDB == nil || actor != p.Proposer)
			}
			out.CanRollback = rights.Approve && p.Status == "active" && confirmedActive(policy, p)
			out.Effect, err = s.reportedEffect(ctx, tx, w, a, at)
			if err != nil {
				return err
			}
		}
		if observing && rights.Propose && caseID != "" && (latest == nil || !latest.Proposal.live()) {
			issue, err := serviceIssue(ctx, tx, w, sid, caseID)
			if err != nil {
				return err
			}
			if serviceActionable(issue) {
				_, err = s.readyShop(ctx, tx, w, sid)
				out.CanPropose = err == nil
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) proposeAction(r *http.Request, w string, in actionInput, policy gw.State) error {
	if !policy.Verified || policy.Mode != gw.Observe || in.version != policy.Version {
		return stale
	}
	ctx := r.Context()
	actor, _ := serviceActor(ctx)
	return s.transaction(ctx, func(tx *sql.Tx) error {
		item, err := s.readyShop(ctx, tx, w, "shop")
		if err != nil {
			return err
		}
		issue, err := serviceIssue(ctx, tx, w, "shop", in.caseID)
		if err != nil {
			return err
		}
		if !serviceActionable(issue) {
			return stale
		}
		old, err := readAction(tx, w, "shop", "", "")
		if err != nil {
			return err
		}
		if old != nil && old.Proposal.live() {
			p := old.Proposal
			if p.CaseID == in.caseID && p.PolicyVersion == in.version && p.Proposer == actor && p.Status == "pending" {
				return nil
			}
			return stale
		}
		at := time.Now()
		forecast, err := s.previewGateway(ctx, tx, w, at)
		if err != nil {
			return err
		}
		a := actionRecord{Proposal: actionProposal{ID: uid(), Operation: uid(), CaseID: in.caseID, Service: item.ID, Environment: item.Environment,
			Route: gw.Route, Profile: gw.Profile, Duration: s.services.Lab.Seconds, PolicyVersion: policy.Version, Evidence: issue.Case.Version,
			Expires: serviceStamp(at.Add(5 * time.Minute)), Created: serviceStamp(at), Proposer: actor, Reason: issue.Reason, Status: "pending"},
			Forecast: forecast, Binding: s.labSignature(w, item.ID), LastVersion: policy.Version}
		a.Epoch, err = s.checkReview(ctx, w, &a, "", nil)
		if err != nil {
			return err
		}
		a.Proposal.Revision = a.seal(w)
		if err = a.save(tx, w, actor, "proposed", issue.Reason); err != nil {
			return err
		}
		return writeAudit(tx, r, w, "services/protection/propose/"+a.Proposal.ID)
	})
}

func confirmedActive(g gw.State, p actionProposal) bool {
	c := g.Controls
	return g.Mode == gw.Active && g.Verified && g.OperationID == p.Operation && g.Version != "" && g.Version != p.PolicyVersion &&
		c.Login == 429 && c.Decision == "REJECTED" && c.Orders == 200 && c.Second == 200 && c.SecondVersion != "" &&
		!g.StartedAt.IsZero() && g.EndedAt.IsZero() && g.ExpiresAt.Equal(g.StartedAt.Add(time.Duration(p.Duration)*time.Second)) &&
		p.Duration > 0 && p.Duration <= gw.DefaultSeconds && !time.Now().Before(g.StartedAt) && time.Now().Before(g.ExpiresAt)
}

func confirmedEnd(g gw.State, p actionProposal) bool {
	c := g.Controls
	return g.Mode == gw.Observe && g.Verified && g.OperationID == p.Operation && g.Version != "" &&
		c.Login == 200 && c.Decision == "REJECTED_DRY_RUN" && c.Orders == 200 && c.Second == 200 && c.SecondVersion != "" &&
		!g.StartedAt.IsZero() && !g.EndedAt.IsZero() && !g.EndedAt.Before(g.StartedAt) &&
		g.ExpiresAt.Equal(g.StartedAt.Add(time.Duration(p.Duration)*time.Second)) && g.Version != p.PolicyVersion &&
		(g.EndReason == "manual" || g.EndReason == "expired")
}

func (s *Store) pendingValid(ctx context.Context, tx *sql.Tx, w string, a *actionRecord) (bool, error) {
	p := a.Proposal
	issue, err := serviceIssue(ctx, tx, w, p.Service, p.CaseID)
	if err != nil {
		return false, err
	}
	if !serviceActionable(issue) || issue.Case.Version != p.Evidence || !p.timely(time.Now()) || a.Binding != s.labSignature(w, p.Service) {
		return false, nil
	}
	if _, err = s.readyShop(ctx, tx, w, p.Service); err != nil {
		if errors.Is(err, errExercise) || errors.Is(err, team.ErrDenied) {
			return false, nil
		}
		return false, err
	}
	if _, err = s.checkReview(ctx, w, a, "", nil); err != nil {
		if errors.Is(err, team.ErrDenied) || errors.Is(err, team.ErrStale) || errors.Is(err, stale) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
