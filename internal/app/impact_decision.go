package app

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/team"
)

func (s *Store) reviewImpact(ctx context.Context, c impactCheck, approver, epoch string, commit func() error) (string, error) {
	if s.teamDB == nil || !s.serviceAuth.ActiveGrant(c.Author, "analyst", c.Workspace) {
		return "", team.ErrDenied
	}
	var reviewers []string
	for id, role := range s.teamPolicy[c.Workspace] {
		if role == "approver" && s.serviceAuth.ActiveGrant(id, role, c.Workspace) {
			reviewers = append(reviewers, id)
		}
	}
	if approver != "" && !slices.Contains(reviewers, approver) {
		return "", team.ErrDenied
	}
	q := team.ServiceReview{Workspace: c.Workspace, CaseID: c.CaseID, Version: c.CaseVersion, Proposer: c.Author, Approver: approver, Approvers: reviewers, Epoch: epoch}
	if commit != nil {
		return team.CommitServiceFilter(ctx, s.teamDB, q, commit)
	}
	return team.ReviewService(ctx, s.teamDB, q, nil)
}

func (s *Store) decideImpact(r *http.Request, w, actor, role, id, op string) (impactSummary, error) {
	empty := impactSummary{}
	ctx := r.Context()
	r.Body = http.MaxBytesReader(nil, r.Body, 256<<10)
	var confirm struct {
		Confirm bool          `json:"confirm"`
		Input   impactRequest `json:"input"`
	}
	if err := body(r, &confirm); err != nil || !confirm.Confirm {
		return empty, team.ErrInvalid
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	rec, err := impactByID(tx, w, id)
	if err != nil {
		return empty, err
	}
	c := &rec.Check
	shared := s.teamDB != nil
	if shared {
		if op == "submit" {
			if role != "analyst" || actor != c.Author || c.Role != "analyst" {
				return empty, team.ErrDenied
			}
		} else if role != "approver" || actor == c.Author || c.Role != "analyst" {
			return empty, team.ErrDenied
		}
	} else if op != "activate" || actor != c.Author || role != c.Role || (role != "local" && role != "admin") {
		return empty, team.ErrDenied
	}
	if c.Status != ruleimpact.Pass || c.Report.Status != ruleimpact.Pass || !c.RequiredHere || c.Token == "" || c.Action == "inspect" || len(c.Report.Limitations) != 0 {
		return empty, impactBlocked
	}
	if r.Header.Get("If-Match") != c.Token || len(r.Header.Values("If-Match")) != 1 || expiredImpact(c.impactSummary) ||
		encode(confirm.Input) != encode(c.Input) || hash(c.Input.Rule) != c.Report.CandidateDigest ||
		c.Report.Engine != detect.EngineVersion || c.Report.Mapping != detect.MappingVersion || c.outdatedCoverage() {
		return empty, impactStale
	}
	if shared && op != "submit" {
		if c.Stage != "pending" {
			return empty, impactStale
		}
	} else if c.Stage != "checked" {
		return empty, impactStale
	}
	list, err := impactIndex(tx, w)
	if err != nil {
		return empty, err
	}
	newest := slices.IndexFunc(list, func(v impactSummary) bool { return v.Author == c.Author && v.CaseID == c.CaseID })
	if newest < 0 || list[newest].ID != id {
		return empty, impactStale
	}
	var current impactPlan
	if err = s.prepareImpact(ctx, tx, w, c.Author, c.Role, c.Input, &current, false); err != nil {
		return empty, err
	}
	if current.record.Binding != rec.Binding || current.record.Check.Action != c.Action || !current.record.Check.RequiredHere || len(current.limitations) > 0 {
		return empty, impactStale
	}
	if _, err = s.authorize(ctx, w); err != nil {
		return empty, err
	}
	if shared && (c.Action != "submit" || rec.Epoch == "") {
		return empty, team.ErrDenied
	}
	if op == "submit" {
		if _, err = s.reviewImpact(ctx, *c, "", rec.Epoch, nil); err != nil {
			return empty, err
		}
		c.Stage = "pending"
	} else {
		c.Reviewer = actor
		c.Decided = now()
		if op == "reject" {
			c.Stage = "rejected"
		} else {
			c.Stage = "active"
			if err = s.applyImpact(tx, r, c); err != nil {
				return empty, err
			}
		}
	}
	if err = saveImpact(tx, rec); err != nil {
		return empty, err
	}
	if err = writeAudit(tx, r, w, "rule-impact/"+op+"/"+id); err != nil {
		return empty, err
	}
	if shared && op != "submit" {
		_, err = s.reviewImpact(ctx, *c, actor, rec.Epoch, tx.Commit)
	} else {
		err = tx.Commit()
	}
	return c.impactSummary, err
}

func (s *Store) applyImpact(tx *sql.Tx, r *http.Request, c *impactCheck) error {
	if c.Action == "monitor" || c.Action == "submit" {
		return installFilter(tx, c)
	}
	if !access.MayCreate(r.Context()) || s.teamDB != nil {
		return team.ErrDenied
	}
	w := c.Workspace
	base, err := detect.Parse(c.Active)
	if err != nil {
		return err
	}
	candidate, err := recordRule(tx, w, c.Input.Rule)
	if err != nil {
		return err
	}
	if base.ID != candidate.ID || base.Digest == candidate.Digest {
		return impactStale
	}
	switch c.Action {
	case "stream":
		if !strings.HasPrefix(w, "stream-") {
			return impactStale
		}
		change, _, err := streamPlan(tx, w, base.Digest, candidate.Digest, c.Report.Snapshot)
		if err != nil {
			return err
		}
		if int64(change.Through) != c.HighWater {
			return impactStale
		}
		c.Through = c.HighWater
		return switchFileRule(tx, w, c.Input.Rule, change)
	case "copy":
		minutes, err := window(tx, w)
		if err != nil {
			return err
		}
		// A static workspace has no future reader. Retain the existing explicit
		// experiment copy and its complete replay digest, leaving the source alone.
		ev, err := events(tx, w)
		if err != nil {
			return err
		}
		c.Destination, err = copyRevision(tx, w, c.Active, "", c.Input.Rule, minutes, base, candidate, hash(encode(ev)))
		return err
	}
	return impactBlocked
}
