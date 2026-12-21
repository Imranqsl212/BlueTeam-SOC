package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"bluesoc/internal/access"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/team"
)

// No generated text or prompt is accepted from the caller or echoed back.
// A stream without a final verified trial envelope is incomplete.
func (s *Store) streamTrial(out http.ResponseWriter, r *http.Request, w string) (bool, error) {
	ctx := r.Context()
	user, scoped := access.From(ctx)
	if scoped && user.Role == "viewer" {
		return false, team.ErrDenied
	}
	var req struct {
		Choice  choice `json:"choice"`
		Approve bool   `json:"approve_external_synthetic"`
	}
	r.Body = http.MaxBytesReader(out, r.Body, 2048)
	if err := body(r, &req); err != nil {
		return false, err
	}
	if req.Approve && scoped && user.Role != "admin" {
		return false, team.ErrDenied
	}
	p := s.routes(ctx, w)
	pool, err := p.pool([]choice{req.Choice}, req.Approve)
	if err != nil {
		return false, err
	}
	if pool.Targets[0].CLI != nil {
		return false, badProvider
	}
	select {
	case p.slot <- struct{}{}:
		defer func() { <-p.slot }()
	default:
		return false, errors.New("model already in use")
	}
	started := false
	emit := func(msg obj) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := s.authorize(ctx, w); err != nil {
			return err
		}
		if !started {
			out.Header().Set("Content-Type", "application/x-ndjson")
			started = true
		}
		if err := json.NewEncoder(out).Encode(msg); err != nil {
			return err
		}
		return http.NewResponseController(out).Flush()
	}
	trial, err := pool.StreamTrial(ctx, func(p adapters.TrialProgress) error { return emit(obj{"progress": p}) })
	if err != nil {
		return started, err
	}
	if _, err = s.authorize(ctx, w); err != nil {
		return started, err
	}
	if err = s.transaction(ctx, func(tx *sql.Tx) error { return writeAudit(tx, r, w, "providers/stream") }); err != nil {
		return started, err
	}
	err = emit(obj{"trial": trial})
	return started, err
}
