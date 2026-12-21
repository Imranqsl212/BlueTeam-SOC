package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

const otherAnalysisSpace = "local-spruce"
const labModel = "spruce:lab"

type analysisAPI struct {
	t       *testing.T
	store   *Store
	handler http.Handler
	tokens  map[string]string
}

func newAnalysisAPI(t *testing.T, extra ...string) *analysisAPI {
	t.Helper()
	s := automationStore(t)
	automationImport(t, s, otherAnalysisSpace, s.Seed.Data)
	for _, w := range extra {
		automationImport(t, s, w, s.Seed.Data)
	}
	tokens := map[string]string{}
	var accounts []obj
	for actor, role := range map[string]string{"jade": "analyst", "teal": "analyst", "review": "approver", "ops": "admin", "read": "viewer"} {
		tokens[actor] = hash(uid())
		accounts = append(accounts, obj{
			"id": actor, "role": role, "token_sha256": hash(tokens[actor]),
			"workspaces": append([]string{Demo, otherAnalysisSpace}, extra...),
		})
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(encode(accounts)), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := access.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return &analysisAPI{t, s, p.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler())), tokens}
}

func (a *analysisAPI) call(actor, w, path string, body any, want int, out any) string {
	a.t.Helper()
	method := "POST"
	if body == nil {
		method = "GET"
	}
	rec := inferenceRequest(a.t.Context(), a.handler, w, method, path, a.tokens[actor], body)
	if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
		a.t.Fatalf("%s %s as %s returned %d, expected %d with no-store", method, path, actor, rec.Code, want)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			a.t.Fatal(err)
		}
	}
	return rec.Body.String()
}

// The external flag exercises policy and accounting. Both kinds of route
// terminate at a synthetic, loopback-only Ollama protocol fixture.
type ollamaLab struct {
	spec           providerSpec
	catalog, runs  atomic.Int32
	offline, wrong atomic.Bool
	beforeReply    chan func()
}

func newOllamaLab(t *testing.T, id string, external bool) *ollamaLab {
	t.Helper()
	apiKey := hash(uid())
	lab := &ollamaLab{beforeReply: make(chan func(), 1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+apiKey || r.URL.RawQuery != "" {
			t.Error("incorrect model authorization or query")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tags":
			lab.catalog.Add(1)
			if lab.offline.Load() {
				http.Error(w, "private diagnostic", 503)
				return
			}
			json.NewEncoder(w).Encode(obj{"models": []obj{
				{"model": labModel}, {"name": labModel}, {"model": "filtered:cloud"},
				{"model": "relay", "remote_host": "https://example.invalid"},
			}})
		case "POST /api/generate":
			lab.runs.Add(1)
			var req obj
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["model"] != labModel || req["stream"] != false {
				t.Error("invalid model request")
				w.WriteHeader(400)
				return
			}
			payload := encode(req)
			for _, private := range []string{"LAB-01", "demo-analyst", "LedgerExport", "summary.csv", "reports.example.invalid", "PRIVATE_INPUT", "case-", "e06", apiKey} {
				if strings.Contains(payload, private) {
					t.Error("workspace or credential data in inference payload")
				}
			}
			if lab.offline.Load() {
				http.Error(w, "private diagnostic", 503)
				return
			}
			prompt, _ := req["prompt"].(string)
			answer := obj{"transfer_established": false}
			if req["format"] == "json" {
				if !strings.Contains(prompt, "synthetic case") || !strings.Contains(prompt, "transfer_established") {
					t.Error("comparison must use the fixed negative control")
				}
			} else {
				schema, _ := req["format"].(map[string]any)
				if external || schema["type"] != "object" || schema["additionalProperties"] != false ||
					!strings.Contains(strings.ToLower(prompt), "file") || !strings.Contains(strings.ToLower(prompt), "dns") {
					t.Error("expected only local classification of observed relationships")
				}
				answer = obj{"pattern": "both", "check": "network"}
				if lab.wrong.Load() {
					answer["pattern"] = "neither"
				}
			}
			select {
			case fn := <-lab.beforeReply:
				fn()
			default:
			}
			json.NewEncoder(w).Encode(obj{
				"model": labModel, "done": true, "done_reason": "stop", "response": encode(answer),
				"prompt_eval_count": 21, "eval_count": 5,
			})
		default:
			t.Error("unexpected provider route")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	lab.spec = providerSpec{ID: id, Kind: "ollama", Base: srv.URL, Key: apiKey, Models: []string{labModel}}
	if external {
		lab.spec.External, lab.spec.PerCall, lab.spec.Region = true, 5, "test"
	}
	return lab
}

func TestProvidersPrivateConfiguration(t *testing.T) {
	a := newAnalysisAPI(t)
	local := newOllamaLab(t, "desk", false)
	cfg := providerConfig{Workspace: Demo, Tokens: 512, Providers: []providerSpec{local.spec}}
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(encode(cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := a.store.EnableProviders(t.Context(), path); err == nil {
		t.Fatal("readable profile accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.store.EnableProviders(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*providerConfig){
		func(c *providerConfig) { c.Tokens = 0 },
		func(c *providerConfig) { c.Workspace = "missing" },
		func(c *providerConfig) { c.Providers = append(c.Providers, local.spec) },
		func(c *providerConfig) { c.Providers[0].External = true },
		func(c *providerConfig) { c.Providers[0].Kind = "openrouter" },
		func(c *providerConfig) { c.Providers[0].Base = "https://example.invalid" },
	} {
		bad := cfg
		bad.Providers = slices.Clone(cfg.Providers)
		mutate(&bad)
		if err := a.store.configureServices(t.Context(), bad); err == nil {
			t.Fatal("invalid profile accepted")
		}
	}
	info := a.call("jade", Demo, "providers", nil, 200, nil)
	if !strings.Contains(info, local.spec.ID) || strings.Contains(info, local.spec.Key) || strings.Contains(info, local.spec.Base) ||
		local.runs.Load() != 0 || local.catalog.Load() != 0 {
		t.Fatal("profile lost, private configuration disclosed or provider contacted during setup")
	}
}

func TestProvidersCatalogApprovalAndBudgets(t *testing.T) {
	a := newAnalysisAPI(t)
	local, paid := newOllamaLab(t, "desk", false), newOllamaLab(t, "metered", true)
	local.spec.Models = nil // Discovery is required before selecting this model.
	cfg := providerConfig{Workspace: Demo, Tokens: 56, Budget: 5, Providers: []providerSpec{local.spec, paid.spec}}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	var info struct {
		Profiles []struct {
			ID      string
			Catalog adapters.Catalog
		}
		Tokens adapters.Usage
		Budget router.BudgetSnapshot
	}
	a.call("read", Demo, "providers", nil, 403, nil)
	a.call("jade", otherAnalysisSpace, "providers", nil, 200, &info)
	if len(info.Profiles) != 0 || info.Tokens.OutputLimit != 0 {
		t.Fatal("profiles visible in another workspace")
	}
	localTest := obj{"id": "desk"}
	localTrial := obj{"choices": []choice{{ID: "desk", Model: labModel}}}
	a.call("jade", otherAnalysisSpace, "providers/test", localTest, 404, nil)
	a.call("jade", Demo, "providers/compare", localTrial, 400, nil)
	a.call("ops", Demo, "providers/test", obj{"id": "desk", "base_url": paid.spec.Base}, 400, nil)
	var cat adapters.Catalog
	a.call("jade", Demo, "providers/test", localTest, 200, &cat)
	if cat.Source != "ollama" || cat.Total != 1 || len(cat.Models) != 1 || cat.Models[0].ID != labModel || local.runs.Load() != 0 {
		t.Fatal("discovery did not filter duplicate and remote models")
	}
	local.offline.Store(true)
	if msg := a.call("jade", Demo, "providers/test", localTest, 400, nil); strings.Contains(msg, "private diagnostic") {
		t.Fatal("provider diagnostics leaked into error response")
	}
	local.offline.Store(false)
	a.call("jade", Demo, "providers/compare", obj{"choices": []choice{{ID: "desk", Model: "filtered:cloud"}}}, 400, nil)
	paidTrial := obj{"choices": []choice{{ID: "metered", Model: labModel}}}
	a.call("ops", Demo, "providers/test", obj{"id": "metered"}, 403, nil)
	a.call("ops", Demo, "providers/compare", paidTrial, 403, nil)
	paidTrial["approve_external_synthetic"] = true
	a.call("review", Demo, "providers/compare", paidTrial, 403, nil)
	a.call("ops", Demo, "providers/compare", obj{"choices": paidTrial["choices"], "approve_external_synthetic": true, "prompt": "PRIVATE_INPUT"}, 400, nil)
	if paid.runs.Load()+paid.catalog.Load()+local.runs.Load() != 0 {
		t.Fatal("request reached a provider without authorization")
	}
	trial := func(actor string, req obj, want string) {
		t.Helper()
		var rows []adapters.Trial
		raw := a.call(actor, Demo, "providers/compare", req, 200, &rows)
		if len(rows) != 1 || rows[0].Status != want || rows[0].Verified != (want == "verified") || strings.Contains(raw, "transfer_established") {
			t.Fatalf("expected a single %s trial without raw output", want)
		}
	}
	trial("ops", paidTrial, "verified")
	trial("ops", paidTrial, "blocked") // The monetary cap is exhausted.
	trial("jade", localTrial, "verified")
	trial("jade", localTrial, "blocked") // Fewer than 48 tokens remain.
	a.call("review", Demo, "providers", nil, 200, &info)
	if len(info.Profiles) != 2 || info.Profiles[0].ID != "desk" || !info.Profiles[0].Catalog.RetrievedAt.Equal(cat.RetrievedAt) ||
		paid.runs.Load() != 1 || local.runs.Load() != 1 || local.catalog.Load() != 2 ||
		info.Budget != (router.BudgetSnapshot{Cap: 5, Committed: 5}) ||
		info.Tokens != (adapters.Usage{OutputLimit: 56, OutputDebited: 10, InputTokens: 42, OutputTokens: 10}) {
		t.Fatal("catalog cache or budget accounting mismatch")
	}
}
