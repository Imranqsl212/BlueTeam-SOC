package app

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/team"
)

type serviceReviewLab struct {
	store   *Store
	pg      *sql.DB
	request func(actor, path string, in any, want int) []byte
	grant   func(role string)
}

// Two independently authorized administrators can review settings. The
// owner can revoke and regrant the operator's role while a review is open.
func serviceReviewFixture(t *testing.T) serviceReviewLab {
	t.Helper()
	p := newProjectionLab(t)
	ctx := t.Context()
	const w = serviceTestSpace
	tokens := map[string]string{}
	var roles []obj
	for _, name := range []string{"owner", "operator", "analyst", "viewer", "approver"} {
		role := name
		if name == "owner" || name == "operator" {
			role = "admin"
		}
		tokens[name] = hash(uid())
		roles = append(roles, obj{"id": name, "role": role, "token_sha256": hash(tokens[name]), "workspaces": []string{w}})
	}
	spec := filepath.Join(p.dir, "site-access.json")
	projectionCheck(t, os.WriteFile(spec, []byte(encode(roles)), 0600))
	policy, err := access.Load(spec)
	projectionCheck(t, err)
	cfg := filepath.Join(p.dir, "operator.json")
	projectionCheck(t, os.WriteFile(cfg, []byte(encode(serviceConfig{Workspaces: []string{w}, Receivers: []serviceReceiver{{Workspace: w, Service: "shop", ID: "duty", Port: 53432, Channel: "webhook"}}})), 0600))
	s, err := Open(filepath.Join(p.dir, "site.db"), Seed{}, false)
	projectionCheck(t, err)
	t.Cleanup(func() { s.DB.Close() })
	projectionCheck(t, s.ConfigureServices(ctx, cfg, "team", false, policy))
	pg := p.pool(t)
	projectionCheck(t, s.EnableTeam(ctx, pg, policy))
	h := policy.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler()))
	request := func(actor, path string, in any, want int) []byte {
		t.Helper()
		method := http.MethodPost
		if in == nil {
			method = http.MethodGet
		} else if strings.HasPrefix(path, "cases/") {
			method = http.MethodPatch
		}
		r := inferenceRequest(ctx, h, w, method, path, tokens[actor], in)
		if r.Code != want {
			t.Fatalf("%s %s, got %d want %d", actor, path, r.Code, want)
		}
		return r.Body.Bytes()
	}
	request("owner", "services", shopDefinition(), 200)

	change := func(role string) {
		t.Helper()
		rows, err := team.Members(ctx, pg, "owner", w, s.teamPolicy[w])
		projectionCheck(t, err)
		i := slices.IndexFunc(rows, func(m team.Member) bool { return m.Actor == "operator" })
		if i < 0 {
			t.Fatal("missing administrator")
		}
		_, err = team.ChangeAccess(ctx, pg, "owner", w, s.teamPolicy[w], team.AccessChange{
			Actor: "operator", Role: role, Revision: rows[i].Revision, Reason: "Temporary service handoff"})
		projectionCheck(t, err)

	}
	return serviceReviewLab{s, pg, request, change}
}
