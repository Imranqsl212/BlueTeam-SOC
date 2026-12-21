package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"bluesoc/internal/providers/catalog"
	"bluesoc/internal/providers/router"
)

func TestRankedAndShortCatalogWithoutInference(t *testing.T) {
	var count atomic.Int32
	count.Store(150)
	c := fixture(t, "openrouter", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/models" || r.URL.Query().Get("sort") != "top-weekly" || r.URL.Query().Get("output_modalities") != "text" {
			t.Error("unexpected request")
		}
		n := int(count.Load())
		if n < 0 {
			io.WriteString(w, `{"data":[{"id":"cut-off"}`)
			return
		}
		rows := []object{{"id": "omit", "architecture": object{"output_modalities": []string{"audio"}}}}
		for i := 1; i <= n; i++ {
			row := object{"id": fmt.Sprintf("island/m%d", i), "architecture": object{"output_modalities": []string{"text"}},
				"supported_parameters": []string{"response_format"}, "context_length": 8192, "pricing": object{"prompt": "0", "completion": "0.000015"}}
			rows = append(rows, row, row)
		}
		json.NewEncoder(w).Encode(object{"data": rows})
	})
	ctx := context.Background()
	if _, ok := c.CachedCatalog(); ok {
		t.Fatal("invented cached catalog")
	}
	big, err := c.Catalog(ctx)
	if err != nil || big.Total != 150 || len(big.Models) != 100 || big.Models[99].ID != "island/m100" || !big.Truncated || big.Order != "weekly_tokens_text" {
		t.Fatalf("bad ranking %v (%v)", big.Total, err)
	}
	v := big.Models[0]
	if v.TextOutput != catalog.SupportSupported || v.JSONOutput != catalog.SupportSupported || v.InputUSDPerToken != "0" || v.OutputUSDPerToken != "0.000015" || v.ContextLength != 8192 {
		t.Fatalf("lost metadata %+v", v)
	}
	count.Store(37)
	short, err := c.Catalog(ctx)
	if err != nil || short.Truncated || short.Total != 37 || len(short.Models) != 37 {
		t.Fatalf("short page %v (%v)", short.Total, err)
	}
	short.Models[0].ID = "mutated"
	count.Store(-1)
	if _, err := c.Catalog(ctx); !errors.Is(err, ErrResponse) {
		t.Fatal("accepted partial catalog")
	}
	saved, ok := c.CachedCatalog()
	if !ok || saved.Total != 37 || saved.Models[0].ID != "island/m1" {
		t.Fatal("damaged last known good result")
	}
}

func route(id string, c *Client) Target {
	return Target{Client: c, Model: "cove-7", Route: router.Route{
		ID: id, Provider: c.config.Kind, Region: "lab", Kind: router.RouteLocal, Boundary: router.BoundaryOnDevice,
		Capabilities: []router.Capability{router.CapabilityTextOutput, router.CapabilityJSONOutput},
		UnitCost:     router.KnownCost(0), Available: true, Configured: true,
	}}
}

func gateway(t *testing.T, hits *atomic.Int32) Target {
	t.Helper()
	c := fixture(t, "litellm", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, `{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":4}}`)
	})
	edge := route("gateway", c)
	edge.Route.Kind = router.RouteGateway
	edge.Route.Boundary = router.BoundaryExternalProvider
	edge.Route.UnitCost = router.KnownCost(5)
	return edge
}

func TestRoutePrivacyRemainsAfterFailure(t *testing.T) {
	var hits atomic.Int32
	local := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	proxy := gateway(t, &hits)
	p := Pool{
		Targets:      []Target{route("first", local), proxy},
		Policy:       router.Policy{Mode: router.PolicyLocalFirst, ApprovedProviders: []string{"litellm"}, ApprovedRegions: []string{"lab"}, ExplicitAlternatives: []string{"gateway"}},
		Requirements: router.Requirements{RequestID: "request", DataClass: router.DataPrivate},
		Budget:       router.NewBudget(10), Tokens: NewTokenBudget(200),
	}
	ctx := context.Background()
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 0 {
		t.Fatalf("private fallback %v", err)
	}
	p.Policy.Mode = router.PolicyOfflineLocalOnly
	p.Requirements.DataClass = router.DataPublic
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 0 {
		t.Fatal("offline policy failed")
	}
	p.Policy.Mode = router.PolicyLocalFirst
	got, err := p.Generate(ctx, sample())
	if err != nil || got.Attempts != 2 || got.RouteID != "gateway" || len(got.Trace) == 0 || hits.Load() != 1 || p.Budget.Snapshot().Committed != 5 {
		t.Fatalf("approved fallback %+v %v", got, err)
	}
	if u := p.Tokens.Snapshot(); u.Unmeasured != 3 || u.OutputTokens != 4 || u.InputTokens != 30 || u.OutputDebited != 76 {
		t.Fatalf("usage %+v", u)
	}
	p.Targets = []Target{route("proxy-claiming-local", proxy.Client)}
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 1 {
		t.Fatalf("trusted relay as local %v", err)
	}
}

func TestAtomicHardLimitsAndPreview(t *testing.T) {
	var hits atomic.Int32
	edge := gateway(t, &hits)
	p := Pool{Targets: []Target{edge},
		Policy:       router.Policy{Mode: router.PolicyBalanced, ApprovedProviders: []string{"litellm"}, ApprovedRegions: []string{"lab"}},
		Requirements: router.Requirements{RequestID: "approved", DataClass: router.DataPublic},
		Budget:       router.NewBudget(5), Tokens: NewTokenBudget(24)}
	ctx := context.Background()
	decision, err := p.Preview(ctx, sample())
	if err != nil || decision.TotalCost.MicroUnits != 5 || hits.Load() != 0 || p.Budget.Snapshot().Remaining != 5 || p.Tokens.Snapshot().OutputReserved != 0 {
		t.Fatalf("preview %+v %v", decision, err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Generate(ctx, sample())
			if err != nil && !errors.Is(err, router.ErrNoEligibleRoute) && !errors.Is(err, router.ErrBudgetExceeded) {
				t.Errorf("unexpected error %v", err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 || p.Budget.Snapshot().Committed != 5 || p.Tokens.Snapshot().OutputTokens != 4 {
		t.Fatalf("hard cap overspend %d", hits.Load())
	}
	p.Budget = router.NewBudget(5)
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrBudgetExceeded) || p.Budget.Snapshot().Remaining != 5 {
		t.Fatal("output cap or leaked cost reservation")
	}
	p.Tokens = NewTokenBudget(24)
	p.Targets[0].Route.Capabilities = []router.Capability{router.CapabilityTextOutput}
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 1 {
		t.Fatal("unsupported JSON output")
	}
}

func TestCompareFixedSample(t *testing.T) {
	var calls atomic.Int32
	c := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(data), "synthetic case") || strings.Contains(string(data), "sensitive") {
			t.Error("comparison used case information")
		}
		count := calls.Add(1)
		_ = json.NewEncoder(w).Encode(object{"response": fmt.Sprintf(`{"transfer_established":%t}`, count > 1), "model": "cove-7", "done": true, "done_reason": "stop"})
	})
	p := Pool{Targets: []Target{route("alpha", c), route("beta", c)}, Requirements: router.Requirements{RequestID: "compare"}}
	got, err := p.Compare(context.Background(), Request{})
	if err != nil || len(got) != 2 || !got[0].Verified || got[1].Verified || got[1].Status != "unsupported_answer" || got[1].Usage.Text != "" {
		t.Fatalf("comparison %v (%v)", got, err)
	}
	if _, err = p.Compare(context.Background(), Request{Prompt: "sensitive"}); !errors.Is(err, ErrRequest) || calls.Load() != 2 {
		t.Fatal("arbitrary comparison")
	}
}
