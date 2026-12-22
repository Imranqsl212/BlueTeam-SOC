package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/analyst"
	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
	"bluesoc/internal/team"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"
)

type conversation struct {
	At         string               `json:"at"`
	Version    int                  `json:"version"`
	Case       string               `json:"case"`
	Question   string               `json:"question"`
	Report     analyst.Report       `json:"report"`
	Reviews    []analyst.RoleReview `json:"reviews,omitempty"`
	ReviewGaps map[string]string    `json:"review_gaps,omitempty"`
	Duration   int64                `json:"elapsed_ms"`
}

// Resolve the whole review plan before the first inference. A role gets at
// most one attempt, always on its exact, locally approved model.
func (p *providers) planReviews(choices map[string]choice, limit int) (map[string]adapters.Pool, error) {
	roles := analyst.ReviewRoles()
	if limit < len(choices) || limit > len(roles) {
		return nil, badProvider
	}
	plan := make(map[string]adapters.Pool, len(choices))
	for role, c := range choices {
		if !slices.Contains(roles, role) {
			return nil, badProvider
		}
		pool, err := p.pool([]choice{c}, false)
		if err != nil {
			return nil, err
		}
		plan[role] = pool
	}
	return plan, nil
}

func (item *conversation) review(ctx context.Context, input analyst.Request, plan map[string]adapters.Pool) error {
	for _, role := range analyst.ReviewRoles() {
		pool, ok := plan[role]
		if !ok {
			continue
		}
		target := pool.Targets[0]
		input.Provider, input.Model = target.Route.Provider, target.Model
		if target.CLI != nil {
			input.Provider = "ollama-cli"
		}
		review, err := analyst.Review(ctx, input, item.Report, role, pool)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if item.ReviewGaps == nil {
				item.ReviewGaps = make(map[string]string)
			}
			// Do not retain provider errors or unsupported generated text.
			cause := "unavailable"
			if errors.Is(err, analyst.ErrProof) {
				cause = "unverified"
			}
			if errors.Is(err, router.ErrBudgetExceeded) {
				cause = "budget"
			}
			item.ReviewGaps[role] = cause
			continue
		}
		item.Reviews = append(item.Reviews, review)
	}
	return nil
}

func memoryKey(actor, id string) string { return "@analyst:" + hash(encode([]string{actor, id})) }
func previousReports(tx *sql.Tx, w, key string) ([]conversation, error) {
	return readRows[conversation](tx, "SELECT data FROM history WHERE w=? AND case_id=? ORDER BY rowid DESC LIMIT 20", w, key)
}
func saveReport(tx *sql.Tx, w, key string, c conversation) error {
	data := encode(c)
	if len(data) > 512<<10 {
		return errors.New("report exceeds storage limit")
	}
	if _, err := tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, key, c.At, data); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM history WHERE w=?1 AND case_id=?2 AND rowid NOT IN (SELECT rowid FROM history WHERE w=?1 AND case_id=?2 ORDER BY rowid DESC LIMIT 20)", w, key)
	return err
}
func (s *Store) analystAPI(r *http.Request, w, path string) (any, error) {
	ctx := r.Context()
	actor := "local"
	if user, ok := access.From(ctx); ok {
		if user.Role == "viewer" {
			return nil, team.ErrDenied
		}
		actor = user.ID
	}
	var req struct {
		Case         string            `json:"case"`
		Question     string            `json:"question"`
		Routes       []choice          `json:"routes"`
		Reviewers    map[string]choice `json:"reviewers"`
		ReviewBudget int               `json:"review_budget"`
	}
	read := r.Method == "GET" && path == "analyst"
	if read {
		req.Case = r.URL.Query().Get("case")
	} else if r.Method == "POST" && path == "analyst/run" {
		r.Body = http.MaxBytesReader(nil, r.Body, 8192)
		if err := body(r, &req); err != nil {
			return nil, err
		}
	} else {
		return nil, sql.ErrNoRows
	}
	key := memoryKey(actor, req.Case)
	var history, automatic []conversation
	var input analyst.Request
	var mode string
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		input.Case, err = scopedCase(ctx, tx, w, req.Case)
		if err != nil {
			return err
		}
		if history, err = previousReports(tx, w, key); err != nil {
			return err
		}
		if read {
			if mode, err = modeFor(tx, w); err != nil {
				return err
			}
			automatic, err = previousReports(tx, w, "@automatic:"+req.Case)
			return err
		}
		if input.Case.Superseded {
			return supersededCase
		}
		if len(input.Case.EventIDs) > 2000 {
			return analyst.ErrScope
		}
		input.Events, err = evidence(tx, input.Case)
		return err
	})
	if err != nil {
		return nil, err
	}
	if read {
		return obj{"history": history, "automatic": automatic, "mode": mode, "roles": analyst.Roles(), "review_roles": analyst.ReviewRoles(), "version": input.Case.Version}, nil
	}
	for i := min(4, len(history)) - 1; i >= 0; i-- {
		h := history[i]
		if len(h.Report.Findings) == 0 || !h.Report.Verified {
			continue
		}
		input.Memory = append(input.Memory, analyst.Memory{Question: h.Question, Summary: h.Report.Summary, EventIDs: h.Report.Findings[0].EventIDs})
	}
	input.Question = req.Question
	p := s.routes(ctx, w)
	plan, err := p.planReviews(req.Reviewers, req.ReviewBudget)
	if err != nil {
		return nil, err
	}
	var generator analyst.Generator
	if len(req.Routes) > 0 {
		for _, c := range req.Routes {
			if c.Model != req.Routes[0].Model {
				return nil, badProvider
			}
		}
		// Only locally approved routes can handle case-derived observations.
		pool, e := p.pool(req.Routes, false)
		if e != nil {
			return nil, e
		}
		input.Provider = pool.Targets[0].Route.Provider
		if pool.Targets[0].CLI != nil {
			input.Provider = "ollama-cli"
		}
		input.Model = req.Routes[0].Model
		generator = pool
	}
	if generator != nil || len(plan) > 0 {
		select {
		case p.slot <- struct{}{}:
			defer func() { <-p.slot }()
		default:
			return nil, errors.New("model already in use")
		}
	}
	start := time.Now()
	report, err := analyst.Run(ctx, input, generator)
	if err != nil {
		return nil, err
	}
	if report.Usage.RouteID != "" {
		if used, err := p.lookup(report.Usage.RouteID); err == nil {
			report.Provider = used.spec.Kind
			if used.cli != nil {
				report.Provider = "ollama-cli"
			}
		}
	}
	item := conversation{Case: req.Case, Version: input.Case.Version, Question: req.Question, Report: report}
	if err := item.review(ctx, input, plan); err != nil {
		return nil, err
	}
	item.At, item.Duration = now(), time.Since(start).Milliseconds()
	ctx, err = s.authorize(ctx, w)
	if err != nil {
		return nil, err
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		current, err := scopedCase(ctx, tx, w, req.Case)
		if err != nil {
			return err
		}
		if current.Version != input.Case.Version {
			// Preserve the original version only if all underlying observations
			// and triggers remain available when new events arrive during inference.
			for _, id := range input.Case.EventIDs {
				if !slices.Contains(current.EventIDs, id) {
					return stale
				}
			}
			for _, a := range input.Case.Alerts {
				if !slices.ContainsFunc(current.Alerts, func(b model.Alert) bool { return b.ID == a.ID }) {
					return stale
				}
			}
		}
		if err = saveReport(tx, w, key, item); err != nil {
			return err
		}
		return writeAudit(tx, r, w, path)
	})
	return item, err
}

// Bound automatic work to the existing triage limits. No network calls or
// model access are allowed during ingestion.
func automaticReports(tx *sql.Tx, w string, selected []model.Case) error {
	left := triageEventLimit
	for _, c := range selected {
		if len(c.EventIDs) > left {
			continue
		}
		left -= len(c.EventIDs)
		events, err := evidence(tx, c)
		if err != nil {
			return err
		}
		const question = "What happened?"
		start := time.Now()
		report, err := analyst.Run(context.Background(), analyst.Request{Case: c, Events: events, Question: question}, nil)
		if err != nil {
			continue
		}
		if err = saveReport(tx, w, "@automatic:"+c.ID, conversation{At: now(), Case: c.ID, Version: c.Version, Question: question, Report: report, Duration: time.Since(start).Milliseconds()}); err != nil {
			return err
		}
	}
	return nil
}
