package app

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/providers/adapters"
)

func TestProviderCatalogCapability(t *testing.T) {
	a := newAnalysisAPI(t)
	// No remote address or real account. Unsupported routes must return the
	// adapter's discovery error before attempting any network request.
	const root = "http://127.0.0.1:1/synthetic-deployment"
	tests := []struct {
		id, kind, path string
		supported      bool
	}{
		{"vertex-id", "vertex", "/v1", false},
		{"bedrock-openai", "bedrock", "/openai/v1", false},
		{"bedrock-slash", "bedrock", "/openai/v1/", false},
		{"bedrock-mantle", "bedrock", "/v1", true},
		{"other-provider", "openai", "/openai/v1", true},
	}
	cfg := providerConfig{Workspace: Demo, Tokens: 512, Budget: 20}
	for _, tc := range tests {
		cfg.Providers = append(cfg.Providers, providerSpec{
			ID: tc.id, Kind: tc.kind, Base: root + tc.path, External: true,
			Region: "lab", Models: []string{"allowed-id"}, PerCall: 1,
		})
	}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	// Unprobed profiles retain the existing public fields. Only the boolean
	// capability is added, never base_url, its host, or a path-derived hint.
	fields := []string{"blocked_models", "catalog_supported", "cli", "external", "id", "kind", "max_cost_microusd", "models"}
	for _, actor := range []string{"ops", "jade"} {
		var info struct {
			Profiles []map[string]json.RawMessage
		}
		raw := a.call(actor, Demo, "providers", nil, 200, &info)
		if strings.Contains(raw, "synthetic-deployment") || strings.Contains(raw, "127.0.0.1") ||
			strings.Contains(raw, "base_url") || len(info.Profiles) != len(tests) {
			t.Fatal("profile list missing or private endpoint disclosed")
		}
		for i, tc := range tests {
			p := info.Profiles[i]
			if !slices.Equal(slices.Sorted(maps.Keys(p)), fields) {
				t.Fatalf("unexpected profile fields for %s", tc.id)
			}
			if string(p["id"]) != encode(tc.id) || string(p["catalog_supported"]) != encode(tc.supported) ||
				string(p["models"]) != `["allowed-id"]` || string(p["blocked_models"]) != `[]` {
				t.Fatalf("incorrect catalog capability or allowed model for %s", tc.id)
			}
		}
	}
	for _, tc := range tests {
		if !tc.supported {
			raw := a.call("ops", Demo, "providers/test", obj{"id": tc.id, "approve_external_synthetic": true}, 400, nil)
			if !strings.Contains(raw, adapters.ErrDiscovery.Error()) || strings.Contains(raw, "synthetic-deployment") {
				t.Fatalf("discovery contract mismatch for %s", tc.id)
			}
		}
	}
}
