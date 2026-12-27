package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

type serviceProfile struct {
	servicesignals.Minimums
	Revision  string `json:"revision"`
	Changed   string `json:"changed_at"`
	Actor     string `json:"actor"`
	CanChange bool   `json:"can_change"`
}

type serviceRuleRow struct {
	Rule     string `json:"rule"`
	Route    string `json:"route"`
	Training bool   `json:"training"`
	Requests int    `json:"requests"`
	Before   bool   `json:"before"`
	After    bool   `json:"after"`
	Reason   string `json:"reason"`
}

type serviceComparison struct {
	servicesignals.Minimums
	Revision     string           `json:"revision"`
	ID           string           `json:"preview_id"`
	Expires      string           `json:"expires_at"`
	Observations int              `json:"observations"`
	Truncated    bool             `json:"truncated"`
	Rows         []serviceRuleRow `json:"rows"`
}

func readServiceProfile(tx *sql.Tx, w, sid string) (serviceProfile, error) {
	var out serviceProfile
	err := tx.QueryRow(`SELECT revision,denied,errors,actor,stamp FROM service_minima WHERE w=? AND sid=?`, w, sid).
		Scan(&out.Revision, &out.Denied, &out.Errors, &out.Actor, &out.Changed)
	if errors.Is(err, sql.ErrNoRows) {
		out.Minimums = servicesignals.StandardMinimums()
		out.Revision = hash(encode([]any{"service-initial", w, sid, servicesignals.Revision, out.Minimums}))
		return out, nil
	}
	if err == nil && (!out.Minimums.Valid() || len(out.Revision) != 64 || out.Changed == "" || out.Actor == "") {
		return out, errServiceMode
	}
	return out, err
}

// This preview is an immutable historical comparison. Arrivals after it are
// evaluated by the currently active rules until the administrator confirms.
func compareServiceRules(ctx context.Context, tx *sql.Tx, w string, item serviceDefinition, current serviceProfile, requested servicesignals.Minimums) (serviceComparison, error) {
	out := serviceComparison{Revision: current.Revision, Minimums: requested, Rows: []serviceRuleRow{}}
	ev, err := readServiceSample(ctx, tx, w, item.ID, httpServiceInput, signalRows+1,
		` AND json_extract(e.data,'$.kind')='http_request'`)
	if err != nil {
		return out, err
	}
	if len(ev) > signalRows {
		out.Truncated = true
		ev = ev[:signalRows]
	}
	out.Observations = len(ev)
	slices.Reverse(ev)
	for _, training := range []bool{false, true} {
		var group []model.Event
		for _, e := range ev {
			if trainingEvent(e) == training {
				group = append(group, e)
			}
		}
		scope := servicesignals.Scope{Workspace: w, Service: item.ID, Environment: item.Environment, Minimums: current.Minimums}
		if training {
			scope.Minimums = servicesignals.StandardMinimums()
		}
		before := servicesignals.Evaluate(scope, group)
		if !training {
			scope.Minimums = requested
		}
		after := servicesignals.Evaluate(scope, group)
		if len(before) != len(after) {
			return out, errServiceMode
		}
		for i, b := range before {
			if b.Rule != servicesignals.AuthDenials && b.Rule != servicesignals.APIErrors {
				continue
			}
			a := after[i]
			if a.Rule != b.Rule || a.Route != b.Route || a.Count != b.Count || !a.End.Equal(b.End) {
				return out, errServiceMode
			}
			reason := "unchanged"
			switch {
			case training:
				reason = "training"
			case b.Active && !a.Active:
				reason = "raised_minimum"
			case !b.Active && a.Active:
				reason = "lowered_minimum"
			}
			out.Rows = append(out.Rows, serviceRuleRow{Rule: b.Rule, Route: b.Route, Training: training, Requests: b.Count, Before: b.Active, After: a.Active, Reason: reason})
		}
	}
	return out, nil
}

func (s *Store) serviceAdminEpoch(ctx context.Context, w, actor string) (string, error) {
	if s.teamDB == nil {
		return "local", nil
	}
	if !s.serviceAuth.ActiveGrant(actor, "admin", w) {
		return "", team.ErrDenied
	}
	id, err := team.ServiceAdminEpoch(ctx, s.teamDB, w, actor)
	if errors.Is(err, team.ErrStale) {
		return "", stale
	}
	return strconv.FormatInt(id, 10), err
}

func (s *Store) serviceRules(tx *sql.Tx, r *http.Request, w string, item serviceDefinition, p []string) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, team.ErrInvalid
	}
	ctx := r.Context()
	sid := item.ID
	profile, err := readServiceProfile(tx, w, sid)
	if err != nil {
		return nil, err
	}
	admin := s.serviceCapabilities(ctx, w).Manage
	current, err := readAction(tx, w, sid, "", "")
	if err != nil {
		return nil, err
	}
	profile.CanChange = admin && (current == nil || !current.Proposal.live())
	response := func() obj { return obj{"scoped": true, "rules": servicesignals.Catalog(), "tuning": profile} }
	if len(p) == 3 && r.Method == http.MethodGet {
		return response(), nil
	}
	if len(p) != 4 || r.Method != http.MethodPost || p[3] != "preview" && p[3] != "apply" {
		return nil, sql.ErrNoRows
	}
	if !admin {
		return nil, team.ErrDenied
	}
	if !profile.CanChange {
		return nil, stale
	}
	actor, _ := serviceActor(ctx)
	var requested servicesignals.Minimums
	var revision, id string
	var confirm bool
	params := map[string]any{"revision": &revision, "min_denied": &requested.Denied, "min_errors": &requested.Errors}
	if p[3] == "apply" {
		params["confirm"], params["preview_id"] = &confirm, &id
	}
	if err := adminBody(r, params); err != nil || !requested.Valid() || len(revision) != 64 ||
		p[3] == "apply" && (!confirm || len(id) != 24) {
		return nil, team.ErrInvalid
	}
	if profile.Revision != revision {
		return nil, stale
	}
	if requested == profile.Minimums {
		return nil, team.ErrInvalid
	}
	epoch, err := s.serviceAdminEpoch(ctx, w, actor)
	if err != nil {
		return nil, err
	}
	if p[3] == "preview" {
		preview, err := compareServiceRules(ctx, tx, w, item, profile, requested)
		if err != nil {
			return nil, err
		}
		at := time.Now()
		preview.ID, preview.Expires = uid(), serviceStamp(at.Add(5*time.Minute))
		// Only the digest of a short-lived review ID is stored. Replacing
		// a draft discards the previous review for this actor and service.
		if _, err = tx.Exec(`DELETE FROM service_rule_reviews WHERE w=? AND sid=? AND (actor=? OR expires<=?)`,
			w, sid, actor, serviceStamp(at)); err != nil {
			return nil, err
		}
		_, err = tx.Exec(`INSERT INTO service_rule_reviews(w,sid,actor,token_hash,epoch,revision,denied,errors,created,expires,observations,truncated,comparison)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, w, sid, actor, hash(preview.ID), epoch, revision, requested.Denied, requested.Errors, serviceStamp(at), preview.Expires,
			preview.Observations, preview.Truncated, hash(encode(preview.Rows)))
		return preview, err
	}
	at := serviceStamp(time.Now())
	var observations int
	var truncated bool
	var digest string
	err = tx.QueryRow(`SELECT observations,truncated,comparison FROM service_rule_reviews WHERE w=? AND sid=? AND actor=? AND token_hash=? AND epoch=?
		AND revision=? AND denied=? AND errors=? AND created<=? AND expires>?`,
		w, sid, actor, hash(id), epoch, revision, requested.Denied, requested.Errors, at, at).Scan(&observations, &truncated, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, stale
	}
	if err != nil {
		return nil, err
	}
	previous := profile
	profile.Minimums = requested
	profile.Actor, profile.Changed = actor, at
	profile.Revision = hash(encode([]any{uid(), w, sid, revision, requested, actor, at, digest}))
	if _, err = tx.Exec(`INSERT INTO service_minima(w,sid,revision,denied,errors,actor,stamp) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(w,sid) DO UPDATE SET revision=excluded.revision,denied=excluded.denied,errors=excluded.errors,actor=excluded.actor,stamp=excluded.stamp`,
		w, sid, profile.Revision, requested.Denied, requested.Errors, actor, at); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM service_rule_reviews WHERE w=? AND sid=?", w, sid); err != nil {
		return nil, err
	}
	reason := fmt.Sprintf("Minimum paired denials changed from %d to %d. Minimum 5xx responses changed from %d to %d. Training uses the standard limits.", previous.Denied, requested.Denied, previous.Errors, requested.Errors)
	details := obj{"reason": reason, "version": profile.Revision, "previous": revision, "minimums": requested, "comparison": digest, "observations": observations, "truncated": truncated}
	if _, err = tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details) VALUES(?,?,'',?,?,'rules_changed',?)`, w, sid, at, actor, encode(details)); err != nil {
		return nil, err
	}
	if err = writeAudit(tx, r, w, "services/rules/apply/"+sid+"/"+profile.Revision); err != nil {
		return nil, err
	}
	return response(), nil
}
