package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/localmodel"
	"bluesoc/internal/team"
)

type selector interface {
	Select(context.Context, string, []string) (localmodel.Result, error)
}

type inference struct {
	scope, model string
	client       selector
	slot         chan struct{}
}
type modelUsage struct {
	Model   string   `json:"model"`
	Input   int      `json:"input_tokens"`
	Output  int      `json:"output_tokens"`
	Elapsed int64    `json:"elapsed_ms"`
	Cost    *float64 `json:"cost"`
}

func (s *Store) EnableInference(ctx context.Context, endpoint, model, workspace string) error {
	c, err := localmodel.New(endpoint, model)
	if err != nil {
		return err
	}
	var n int
	if err = s.DB.QueryRowContext(ctx, "SELECT count(*) FROM spaces WHERE w=?", workspace).Scan(&n); err != nil || n != 1 {
		return errors.New("choose one existing workspace for the local model")
	}
	if err = s.configureServices(ctx, providerConfig{Workspace: workspace, Tokens: 8192, Providers: []providerSpec{{ID: "local", Kind: "ollama", Base: endpoint, Models: []string{model}}}}); err != nil {
		return err
	}
	s.model = &inference{workspace, model, c, make(chan struct{}, 1)}
	return nil
}
func (s *Store) modelName(w, role string) string {
	if s.model == nil || w != s.model.scope || role == "viewer" {
		return ""
	}
	return s.model.model
}

type selectedIndex int

func (i selectedIndex) selectSource(_ context.Context, _ string, items []questionSource) (questionSource, error) {
	if i < 0 || int(i) >= len(items) {
		return questionSource{}, missingProof
	}
	return items[i], nil
}

// There is no network call under an SQLite lock. Check the authorized
// snapshot twice, and re-resolve the model's index against trusted findings.
func (s *Store) askModel(r *http.Request, w string) (any, error) {
	id, _ := access.From(r.Context())
	if s.modelName(w, id.Role) == "" {
		return nil, team.ErrDenied
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 2049))
	if err != nil {
		return nil, invalidQuestion
	}
	q, err := parseQuestion(data)
	if err != nil {
		return nil, err
	}
	client := s.model
	select {
	case client.slot <- struct{}{}:
		defer func() { <-client.slot }()
	default:
		return nil, providerUnavailable
	}
	ctx := r.Context()
	var kinds []string
	run := uid()
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		b, e := questionBrief(ctx, tx, w, q)
		if e != nil {
			return e
		}
		for _, f := range b.Findings {
			kinds = append(kinds, f.Kind)
		}
		return writeAudit(tx, r, w, "model.request "+run+" "+q.Question)
	})
	if err != nil {
		return nil, err
	}
	started := time.Now()
	selection, err := client.client.Select(ctx, q.Question, kinds)
	var result questionAnswer
	if err == nil && ctx.Err() == nil {
		var checked context.Context
		checked, err = s.authorize(ctx, w)
		if err == nil {
			err = s.transaction(checked, func(tx *sql.Tx) error {
				b, e := questionBrief(checked, tx, w, q)
				if e != nil {
					return e
				}
				reply, e := answerQuestion(checked, q.Question, b, selectedIndex(selection.Index))
				if e != nil {
					return e
				}
				reply.Provider = "ollama-local"
				reply.Usage = &modelUsage{client.model, selection.InputTokens, selection.OutputTokens, selection.ElapsedMS, nil}
				result = reply
				return writeAudit(tx, r, w, fmt.Sprintf("model.verified %s %s input=%d output=%d ms=%d", run, client.model, selection.InputTokens, selection.OutputTokens, selection.ElapsedMS))
			})
			if err == nil {
				return result, nil
			}
		}
	} else {
		err = providerUnavailable
	}
	// A disconnected browser can cancel generation. Only a short local audit
	// write outlives that request, never another inference or a response step.
	status := "unavailable"
	if ctx.Err() != nil {
		status = "cancelled"
	} else if !errors.Is(err, providerUnavailable) {
		status = "rejected"
	}
	logctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
	defer stop()
	_ = s.transaction(logctx, func(tx *sql.Tx) error {
		return writeAudit(tx, r, w, fmt.Sprintf("model.%s %s ms=%d", status, run, time.Since(started).Milliseconds()))
	})
	return nil, err
}
