package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

func TestExternalPoolApprovalsAreUniqueAcrossModelsAndRegions(t *testing.T) {
	client := func(kind string) *adapters.Client {
		t.Helper()
		c, err := adapters.New(adapters.Config{
			Kind: kind, BaseURL: "https://provider.invalid/v1", APIKey: "synthetic-fixture-key", AllowRemote: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	p := &providers{services: []service{
		{spec: providerSpec{ID: "shared", Kind: "openai", Models: []string{"gpt-fixture-one", "gpt-fixture-two"}, Region: "us", External: true, PerCall: 1}, client: client("openai")},
		{spec: providerSpec{ID: "other", Kind: "deepseek", Models: []string{"deepseek-chat"}, Region: "us", External: true, PerCall: 1}, client: client("deepseek")},
		{spec: providerSpec{ID: "shared-2", Kind: "openai", Models: []string{"gpt-fixture-three"}, Region: "us", External: true, PerCall: 1}, client: client("openai")},
	}}
	pool, err := p.pool([]choice{
		{ID: "shared-2", Model: "gpt-fixture-three"},
		{ID: "shared", Model: "gpt-fixture-one"},
		{ID: "shared", Model: "gpt-fixture-two"},
		{ID: "other", Model: "deepseek-chat"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pool.Policy.ApprovedProviders, []string{"openai", "deepseek"}) ||
		!slices.Equal(pool.Policy.ApprovedRegions, []string{"us"}) ||
		!slices.Equal(pool.Policy.ExplicitAlternatives, []string{"shared-2", "shared", "shared-1", "other"}) {
		t.Fatalf("duplicate or missing approval values: providers=%v regions=%v alternatives=%v", pool.Policy.ApprovedProviders, pool.Policy.ApprovedRegions, pool.Policy.ExplicitAlternatives)
	}
	routes := make([]router.Route, 0, len(pool.Targets))
	for _, target := range pool.Targets {
		routes = append(routes, target.Route)
	}
	requirements := pool.Requirements
	requirements.Units = 1
	requirements.Capabilities = []router.Capability{router.CapabilityTextOutput}
	decision, err := (&router.Engine{Budget: router.NewBudget(100)}).Decide(context.Background(), pool.Policy, requirements, routes)
	if err != nil {
		t.Fatalf("router rejected the configured multi-model comparison: %v", err)
	}
	if decision.Reservation != nil {
		if err := decision.Reservation.Release(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestServiceAllowCheckKeepsExplicitTextExclusion(t *testing.T) {
	state := "unsupported"
	var inferenceCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			inferenceCalls++
			t.Error("incompatible model reached inference")
			http.Error(w, "unexpected inference", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/models" {
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if state == "partial" {
			_, _ = w.Write([]byte(`{"data":[{"id":"voice"}],"has_more":true}`))
			return
		}
		modalities := []string{"audio"}
		if state == "supported" {
			modalities = []string{"text"}
		}
		_ = json.NewEncoder(w).Encode(obj{"data": []obj{
			{"id": "voice", "architecture": obj{"output_modalities": modalities}},
			{"id": "unknown-model"},
		}})
	}))
	defer server.Close()

	a := newAnalysisAPI(t)
	cfg := providerConfig{Workspace: Demo, Tokens: 128, Budget: 10, Providers: []providerSpec{{
		ID: "fixture", Kind: "vllm", Base: server.URL, Models: []string{"voice", "unknown-model"},
		Region: "lab", External: true, PerCall: 1,
	}}}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	p := a.store.routes(t.Context(), Demo)
	v, err := p.lookup("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.client.Catalog(t.Context()); err != nil {
		t.Fatal("initial capability discovery", err)
	}
	var info struct {
		Profiles []struct {
			ID      string   `json:"id"`
			Models  []string `json:"models"`
			Blocked []string `json:"blocked_models"`
		}
	}
	a.call("jade", Demo, "providers", nil, 200, &info)
	if len(info.Profiles) != 1 || info.Profiles[0].ID != "fixture" ||
		!slices.Equal(info.Profiles[0].Models, []string{"voice", "unknown-model"}) ||
		!slices.Equal(info.Profiles[0].Blocked, []string{"voice"}) {
		t.Fatalf("provider settings did not distinguish blocked configured models: %+v", info.Profiles)
	}
	if v.allows("voice") || !v.allows("unknown-model") {
		t.Fatal("manual selection ignored an explicit negative or rejected an unknown capability")
	}
	if _, err := p.pool([]choice{{ID: "fixture", Model: "voice"}}, true); err == nil {
		t.Fatal("explicitly incompatible model remained selectable")
	}
	if inferenceCalls != 0 {
		t.Fatal("discovery attempted inference")
	}

	state = "partial"
	if _, err := v.client.Catalog(t.Context()); err == nil || v.allows("voice") {
		t.Fatal("incomplete refresh cleared a proven text exclusion")
	}
	state = "supported"
	if _, err := v.client.Catalog(t.Context()); err != nil || !v.allows("voice") {
		t.Fatal("complete positive metadata did not replace the prior exclusion", err)
	}
	a.call("jade", Demo, "providers", nil, 200, &info)
	if len(info.Profiles) != 1 || len(info.Profiles[0].Blocked) != 0 {
		t.Fatalf("provider settings kept a stale exclusion after complete metadata: %+v", info.Profiles)
	}
	if inferenceCalls != 0 {
		t.Fatal("capability checks issued an inference request")
	}
}
