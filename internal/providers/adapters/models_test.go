package adapters

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/providers/catalog"
	"bluesoc/internal/providers/router"
)

func TestDynamicCatalogTextSelection(t *testing.T) {
	for _, kind := range []string{"vllm", "lmstudio", "llamacpp"} {
		t.Run(kind, func(t *testing.T) {
			reply := `{"data":[{"id":"voice"},{"id":"unspecified"}]}`
			c := memoryProvider(t, kind, func(r *http.Request) string {
				if r.Method != "GET" || r.URL.RequestURI() != "/models" {
					t.Fatalf("unexpected discovery request: %s %s", r.Method, r.URL.RequestURI())
				}
				return reply
			})
			// The application's dynamic lookup uses the cached selection.
			selectable := func(id string) bool {
				v, ok := c.CachedCatalog()
				return ok && slices.ContainsFunc(v.Models, func(m Model) bool { return m.ID == id })
			}
			if _, err := c.Catalog(t.Context()); err != nil || !selectable("voice") {
				t.Fatal("initial unknown capability should remain selectable", err)
			}
			reply = `{"data":[
				{"id":"voice","architecture":{"output_modalities":["audio"]}},
				{"id":"unspecified"},
				{"id":"mixed","architecture":{"output_modalities":["image","text"]}},
				{"id":"empty","architecture":{"output_modalities":[]}}
			]}`
			rows, err := c.Models(t.Context())
			if err != nil || len(rows) != 4 || rows[0].TextOutput != catalog.SupportUnsupported {
				t.Fatal("full inventory must retain the explicit negative observation", err)
			}
			v, err := c.Catalog(t.Context())
			if err != nil || v.Total != 3 || len(v.Models) != 3 || v.Truncated || selectable("voice") {
				t.Fatal("non-text model remained in dynamic selection", v, err)
			}
			for i, id := range []string{"unspecified", "mixed", "empty"} {
				want := catalog.SupportUnknown
				if id == "mixed" {
					want = catalog.SupportSupported
				}
				m := v.Models[i]
				if m.ID != id || m.TextOutput != want || m.JSONOutput != catalog.SupportUnknown || !selectable(id) {
					t.Fatal("selection changed model order, eligibility or capability", m)
				}
			}
			reply = `{"data":[{"id":"voice"}],"has_more":true}`
			if _, err := c.Catalog(t.Context()); err != ErrResponse || selectable("voice") || !selectable("mixed") {
				t.Fatal("incomplete inventory replaced the last valid selection", err)
			}
		})
	}
}

func TestDynamicCatalogFiltersBeforeSelectionLimit(t *testing.T) {
	rows := []string{`{"id":"image","architecture":{"output_modalities":["image"]}}`}
	for i := range catalog.SelectionLimit {
		rows = append(rows, fmt.Sprintf(`{"id":"entry-%d"}`, i))
	}
	c := memoryProvider(t, "vllm", func(*http.Request) string {
		return `{"data":[` + strings.Join(rows, ",") + `]}`
	})
	v, err := c.Catalog(t.Context())
	if err != nil || v.Total != catalog.SelectionLimit || v.Truncated || len(v.Models) != catalog.SelectionLimit ||
		v.Models[0].ID != "entry-0" || v.Models[catalog.SelectionLimit-1].ID != fmt.Sprintf("entry-%d", catalog.SelectionLimit-1) {
		t.Fatal("ineligible record consumed one of the dynamic model slots", err)
	}
}

func TestTextExclusionBeforeDispatch(t *testing.T) {
	ctx, req := t.Context(), sample()
	const audio = `{"data":[{"id":"cove-7","architecture":{"output_modalities":["audio"]}},{"id":"Cove-7"}]}`
	const text = `{"data":[{"id":"cove-7","architecture":{"output_modalities":["text"]}}]}`
	const answer = `{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`
	var calls int
	directory := audio
	reply := func(r *http.Request) string {
		calls++
		switch {
		case r.Method == "GET" && r.URL.Path == "/models":
			return directory
		case r.Method == "POST" && r.URL.Path == "/chat/completions":
			return answer
		default:
			t.Fatal("unexpected request")
			return ""
		}
	}
	c := memoryProvider(t, "vllm", reply)
	p := budgetedStream(c)
	if _, err := p.Preview(ctx, req); err != nil || calls != 0 {
		t.Fatal("manual model without discovery was not eligible", err)
	}
	v, err := c.Catalog(ctx)
	if err != nil || v.Total != 1 || v.Models[0].ID != "Cove-7" || v.Models[0].TextOutput != catalog.SupportUnknown ||
		!c.ModelPermitted("Cove-7") || !c.ModelPermitted("manual") || c.ModelPermitted("../bad") || (*Client)(nil).ModelPermitted(req.Model) {
		t.Fatal("unexpected unknown or invalid ID policy", v, err)
	}
	blocked := func() {
		t.Helper()
		before := calls
		emit := func(string) error { t.Error("emitted text from a blocked model"); return nil }
		if c.ModelPermitted(req.Model) {
			t.Error("manual ID ignored a negative discovery observation")
		}
		if _, err := p.Preview(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
			t.Error("preview", err)
		}
		if _, err := p.Generate(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
			t.Error("pool generation", err)
		}
		if _, err := p.Stream(ctx, req, emit); !errors.Is(err, router.ErrNoEligibleRoute) {
			t.Error("pool streaming", err)
		}
		if _, err := c.Generate(ctx, req); !errors.Is(err, ErrRequest) {
			t.Error("direct generation", err)
		}
		if _, err := c.Stream(ctx, req, emit); !errors.Is(err, ErrRequest) {
			t.Error("direct streaming", err)
		}
		if calls != before || p.Tokens.Snapshot() != (Usage{OutputLimit: 96}) ||
			p.Budget.Snapshot() != (router.BudgetSnapshot{Cap: 12, Remaining: 12}) {
			t.Fatal("blocked model caused an HTTP request or budget change")
		}
	}
	blocked()
	directory = `{"data":[{"id":"cove-7"}],"has_more":true}`
	if _, err := c.Catalog(ctx); err != ErrResponse {
		t.Fatal("accepted incomplete discovery")
	}
	directory = `{"data":[{"id":"cove-7"},{"id":"../bad"}]}`
	if _, err := c.Models(ctx); err != ErrResponse {
		t.Fatal("accepted invalid inventory")
	}
	blocked()
	other := memoryProvider(t, "vllm", reply)
	if _, err := other.Generate(ctx, req); err != nil {
		t.Fatal("another client inherited the model exclusion", err)
	}
	unknown := req
	unknown.Model = "Cove-7"
	if _, err := c.Generate(ctx, unknown); err != nil {
		t.Fatal("distinct model with unknown support blocked", err)
	}
	directory = text
	v, err = c.Catalog(ctx)
	if err != nil || len(v.Models) != 1 || v.Models[0].TextOutput != catalog.SupportSupported ||
		v.Models[0].JSONOutput != catalog.SupportUnknown || !c.ModelPermitted(req.Model) {
		t.Fatal("confirmed text support did not restore the model", err)
	}
	if _, err := p.Generate(ctx, req); err != nil || p.Budget.Snapshot().Committed != 3 || p.Tokens.Snapshot().OutputDebited != 1 {
		t.Fatal("restored model unavailable or incorrectly charged", err)
	}
}

func TestTextExclusionUsesEntireDirectory(t *testing.T) {
	for _, kind := range []string{"vllm", "openrouter"} {
		t.Run(kind, func(t *testing.T) {
			rows := make([]string, 0, catalog.SelectionLimit+3)
			for i := range catalog.SelectionLimit + 1 {
				rows = append(rows, fmt.Sprintf(`{"id":"model-%d","architecture":{"output_modalities":["text"]}}`, i))
			}
			rows = append(rows, `{"id":"beyond-limit","architecture":{"output_modalities":["image"]}}`,
				`{"id":"model-0","architecture":{"output_modalities":["audio"]}}`)
			c := memoryProvider(t, kind, func(*http.Request) string {
				return `{"data":[` + strings.Join(rows, ",") + `]}`
			})
			v, err := c.Catalog(t.Context())
			if err != nil || len(v.Models) != catalog.SelectionLimit || v.Models[0].ID != "model-1" ||
				c.ModelPermitted("beyond-limit") || c.ModelPermitted("model-0") || !c.ModelPermitted("model-1") {
				t.Fatal("a late or conflicting negative observation was ignored", err)
			}
		})
	}
}

func TestTextExclusionWeeklyRankingCannotResetFullInventory(t *testing.T) {
	full := `{"data":[{"id":"voice","architecture":{"output_modalities":["audio"]}}]}`
	weekly := `{"data":[{"id":"other","architecture":{"output_modalities":["text"]}}]}`
	c := memoryProvider(t, "openrouter", func(r *http.Request) string {
		if r.URL.RawQuery == "" {
			return full
		}
		if r.URL.Query().Get("output_modalities") != "text" || r.URL.Query().Get("sort") != "top-weekly" {
			t.Fatal("unexpected ranking request")
		}
		return weekly
	})
	ctx := t.Context()
	if err := c.Test(ctx); err != nil || c.ModelPermitted("voice") {
		t.Fatal("full inventory did not block audio output", err)
	}
	if v, err := c.Catalog(ctx); err != nil || v.Total != 1 || c.ModelPermitted("voice") {
		t.Fatal("a filtered listing silently cleared a negative observation", err)
	}
	weekly = `{"data":[
		{"id":"voice","architecture":{"output_modalities":["text"]}},
		{"id":"other","architecture":{"output_modalities":["image"]}},
		{"id":"unrated"}
	]}`
	if v, err := c.Catalog(ctx); err != nil || v.Total != 0 || c.ModelPermitted("voice") ||
		c.ModelPermitted("other") || !c.ModelPermitted("unrated") {
		t.Fatal("weekly ranking lost a denial or promoted unknown text support", err)
	}
	full = `{"data":[{"id":"voice","architecture":{"output_modalities":["text"]}},{"id":"other"}]}`
	if err := c.Test(ctx); err != nil || !c.ModelPermitted("voice") || !c.ModelPermitted("other") {
		t.Fatal("unfiltered discovery did not replace the previous exclusions", err)
	}
}

func TestGeminiMethodExclusions(t *testing.T) {
	const listing = `{"models":[
		{"name":"models/cove-7","supportedGenerationMethods":["embedContent"]},
		{"name":"models/generative","supportedGenerationMethods":["countTokens","generateContent"]},
		{"name":"models/unspecified"},
		{"name":"models/empty","supportedGenerationMethods":[]}
	]}`
	posts := 0
	c := memoryProvider(t, "gemini", func(r *http.Request) string {
		if r.Method == "POST" {
			posts++
			return "{}"
		}
		if r.Method != "GET" || r.URL.RequestURI() != "/models" {
			t.Fatal("unexpected discovery request")
		}
		return listing
	})
	ctx, req := t.Context(), sample()
	p := budgetedStream(c)
	if _, err := p.Preview(ctx, req); err != nil {
		t.Fatal("manual route should be eligible before discovery", err)
	}
	rows, err := c.Models(ctx)
	if err != nil || len(rows) != 4 || rows[0].ID != req.Model || rows[0].TextOutput != catalog.SupportUnsupported ||
		rows[0].JSONOutput != catalog.SupportUnknown || c.ModelPermitted(req.Model) {
		t.Error("inventory discarded or misclassified the embedding-only model", rows, err)
	}
	v, err := c.Catalog(ctx)
	if err != nil || len(v.Models) != 3 || v.Total != 3 || c.ModelPermitted(req.Model) {
		t.Error("dynamic selection lost the method exclusion", err)
	}
	cached, ok := c.CachedCatalog()
	if !ok || !slices.Equal(cached.Models, v.Models) || len(cached.Models) != 3 {
		t.Fatal("dynamic selection and lookup differ")
	}
	for i, id := range []string{"generative", "unspecified", "empty"} {
		m := cached.Models[i]
		if m.ID != id || m.TextOutput != catalog.SupportUnknown || m.JSONOutput != catalog.SupportUnknown || !c.ModelPermitted(id) {
			t.Fatal("method list alone cannot confirm output capabilities", m)
		}
	}
	emit := func(string) error { t.Fatal("unexpected model output"); return nil }
	if _, err := p.Preview(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Error("manual preview accepted an embedding-only ID", err)
	}
	if _, err := p.Generate(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Error("manual generation accepted an embedding-only ID", err)
	}
	if _, err := p.Stream(ctx, req, emit); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Error("manual stream accepted an embedding-only ID", err)
	}
	if _, err := c.Generate(ctx, req); !errors.Is(err, ErrRequest) {
		t.Error("direct generation accepted an embedding-only ID", err)
	}
	if _, err := c.Stream(ctx, req, emit); !errors.Is(err, ErrRequest) {
		t.Error("direct stream accepted an embedding-only ID", err)
	}
	if posts != 0 || p.Budget.Snapshot() != (router.BudgetSnapshot{Cap: 12, Remaining: 12}) ||
		p.Tokens.Snapshot() != (Usage{OutputLimit: 96}) {
		t.Fatal("embedding-only selection caused generation or charged the budget")
	}
}

func TestWeeklyDirectorySkipsMovingAliasesAndRetainsExactIDs(t *testing.T) {
	const listing = `{"data":[
    {"id":"~fixture/studio-latest","architecture":{"output_modalities":["text"]}},
    {"id":"fixture/studio-latest","architecture":{"output_modalities":["text"]}},
    {"id":"~fixture/studio-latest:free","architecture":{"output_modalities":["text"]}},
    {"id":"fixture/ink","architecture":{"output_modalities":["text"]}}]}`
	response := listing
	client := memoryProvider(t, "openrouter", func(r *http.Request) string {
		if r.Method != "GET" {
			t.Fatal("generation during discovery")
		}
		return response
	})
	ctx := t.Context()
	v, err := client.Catalog(ctx)
	if err != nil || v.Total != 2 || len(v.Models) != 2 || v.Models[0].ID != "fixture/studio-latest" || v.Models[1].ID != "fixture/ink" {
		t.Fatal(v, err)
	}
	all, err := client.Models(ctx)
	if err != nil || len(all) != 2 || all[0].ID != "fixture/studio-latest" || all[1].ID != "fixture/ink" {
		t.Fatal(all, err)
	}
	for _, bad := range []string{"~", "~missing-owner", "~~fixture/ink", "~fixture/../ink", "~fixture/ink x", "~fixture/" + strings.Repeat("a", 256)} {
		response = fmt.Sprintf(`{"data":[{"id":%q}]}`, bad)
		if _, err = client.Catalog(ctx); !errors.Is(err, ErrResponse) {
			t.Fatal("malformed entry accepted", err)
		}
		if cached, ok := client.CachedCatalog(); !ok || cached.Total != 2 || cached.RetrievedAt != v.RetrievedAt {
			t.Fatal("failed refresh replaced a good snapshot")
		}
	}
	if ValidModelID("~fixture/ink") {
		t.Fatal("a moving alias became selectable")
	}
	other := memoryProvider(t, "openai", func(*http.Request) string { return listing })
	if _, err = other.Catalog(ctx); !errors.Is(err, ErrResponse) {
		t.Fatal("alias allowed in another directory", err)
	}
}
