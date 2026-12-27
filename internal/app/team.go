package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"bluesoc/internal/access"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

// Snapshot workspaces use a fixed digest. Live workspaces bind the receiver
// identity and detection configuration to an append-only PostgreSQL journal.
type teamContext struct{}
type session struct {
	db    *sql.DB
	actor string
	live  bool
}

func sessionFor(ctx context.Context) session {
	s, _ := ctx.Value(teamContext{}).(session)
	return s
}

func (s *Store) EnableTeam(ctx context.Context, db *sql.DB, p *access.Policy) error {
	if s.fleet != nil && s.liveWorkspace != s.fleet.workspace {
		return errProjection
	}
	var grants []team.Grant
	spaces := map[string]string{}
	policy := map[string]map[string]string{}
	if err := p.EachGrant(func(actor, role, w string) {
		grants = append(grants, team.Grant{Actor: actor, Role: role, Workspace: w})
		spaces[w] = ""
		if policy[w] == nil {
			policy[w] = map[string]string{}
		}
		policy[w][actor] = role
	}); err != nil {
		return err
	}
	if db == nil {
		return team.ErrStore
	}
	// Pin stable normalized evidence, including the raw digest. Arrival clocks
	// are local to the node. They are intentionally excluded from this binding.
	if err := s.transaction(ctx, func(tx *sql.Tx) error {
		for w := range spaces {
			if w == s.liveWorkspace || s.serviceTeamSpace(w) {
				continue
			}
			var src, a, b string
			if err := tx.QueryRow("SELECT source,a,b FROM spaces WHERE w=?", w).Scan(&src, &a, &b); err != nil {
				return errors.New("Team policy references an unavailable workspace")
			}
			minutes, err := window(tx, w)
			if err != nil {
				return err
			}
			h := sha256.New()
			fmt.Fprintln(h, encode([]any{w, src, a, b, minutes}))
			ev, err := events(tx, w)
			if err != nil {
				return err
			}
			for _, e := range ev {
				if e.Observed == e.Ingested {
					e.Observed = ""
				}
				e.Ingested = ""
				fmt.Fprintln(h, encode(e))
			}
			spaces[w] = fmt.Sprintf("%x", h.Sum(nil))
		}
		return nil
	}); err != nil {
		return err
	}
	if err := team.Migrate(ctx, db); err != nil {
		return err
	}
	if s.liveWorkspace != "" {
		if _, ok := spaces[s.liveWorkspace]; !ok {
			return team.ErrDenied
		}
		if err := s.bindLiveProjection(ctx, db); err != nil {
			return err
		}
	}
	for _, w := range s.services.Workspaces {
		if _, ok := spaces[w]; !ok {
			return team.ErrDenied
		}
		if err := s.bindServiceProjection(ctx, db, w); err != nil {
			return err
		}
	}
	for w, digest := range spaces {
		if w == s.liveWorkspace || s.serviceTeamSpace(w) {
			continue
		}
		if err := team.BindEvidence(ctx, db, w, digest); err != nil {
			return err
		}
	}
	if err := team.Seed(ctx, db, grants); err != nil {
		return err
	}
	// Startup reconciliation is advisory. It must not alter effective grants
	// or prevent recovery from opening; administrators can inspect the complete
	// findings through GET /api/v1/team/reconcile.
	for w := range spaces {
		if _, err := team.ReconcileWorkspaceState(ctx, db, w); err != nil {
			return err
		}
	}
	s.teamPolicy = policy
	s.teamDB = db
	return nil
}

func (s *Store) authorize(ctx context.Context, w string) (context.Context, error) {
	if s.teamDB == nil {
		return ctx, nil
	}
	id, ok := access.From(ctx)
	if !ok || !id.Allows(w) || id.CanCreate() {
		return nil, team.ErrDenied
	}
	role, err := team.Role(ctx, s.teamDB, id.ID, w)
	if err != nil {
		return nil, err
	}
	if id.Role != role {
		return nil, team.ErrDenied
	}
	return context.WithValue(ctx, teamContext{}, session{s.teamDB, id.ID, w == s.liveWorkspace || s.serviceTeamSpace(w)}), nil
}

func scopedCase(ctx context.Context, tx *sql.Tx, w, id string) (model.Case, error) {
	c, err := caseByID(tx, w, id)
	user := sessionFor(ctx)
	if err != nil || user.db == nil {
		return c, err
	}
	if user.live {
		cs, err := team.LiveReads(ctx, user.db, user.actor, []model.Case{c})
		if err != nil {
			return model.Case{}, err
		}
		return cs[0], nil
	}
	return team.Read(ctx, user.db, user.actor, c)
}

func teamState(ctx context.Context, spaces []string, cs []model.Case) ([]string, []model.Case, error) {
	user := sessionFor(ctx)
	if user.db == nil {
		return spaces, cs, nil
	}
	id, _ := access.From(ctx)
	available, err := team.List(ctx, user.db, user.actor, id.Role)
	if err != nil {
		return nil, nil, err
	}
	spaces = slices.DeleteFunc(spaces, func(w string) bool { return !slices.Contains(available, w) })
	reads := team.Reads
	if user.live {
		reads = team.LiveReads
	}
	cs, err = reads(ctx, user.db, user.actor, cs)
	return spaces, cs, err
}

func teamHistory(ctx context.Context, tx *sql.Tx, w, id string) (any, error) {
	u := sessionFor(ctx)
	if u.db == nil {
		return nil, sql.ErrNoRows
	}
	if _, err := scopedCase(ctx, tx, w, id); err != nil {
		return nil, err
	}
	return team.History(ctx, u.db, u.actor, w, id)
}

// Case edits commit in one Postgres transaction together with attribution.
// Do not turn a successful commit into an apparent failure by then attempting
// a second independent local audit write.
func (s *Store) updateTeam(r *http.Request, w string) (any, error) {
	ctx := r.Context()
	u := sessionFor(ctx)
	var p team.Patch
	if err := body(r, &p); err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id := strings.Split(r.URL.Path, "/")[4]
	c, err := caseByID(tx, w, id)
	if err != nil {
		return nil, err
	}
	if c.Superseded {
		return nil, supersededCase
	}
	if u.live {
		// Keep the local projection pinned through the shared decision.
		// Like receiveTeamFleet, acquire SQLite before PostgreSQL so a
		// local append cannot leave head ahead of published mid-edit.
		return team.LiveUpdate(ctx, u.db, u.actor, c, p)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return team.Update(ctx, u.db, u.actor, c, p)
}
