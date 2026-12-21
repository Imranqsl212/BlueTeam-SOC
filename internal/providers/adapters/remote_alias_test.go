package adapters

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"bluesoc/internal/providers/router"
)

func TestIncompleteOllamaDiscoveryCannotAuthorizeRemoteAlias(t *testing.T) {
	const local = `{"models":[{"model":"cove-7"},{"model":"nearby"}]}`
	pages := []string{
		local,
		`{"models":[{"model":"invalid id"},{"model":"library/cove-7:latest","name":"alternate","remote_host":"remote.invalid"}]}`,
		`{"models":[{"name":"other","remote_model":"upstream"}],"has_more":true}`,
		`{"models":[{"name":"relay","model":"model:cloud"}],"error":{"message":"partial directory"}}`,
		local,
	}
	var page, requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("unexpected authorization or query")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tags":
			io.WriteString(w, pages[page.Load()])
		case "POST /api/generate":
			requests.Add(1)
			var body struct{ Model string }
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid request")
			}
			json.NewEncoder(w).Encode(object{"model": body.Model, "response": "{}", "done": true, "done_reason": "stop"})
		default:
			t.Error("unexpected endpoint")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := New(Config{Kind: "ollama", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	original, err := c.Catalog(ctx)
	if err != nil || original.Total != 2 {
		t.Fatal("initial discovery failed", err)
	}
	for i := 1; i < len(pages)-1; i++ {
		page.Store(int32(i))
		if _, err := c.Catalog(ctx); !errors.Is(err, ErrResponse) {
			t.Fatal("incomplete catalog accepted", err)
		}
	}
	if v, ok := c.CachedCatalog(); !ok || v.Total != original.Total || !v.RetrievedAt.Equal(original.RetrievedAt) {
		t.Fatal("failed refresh replaced a valid display catalog")
	}
	p := Pool{Targets: []Target{route("local", c)}, Tokens: NewTokenBudget(24),
		Requirements: router.Requirements{RequestID: "fixture", DataClass: router.DataRestricted}}
	if _, err := p.Preview(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Error("preview allowed a remote alias")
	}
	if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) || p.Tokens.Snapshot().OutputDebited != 0 {
		t.Error("ineligible route spent a token allowance")
	}
	if _, err := p.Stream(ctx, sample(), func(string) error {
		t.Error("ineligible stream emitted a fragment")
		return nil
	}); !errors.Is(err, router.ErrNoEligibleRoute) || p.Tokens.Snapshot() != (Usage{OutputLimit: 24}) {
		t.Error("streaming permitted or debited an ineligible route")
	}
	req := sample()
	for _, id := range []string{"COVE-7", "registry.ollama.ai/library/cove-7:latest", "alternate", "other", "relay"} {
		req.Model = id
		if _, err := c.Generate(ctx, req); !errors.Is(err, ErrRequest) {
			t.Errorf("generation allowed %s", id)
		}
		if _, err := c.Stream(ctx, req, func(string) error { return nil }); !errors.Is(err, ErrRequest) {
			t.Errorf("streaming allowed %s", id)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("%d requests reached a denied route", requests.Load())
	}
	// Another approved service can independently host the same tag.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/generate" {
			t.Error("unexpected peer request")
		}
		io.WriteString(w, `{"model":"cove-7","done":true,"done_reason":"stop","response":"{}"}`)
	}))
	defer peer.Close()
	other, err := New(Config{Kind: "ollama", BaseURL: peer.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Generate(ctx, sample()); err != nil {
		t.Fatal("unrelated provider inherited the exclusion", err)
	}
	req.Model = "nearby"
	if _, err := c.Generate(ctx, req); err != nil {
		t.Fatal("unaffected model unavailable", err)
	}
	page.Store(int32(len(pages) - 1))
	if err := c.Test(ctx); err != nil {
		t.Fatal("complete refresh failed", err)
	}
	if _, err := c.Generate(ctx, sample()); err != nil {
		t.Fatal("confirmed local alias did not recover", err)
	}
}

func TestOllamaAliasLimit(t *testing.T) {
	c := &Client{config: Config{Kind: "ollama"}, remoteAliases: make(map[string]bool)}
	for i := range maxRemoteAliases {
		c.remoteAliases[strconv.Itoa(i)] = true
	}
	if !c.permits("nearby") || c.permits("1") {
		t.Fatal("incorrect exclusions at the limit")
	}
	for _, id := range []string{"remote-a", "remote-b", "remote-c"} {
		c.observeOllamaRemotes([]listedModel{{Model: id, RemoteModel: "upstream"}})
	}
	if len(c.remoteAliases) != maxRemoteAliases+1 || c.permits("nearby") {
		t.Fatal("overflow must stay bounded and require a complete refresh")
	}
}
