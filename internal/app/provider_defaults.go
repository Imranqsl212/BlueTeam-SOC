package app

import (
	"bluesoc/internal/access"
	"database/sql"
	"errors"
	"net/http"
)

// These defaults are UI choices for an explicit investigation, never
// instructions to dispatch a request automatically or while ingesting data.
type modelDefaults struct {
	Routes    []choice          `json:"routes"`
	Reviewers map[string]choice `json:"reviewers"`
	Budget    int               `json:"review_budget"`
}
type savedDefaults struct {
	Plan        modelDefaults `json:"plan"`
	Fingerprint string        `json:"fingerprint"`
}

func (p *providers) validateDefaults(d modelDefaults) (string, error) {
	if len(d.Routes) > 2 || (len(d.Routes) == 2 && d.Routes[0].ID == d.Routes[1].ID) {
		return "", badProvider
	}
	if len(d.Routes) > 0 {
		if _, err := p.pool(d.Routes, false); err != nil {
			return "", err
		}
		for _, c := range d.Routes {
			if c.Model != d.Routes[0].Model {
				return "", badProvider
			}
		}
	}
	if _, err := p.planReviews(d.Reviewers, d.Budget); err != nil {
		return "", err
	}
	endpoints := map[string]string{}
	for _, s := range p.services {
		// Bind to the exact operator-approved origin and protocol without storing
		// URLs, credentials or secret file references in the case database.
		endpoints[s.spec.ID] = hash(encode([]any{s.spec.Kind, s.spec.Base, s.spec.External, s.spec.Responses, s.spec.CLIPin, s.cli != nil}))
	}
	return hash(encode([]any{p.owner.workspace, p.owner.actor, d, endpoints})), nil
}
func (s *Store) providerDefaults(r *http.Request, w string, p *providers, save bool) (obj, error) {
	ctx := r.Context()
	user, scoped := access.From(ctx)
	key := "@ai-defaults:" + hash(encode([]any{scoped, user.ID}))
	if p == nil {
		out := p.describe()
		// An explicit opt-out has a nil entry. An unconfigured owner has
		// no entry. Return only the effective scope for this caller.
		_, workspaceDisabled := s.providers[providerOwner{workspace: w}]
		_, personalDisabled := s.providers[providerOwner{workspace: w, actor: user.ID}]
		if workspaceDisabled || scoped && personalDisabled {
			out["disabled"] = true
			out["personal"] = scoped && personalDisabled
		}
		return out, nil
	}
	var entry savedDefaults
	if save {
		r.Body = http.MaxBytesReader(nil, r.Body, 4096)
		if err := body(r, &entry.Plan); err != nil {
			return nil, err
		}
		fingerprint, err := p.validateDefaults(entry.Plan)
		if err != nil {
			return nil, err
		}
		entry.Fingerprint = fingerprint
	}
	out := p.describe()
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if save {
			if _, err := tx.Exec("DELETE FROM history WHERE w=? AND case_id=?", w, key); err != nil {
				return err
			}
			if len(entry.Plan.Routes)+len(entry.Plan.Reviewers) > 0 {
				if _, err := tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, key, now(), encode(entry)); err != nil {
					return err
				}
			}
			return writeAudit(tx, r, w, "providers/defaults")
		}
		var raw string
		err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id=? ORDER BY rowid DESC LIMIT 1", w, key).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if decode(raw, &entry) != nil {
			return badProvider
		}
		if fp, e := p.validateDefaults(entry.Plan); e == nil && fp == entry.Fingerprint {
			out["defaults"] = entry.Plan
		} else {
			out["defaults_unavailable"] = true
		}
		return nil
	})
	return out, err
}
