package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bluesoc/internal/access"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
	"bluesoc/internal/team"
)

// Only the operator can set network destinations, credentials and cost ceilings.
// Browser requests select a preconfigured route and a permitted model ID.
type providerSpec struct {
	CLIPin    string   `json:"cli_sha256"`
	Responses bool     `json:"responses"`
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Base      string   `json:"base_url"`
	Key       string   `json:"api_key"`
	KeyFile   string   `json:"api_key_file"`
	Models    []string `json:"models"`
	Region    string   `json:"region"`
	External  bool     `json:"external"`
	PerCall   uint64   `json:"max_cost_microusd"`
}
type providerOwner struct{ workspace, actor string }
type providerConfig struct {
	Disabled  bool           `json:"disabled"`
	Actor     string         `json:"actor"`
	LocalOnly bool           `json:"local_only"`
	Workspace string         `json:"workspace"`
	Tokens    uint64         `json:"output_tokens"`
	Budget    uint64         `json:"budget_microusd"`
	Providers []providerSpec `json:"providers"`
}
type service struct {
	spec   providerSpec
	client *adapters.Client
	cli    *adapters.CLI
}
type providers struct {
	owner    providerOwner
	services []service
	budget   *router.Budget
	tokens   *adapters.TokenBudget
	slot     chan struct{}
}

var badProvider = errors.New("invalid private provider configuration, workspace, route or budget")

func privateConfigFile(filename string, limit int64) (*os.File, error) {
	f, err := privatefs.OpenRead(filename)
	if err != nil {
		return nil, badProvider
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		f.Close()
		return nil, badProvider
	}
	return f, nil
}

func loadKey(filename string) (string, error) {
	if !filepath.IsAbs(filename) {
		return "", badProvider
	}
	f, err := privateConfigFile(filename, 8192)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	key := strings.TrimSpace(string(b))
	if err != nil || len(b) > 8192 || key == "" || strings.ContainsAny(key, "\r\n") {
		return "", badProvider
	}
	return key, nil
}

// A file contains either a legacy workspace profile or an explicit set of
// workspace and personal pools. Only the operator can supply destinations.
// Validation is atomic. Configuration never merges model lists or budgets.
func (s *Store) EnableProviders(ctx context.Context, filename string) error {
	f, err := privateConfigFile(filename, 65536)
	if err != nil {
		return err
	}
	defer f.Close()
	var cfg struct {
		providerConfig
		Profiles []providerConfig `json:"profiles"`
	}
	decoder := json.NewDecoder(io.LimitReader(f, 65537))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cfg) != nil || decoder.Decode(new(any)) != io.EOF {
		return badProvider
	}
	if cfg.Profiles == nil {
		return s.configureServices(ctx, cfg.providerConfig)
	}
	if cfg.Disabled || len(cfg.Profiles) == 0 || len(cfg.Profiles) > 128 || cfg.Actor != "" || cfg.Workspace != "" || cfg.Tokens != 0 || cfg.Budget != 0 || cfg.Providers != nil {
		return badProvider
	}
	return s.configureProfiles(ctx, cfg.Profiles, cfg.LocalOnly)
}
func (s *Store) configureServices(ctx context.Context, cfg providerConfig) error {
	return s.configureProfiles(ctx, []providerConfig{cfg}, false)
}

func (s *Store) configureProfiles(ctx context.Context, configs []providerConfig, localOnly bool) error {
	next := map[providerOwner]*providers{}
	restricted := map[string]bool{}
	disabled := map[string]bool{}
	for _, cfg := range configs {
		if cfg.Actor == "" && cfg.Disabled {
			disabled[cfg.Workspace] = true
		}
		if cfg.Actor == "" && cfg.LocalOnly {
			restricted[cfg.Workspace] = true
		}
	}
	for _, cfg := range configs {
		if cfg.Actor != "" && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`).MatchString(cfg.Actor) {
			return badProvider
		}
		owner := providerOwner{cfg.Workspace, cfg.Actor}
		if _, exists := next[owner]; exists {
			return badProvider
		}
		if disabled[cfg.Workspace] && !cfg.Disabled {
			return badProvider
		}
		if cfg.Disabled {
			if cfg.Workspace == "" || len(cfg.Providers) > 0 || cfg.Tokens != 0 || cfg.Budget != 0 {
				return badProvider
			}
			next[owner] = nil
			continue
		}
		cfg.LocalOnly = cfg.LocalOnly || localOnly || restricted[cfg.Workspace]
		pool, err := s.makeServices(ctx, cfg)
		if err != nil {
			return err
		}
		next[owner] = pool
	}
	s.providers = next
	return nil
}
func (s *Store) makeServices(ctx context.Context, cfg providerConfig) (*providers, error) {
	var n int
	if len(cfg.Providers) == 0 || len(cfg.Providers) > 32 || cfg.Tokens == 0 || s.DB.QueryRowContext(ctx, "SELECT count(*) FROM spaces WHERE w=?", cfg.Workspace).Scan(&n) != nil || n != 1 {
		return nil, badProvider
	}
	p := &providers{owner: providerOwner{cfg.Workspace, cfg.Actor}, budget: router.NewBudget(cfg.Budget), tokens: adapters.NewTokenBudget(cfg.Tokens), slot: make(chan struct{}, 1)}
	names := map[string]bool{}
	label := regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,44}$")
	localOnly := cfg.LocalOnly
	for _, cfg := range cfg.Providers {
		if names[cfg.ID] || !label.MatchString(cfg.ID) || len(cfg.Models) > 100 {
			return nil, badProvider
		}
		names[cfg.ID] = true
		if cfg.KeyFile != "" {
			if cfg.Key != "" {
				return nil, badProvider
			}
			key, err := loadKey(cfg.KeyFile)
			if err != nil {
				return nil, err
			}
			cfg.Key = key
			cfg.KeyFile = ""
		}
		for _, id := range cfg.Models {
			if !adapters.ValidModelFor(cfg.Kind, id) {
				return nil, badProvider
			}
		}
		if cfg.External {
			if localOnly {
				return nil, badProvider
			}
			if !label.MatchString(cfg.Region) || len(cfg.Models) == 0 || cfg.PerCall == 0 {
				return nil, badProvider
			}
		} else if !slices.Contains([]string{"ollama", "lmstudio", "llamacpp", "vllm"}, cfg.Kind) || cfg.PerCall != 0 {
			return nil, badProvider
		}
		var cli *adapters.CLI
		if cfg.CLIPin != "" {
			if cfg.Kind != "ollama" || cfg.External || cfg.Key != "" || cfg.Responses || cfg.Base != "" && cfg.Base != adapters.CLIOrigin || len(cfg.Models) != 1 || cfg.Models[0] != adapters.CLIModel {
				return nil, badProvider
			}
			var err error
			if cli, err = adapters.NewCLI(cfg.CLIPin); err != nil {
				return nil, err
			}
			cfg.Base = adapters.CLIOrigin
			cfg.CLIPin = ""
		}
		if cfg.Base == "" {
			cfg.Base = adapters.DefaultBaseURL(cfg.Kind)
		}
		client, err := adapters.New(adapters.Config{Responses: cfg.Responses, Kind: cfg.Kind, BaseURL: cfg.Base, APIKey: cfg.Key, AllowRemote: cfg.External})
		if err != nil {
			return nil, err
		}
		cfg.Key = ""
		p.services = append(p.services, service{spec: cfg, client: client, cli: cli})
	}
	return p, nil
}

func (s *Store) routes(ctx context.Context, w string) *providers {
	if u, ok := access.From(ctx); ok {
		if personal, configured := s.providers[providerOwner{w, u.ID}]; configured {
			return personal
		}
	}
	return s.providers[providerOwner{workspace: w}]
}
func (p *providers) describe() obj {
	profiles := []obj{}
	result := obj{"kinds": adapters.Kinds(), "profiles": profiles}
	if p == nil {
		return result
	}
	for _, v := range p.services {
		spec := v.spec
		blocked := []string{}
		for _, model := range spec.Models {
			if v.client == nil || !v.client.ModelPermitted(model) {
				blocked = append(blocked, model)
			}
		}
		item := obj{"id": spec.ID, "cli": v.cli != nil, "kind": spec.Kind, "external": spec.External,
			"models": spec.Models, "blocked_models": blocked, "max_cost_microusd": spec.PerCall}
		// Match adapters.Client.list after the API root's trailing slash is
		// removed. Report protocol support without disclosing the endpoint.
		item["catalog_supported"] = spec.Kind != "vertex" &&
			(spec.Kind != "bedrock" || !strings.HasSuffix(strings.TrimSuffix(spec.Base, "/"), "/openai/v1"))
		if cat, ok := v.client.CachedCatalog(); ok {
			item["catalog"] = cat
		}
		profiles = append(profiles, item)
	}
	result["profiles"] = profiles
	result["personal"] = p.owner.actor != ""
	result["tokens"] = p.tokens.Snapshot()
	result["budget"] = p.budget.Snapshot()
	return result
}
func (p *providers) lookup(id string) (service, error) {
	if p != nil {
		for _, v := range p.services {
			if v.spec.ID == id {
				return v, nil
			}
		}
	}
	return service{}, badProvider
}
func (v service) allows(model string) bool {
	if v.client == nil || !v.client.ModelPermitted(model) {
		return false
	}
	if len(v.spec.Models) > 0 {
		return slices.Contains(v.spec.Models, model)
	}
	cat, ok := v.client.CachedCatalog()
	return ok && slices.ContainsFunc(cat.Models, func(m adapters.Model) bool { return m.ID == model })
}

type choice struct {
	ID    string `json:"id"`
	Model string `json:"model"`
}

func appendUniqueProviderValue(values []string, value string) []string {
	if !slices.Contains(values, value) {
		return append(values, value)
	}
	return values
}

func uniqueProviderRouteID(base string, targets []adapters.Target) string {
	used := func(id string) bool {
		return slices.ContainsFunc(targets, func(t adapters.Target) bool { return t.Route.ID == id })
	}
	if !used(base) {
		return base
	}
	for suffix := 1; suffix <= len(targets)+1; suffix++ {
		id := base + "-" + strconv.Itoa(suffix)
		if !used(id) {
			return id
		}
	}
	return ""
}

func (p *providers) pool(choices []choice, external bool) (adapters.Pool, error) {
	if p == nil || len(choices) == 0 || len(choices) > 4 {
		return adapters.Pool{}, badProvider
	}
	pool := adapters.Pool{Budget: p.budget, Tokens: p.tokens, Policy: router.Policy{Mode: router.PolicyOfflineLocalOnly}, Requirements: router.Requirements{RequestID: uid(), DataClass: router.DataRestricted}}
	for i, c := range choices {
		v, err := p.lookup(c.ID)
		if err != nil || !v.allows(c.Model) {
			return adapters.Pool{}, badProvider
		}
		spec := v.spec
		r := router.Route{ID: spec.ID, Provider: spec.Kind, Region: "local", Kind: router.RouteLocal, Boundary: router.BoundaryOnDevice, Available: true, Configured: true, UnitCost: router.KnownCost(0), Capabilities: []router.Capability{router.CapabilityTextOutput, router.CapabilityJSONOutput}}
		if v.cli != nil {
			r.Kind = router.RouteCLI
		}
		if spec.External {
			if !external {
				return adapters.Pool{}, team.ErrDenied
			}
			r.Region = spec.Region
			r.Kind = router.RouteDirect
			r.Boundary = router.BoundaryExternalProvider
			r.UnitCost = router.KnownCost(spec.PerCall)
			pool.Policy.Mode = router.PolicyLocalFirst
			pool.Requirements.DataClass = router.DataPublic
		}
		if i > 0 {
			r.ID = uniqueProviderRouteID(r.ID, pool.Targets)
			if r.ID == "" {
				return adapters.Pool{}, badProvider
			}
		}
		if spec.External {
			pool.Policy.ApprovedProviders = appendUniqueProviderValue(pool.Policy.ApprovedProviders, r.Provider)
			pool.Policy.ApprovedRegions = appendUniqueProviderValue(pool.Policy.ApprovedRegions, r.Region)
			pool.Policy.ExplicitAlternatives = appendUniqueProviderValue(pool.Policy.ExplicitAlternatives, r.ID)
		}
		pool.Targets = append(pool.Targets, adapters.Target{Client: v.client, CLI: v.cli, Model: c.Model, Route: r})
		pool.Policy.RouteOrder = append(pool.Policy.RouteOrder, r.ID)
	}
	return pool, nil
}

func (s *Store) providerAPI(r *http.Request, w, path string) (any, error) {
	user, scoped := access.From(r.Context())
	if scoped && user.Role == "viewer" {
		return nil, team.ErrDenied
	}
	p := s.routes(r.Context(), w)
	if r.Method == "GET" && path == "providers" {
		return s.providerDefaults(r, w, p, false)
	}
	if r.Method != "POST" || p == nil {
		return nil, sql.ErrNoRows
	}
	if path == "providers/defaults" {
		return s.providerDefaults(r, w, p, true)
	}
	var req struct {
		ID      string   `json:"id"`
		Choices []choice `json:"choices"`
		Approve bool     `json:"approve_external_synthetic"`
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 4096)
	if err := body(r, &req); err != nil {
		return nil, err
	}
	admin := !scoped || user.Role == "admin"
	if req.Approve && !admin {
		return nil, team.ErrDenied
	}
	ctx := r.Context()
	var out any
	switch path {
	case "providers/test":
		v, err := p.lookup(req.ID)
		if err != nil {
			return nil, err
		}
		if v.spec.External && !req.Approve {
			return nil, team.ErrDenied
		}
		cat, err := v.client.Catalog(ctx)
		if err != nil {
			return nil, err
		}
		out = cat
	case "providers/compare":
		pool, err := p.pool(req.Choices, req.Approve)
		if err != nil {
			return nil, err
		}
		select {
		case p.slot <- struct{}{}:
			defer func() { <-p.slot }()
		default:
			return nil, errors.New("model already in use")
		}
		out, err = pool.Compare(ctx, adapters.Request{})
		if err != nil {
			return nil, err
		}
	default:
		return nil, sql.ErrNoRows
	}
	if _, err := s.authorize(ctx, w); err != nil {
		return nil, err
	}
	return out, s.transaction(ctx, func(tx *sql.Tx) error { return writeAudit(tx, r, w, path) })
}
