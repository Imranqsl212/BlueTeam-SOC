package app

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"go.yaml.in/yaml/v3"
)

// These are admission checks. Service-specific capability, ownership and
// confirmation checks happen after this boundary, including for administrators.
type admissionCheck struct {
	method, path, roles, operation string
}

func admissionMatrix(t *testing.T) []admissionCheck {
	t.Helper()
	const readers = "viewer analyst approver admin"
	const collaborators = "analyst approver admin"
	const editors = "analyst admin"
	const reviewers = "approver admin"
	var checks []admissionCheck
	add := func(method, roles, paths string) {
		for _, path := range strings.Fields(paths) {
			checks = append(checks, admissionCheck{method, path, roles, ""})
		}
	}
	add("GET", readers, "session fleet state events events/detail health ingestion/health live library academy coverage cases/{id}/replay cases/{id}/history")
	add("GET", collaborators, "providers analyst")
	add("GET", collaborators, "rule-impact rule-impact/monitors rule-impact/{impact}")
	add("GET", "admin", "automation revisions cases/{id}/handoff team/reconcile team/grants team/audit")
	add("POST", "admin", "automation revisions workspaces imports bundles/inspect bundles/open bundles/preview team/grants team/retention fleet/grants fleet/update fleet/revoke fleet/version")
	add("POST", editors, "preview tests tests/{id}/run library academy")
	add("POST", editors, "rule-impact rule-impact/{impact}/submit")
	add("POST", reviewers, "rule-impact/{impact}/activate rule-impact/{impact}/reject")
	add("POST", collaborators, "questions questions/model providers/test providers/compare providers/stream providers/defaults analyst/run")
	add("PATCH", editors, "cases/{id}")
	for op, roles := range map[string]string{
		"inspect": collaborators, "prepare": editors, "approve": reviewers, "reject": reviewers, "cancel": collaborators, "simulate": reviewers,
	} {
		checks = append(checks, admissionCheck{"POST", "assist", roles, op})
	}

	// Cover every documented API method, including future additions. The
	// service contract groups POST operations by the requested capability.
	for _, file := range []string{"openapi.yaml", "openapi-services.yaml"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", file))
		projectionCheck(t, err)
		var spec struct{ Paths map[string]map[string]any }
		projectionCheck(t, yaml.Unmarshal(data, &spec))
		if len(spec.Paths) == 0 {
			t.Fatal("empty API contract")
		}
		for route, item := range spec.Paths {
			if route == "/health" { // public process readiness
				continue
			}
			path := strings.TrimPrefix(route, "/api/v1/")
			for verb, v := range item {
				if verb == "parameters" {
					continue
				}
				method := strings.ToUpper(verb)
				if file == "openapi.yaml" {
					if !slices.ContainsFunc(checks, func(c admissionCheck) bool { return c.method == method && c.path == path }) {
						t.Fatalf("missing admission check for %s %s", method, path)
					}
					continue
				}
				switch method {
				case "GET":
					add(method, readers, path)
				case "POST":
					audience := map[string]string{
						"manage": "admin", "create": "admin", "manage-lite": "admin", "manage-nonlab": "admin", "lab-manage": "admin",
						"local-model": collaborators, "acknowledge": collaborators, "lab-cancel": collaborators,
						"analyst": editors, "lab-propose": editors, "lab-approve": reviewers,
					}
					op, _ := v.(map[string]any)
					group, _ := op["x-access"].(string)
					// Readers can confirm receipt of their own stream frames.
					// No other POST belongs to the read capability.
					if path == "services/{service}/trace/read" {
						audience["read"] = readers
					}
					if audience[group] == "" {
						t.Fatal("unclassified service write", path)
					}
					add(method, audience[group], path)
				default:
					t.Fatalf("unclassified service method %s %s", method, path)
				}
			}
		}
	}
	slices.SortFunc(checks, func(a, b admissionCheck) int {
		return cmp.Or(strings.Compare(a.path, b.path), strings.Compare(a.method, b.method), strings.Compare(a.operation, b.operation))
	})
	return checks
}

func matrixAccount(actor, role string, spaces []string, until time.Time) obj {
	user := obj{"id": actor, "role": role, "workspaces": spaces, "token_sha256": hash(hash(actor))}
	if !until.IsZero() {
		user["expires_at"] = until.UTC().Format(time.RFC3339Nano)
	}
	return user
}

func matrixPolicy(t *testing.T, users []obj) *access.Policy {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.json")
	projectionCheck(t, os.WriteFile(path, []byte(encode(users)), 0600))
	policy, err := access.Load(path)
	projectionCheck(t, err)
	return policy
}

func (c admissionCheck) send(ctx context.Context, h http.Handler, w, actor, caseID string) *httptest.ResponseRecorder {
	// Bound an unexpected successful subscription if a guard regresses.
	if c.path == "live" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	path := strings.NewReplacer("{service}", "shop", "{source}", "linux", "{caseID}", caseID,
		"{id}", caseID, "{impact}", hash(caseID)[:24]).Replace(c.path)
	var body obj
	if c.operation != "" {
		body = obj{"op": c.operation}
	}
	return inferenceRequest(ctx, h, w, c.method, path, hash(actor), body)
}

func TestWorkspaceRouteAdmission(t *testing.T) {
	roles := strings.Fields("viewer analyst approver admin")
	spaces := []string{"svc-east", "svc-west"}
	var users []obj
	for _, w := range spaces {
		for _, role := range roles {
			actor := w + "-" + role
			users = append(users, matrixAccount(actor, role, []string{w}, time.Time{}),
				matrixAccount(actor+"-ended", role, []string{w}, time.Unix(1, 0)))
		}
	}
	p := matrixPolicy(t, users)
	h := p.Wrap(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		id, ok := access.From(r.Context())
		if !ok || id.ID != r.Header.Get("X-Workspace")+"-"+id.Role {
			t.Fatal("wrong principal at dispatch")
		}
		out.WriteHeader(http.StatusNoContent)
	}))
	routes := admissionMatrix(t)
	for i, w := range spaces {
		for _, role := range roles {
			actor := w + "-" + role
			for _, route := range routes {
				check := func(w, actor string, want int) {
					t.Helper()
					got := route.send(t.Context(), h, w, actor, "incident")
					if got.Code != want || got.Header().Get("Cache-Control") != "no-store" {
						t.Fatalf("%s %s %s %s %s: got %d, want %d with no-store", w, actor, route.method, route.path, route.operation, got.Code, want)
					}
				}
				want := http.StatusForbidden
				if slices.Contains(strings.Fields(route.roles), role) {
					want = http.StatusNoContent
				}
				check(w, actor, want)
				check(spaces[1-i], actor, http.StatusForbidden)
				check(w, actor+"-ended", http.StatusUnauthorized)
			}
		}
	}
	t.Logf("%d operations including distinct simulation actions, %d roles, %d workspaces, %d admission decisions", len(routes), len(roles), len(spaces), 3*len(routes)*len(roles)*len(spaces))
}
