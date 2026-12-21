package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"bluesoc/internal/providers/router"
)

// A Target binds one approved route to the exact model ID and client.
// Route.UnitCost is an operator-supplied ceiling, never a catalog estimate.
type Target struct {
	Client *Client
	// If present, CLI exclusively handles inference. An optional Client
	// is for metadata and must refer to the identical local installation.
	CLI   *CLI
	Model string
	Route router.Route
}

// Pool is configured per workspace. The budgets must be shared across
// concurrent requests in the same accounting period. An outage never
// authorizes a boundary change or an unrequested model switch.
type Pool struct {
	Targets      []Target
	Policy       router.Policy
	Requirements router.Requirements
	Budget       *router.Budget
	Tokens       *TokenBudget
}

type Usage struct {
	OutputLimit    uint64 `json:"output_limit"`
	OutputReserved uint64 `json:"output_reserved"`
	OutputDebited  uint64 `json:"output_debited"`
	InputTokens    uint64 `json:"input_tokens"`
	OutputTokens   uint64 `json:"output_tokens"`
	Unmeasured     uint64 `json:"unmeasured"`
}

// TokenBudget limits generated tokens, counts measured input separately
// and charges the entire output allowance on requests with missing usage.
type TokenBudget struct {
	mu    sync.Mutex
	usage Usage
}

func NewTokenBudget(outputLimit uint64) *TokenBudget {
	return &TokenBudget{usage: Usage{OutputLimit: outputLimit}}
}

func (b *TokenBudget) Snapshot() Usage {
	if b == nil {
		return Usage{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.usage
}

func (b *TokenBudget) hold(ctx context.Context, limit int, preview bool) error {
	if b == nil {
		return ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	u := &b.usage
	if u.OutputLimit-u.OutputDebited-u.OutputReserved < uint64(limit) {
		return router.ErrBudgetExceeded
	}
	if !preview {
		u.OutputReserved += uint64(limit)
	}
	return nil
}

func (b *TokenBudget) settle(limit int, r Result, dispatched bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	u := &b.usage
	u.OutputReserved -= uint64(limit)
	if !dispatched {
		return
	}
	if r.UsageKnown {
		u.InputTokens += uint64(r.InputTokens)
		u.OutputTokens += uint64(r.OutputTokens)
		u.OutputDebited += uint64(r.OutputTokens)
	} else {
		u.OutputDebited += uint64(limit)
		u.Unmeasured++
	}
}

func (t Target) local() bool {
	if t.Route.Boundary != router.BoundaryOnDevice {
		return false
	}
	if t.CLI != nil {
		expected := Config{Kind: "ollama", BaseURL: CLIOrigin}
		return (t.Route.Kind == router.RouteLocal || t.Route.Kind == router.RouteCLI) &&
			t.Route.Provider == expected.Kind && t.Model == CLIModel &&
			t.CLI.service != nil && t.CLI.service.config == expected &&
			(t.Client == nil || t.Client.config == expected)
	}
	if t.Client == nil || t.Client.config.AllowRemote || t.Route.Kind != router.RouteLocal {
		return false
	}
	switch t.Client.config.Kind {
	case "ollama", "lmstudio", "llamacpp", "vllm":
		return true
	}
	return false
}

func (t Target) accepts(req Request) bool {
	if t.Model != req.Model {
		return false
	}
	if t.CLI != nil {
		// Discovery and CLI preflight can have distinct clients for the
		// same local installation. Respect an exclusion from either one.
		return t.local() && (t.Client == nil || t.Client.permits(req.Model)) && t.CLI.validate(req) == nil
	}
	if t.Client == nil || t.Route.Kind == router.RouteCLI || t.Route.Provider != t.Client.config.Kind || !t.Client.permits(req.Model) {
		return false
	}
	_, _, err := payload(t.Client.protocol(), req, false)
	return err == nil
}

func (p Pool) choose(ctx context.Context, req Request, exclusions []string) (router.Decision, error) {
	if len(p.Targets) == 0 || len(p.Targets) > 100 || !ValidModelID(req.Model) {
		return router.Decision{}, ErrRequest
	}
	require := p.Requirements
	require.ExcludedRouteIDs = append(slices.Clone(require.ExcludedRouteIDs), exclusions...)
	if require.Units == 0 {
		require.Units = 1
	}
	if require.DataClass == "" {
		require.DataClass = router.DataRestricted
	}
	require.Capabilities = slices.Clone(require.Capabilities)
	for _, capability := range []router.Capability{router.CapabilityTextOutput, router.CapabilityJSONOutput} {
		if capability == router.CapabilityJSONOutput && !req.JSON {
			continue
		}
		if !slices.Contains(require.Capabilities, capability) {
			require.Capabilities = append(require.Capabilities, capability)
		}
	}
	policy := p.Policy
	if policy.Mode == "" {
		policy.Mode = router.PolicyOfflineLocalOnly
	}
	routes := make([]router.Route, 0, len(p.Targets))
	// A CLI profile is local-only even if another configured target has
	// the same public model name and an approved external alternative.
	cliModel := slices.ContainsFunc(p.Targets, func(t Target) bool {
		return (t.CLI != nil || t.Route.Kind == router.RouteCLI) && t.Model == req.Model
	})
	for _, t := range p.Targets {
		r := t.Route
		if !t.accepts(req) {
			r.Configured = false
		}
		if t.CLI != nil && r.Kind == router.RouteLocal {
			r.Kind = router.RouteCLI
		}
		if !r.Boundary.External() && !t.local() {
			r.Configured = false
		}
		if r.Boundary.External() {
			// Remote calls require an explicit maximum and, on fallback,
			// approval of this exact alternative even in balanced mode.
			if cliModel || r.UnitCost.State != router.CostKnown || (len(exclusions) > 0 && !slices.Contains(policy.ExplicitAlternatives, r.ID)) {
				r.Configured = false
			}
		}
		routes = append(routes, r)
	}
	engine := router.Engine{Budget: p.Budget}
	return engine.Decide(ctx, policy, require, routes)
}

// Preview returns the same eligibility trace without contacting a provider
// or retaining a reservation. Generate must recheck before spending.
func (p Pool) Preview(ctx context.Context, req Request) (router.Decision, error) {
	d, err := p.choose(ctx, req, nil)
	if err != nil {
		return router.Decision{}, err
	}
	if d.Reservation != nil {
		if err = d.Reservation.Release(); err != nil {
			return router.Decision{}, err
		}
		d.Reservation = nil
	}
	if err = p.Tokens.hold(ctx, req.MaxTokens, true); err != nil {
		return router.Decision{}, err
	}
	return d, nil
}

// Generate makes at most two attempts. The only retryable case is a
// pre-response outage of an on-device model. Every attempt is accounted
// for, including a provider failure after a request may have reached it.
func (p Pool) Generate(ctx context.Context, req Request) (Result, error) {
	return p.run(ctx, req, nil)
}

// Stream makes a single HTTP attempt. Chunks are provisional and are
// delivered synchronously, once per delta. A callback failure, cancellation
// or transport error stops the request without continuing on another route.
func (p Pool) Stream(ctx context.Context, req Request, emit func(string) error) (Result, error) {
	if emit == nil {
		return Result{}, ErrRequest
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	return p.run(ctx, req, func(part string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(part); err != nil {
			return err
		}
		return ctx.Err()
	})
}

func (p Pool) run(ctx context.Context, req Request, emit func(string) error) (Result, error) {
	var excluded []string
	var trace []router.TraceStep
	for attempt := 1; attempt <= 2; attempt++ {
		d, err := p.choose(ctx, req, excluded)
		if err != nil {
			return Result{}, err
		}
		trace = append(trace, d.Trace...)
		which := slices.IndexFunc(p.Targets, func(t Target) bool { return t.Route.ID == d.Route.ID })
		t := p.Targets[which]
		value, err := p.attempt(ctx, req, t, d, emit)
		if err == nil {
			value.RouteID, value.Cost, value.Attempts, value.Trace = d.Route.ID, d.TotalCost, attempt, trace
			return value, nil
		}
		if emit != nil || !errors.Is(err, ErrUnavailable) || !t.local() || t.CLI != nil || attempt == 2 || len(p.Targets) < 2 {
			return Result{}, err
		}
		trace = append(trace, router.TraceStep{RouteID: d.Route.ID, Gate: router.GateAvailability, Allowed: false, Reason: router.ReasonUnavailable, Detail: "Local provider unavailable. Rechecking policy for a single fallback."})
		excluded = append(excluded, d.Route.ID)
	}
	return Result{}, ErrUnavailable
}

// A stream cannot silently move a request off-device if a local route is
// unavailable. An external stream must be selected for its own boundary.
func (p Pool) streamAllowed(t Target) bool {
	if t.CLI != nil || t.Client == nil {
		return false
	}
	if t.Route.Boundary.External() {
		for _, other := range p.Targets {
			if other.Model == t.Model && other.Route.Boundary != t.Route.Boundary {
				return false
			}
		}
	}
	return true
}

// Release an unused cost reservation before dispatch. Once dispatched, the
// provider may have spent the entire allowance, even on disconnect. Settle
// both ledgers on every exit, including unwinding a caller's write callback.
func (p Pool) attempt(ctx context.Context, req Request, t Target, d router.Decision, emit func(string) error) (value Result, err error) {
	err = ctx.Err()
	if err == nil && emit != nil && !p.streamAllowed(t) {
		err = router.ErrNoEligibleRoute
	}
	if err == nil {
		err = p.Tokens.hold(ctx, req.MaxTokens, false)
	}
	if err != nil {
		if d.Reservation != nil {
			_ = d.Reservation.Release()
		}
		return Result{}, err
	}
	// A stream callback can return the same error as local validation.
	// Account by dispatch state, never by the returned error alone.
	dispatched := false
	defer func() {
		p.Tokens.settle(req.MaxTokens, value, dispatched)
		if d.Reservation != nil {
			if !dispatched {
				_ = d.Reservation.Release()
				return
			}
			if e := d.Reservation.Commit(); e != nil {
				value, err = Result{}, e
			}
		}
	}()
	if t.CLI != nil {
		if !t.accepts(req) {
			return Result{}, router.ErrNoEligibleRoute
		}
		dispatched = true
		return t.CLI.Generate(ctx, req)
	}
	value, err = t.Client.generate(ctx, req, emit, func() { dispatched = true })
	if !dispatched && errors.Is(err, ErrRequest) {
		return Result{}, router.ErrNoEligibleRoute
	}
	return value, err
}

type Trial struct {
	RouteID  string `json:"route_id"`
	Model    string `json:"model"`
	Usage    Result `json:"usage"`
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
}

type TrialProgress struct {
	RouteID string `json:"route_id"`
	Model   string `json:"model"`
	Chunks  int    `json:"chunks"`
	Bytes   int    `json:"bytes"`
}

const trialPrompt = "In a synthetic case, a spreadsheet was created and a DNS query was recorded. Is a file transfer established by these records? Return JSON with only the boolean transfer_established."

// StreamTrial is the UI-safe, single-target version of Compare. No prompt
// or case data enters it. Only cumulative counters are exposed while the
// provider is running. The final Trial never contains model-generated text.
func (p Pool) StreamTrial(ctx context.Context, emit func(TrialProgress) error) (Trial, error) {
	if len(p.Targets) != 1 || p.Targets[0].CLI != nil || emit == nil {
		return Trial{}, ErrRequest
	}
	target := p.Targets[0]
	progress := TrialProgress{RouteID: target.Route.ID, Model: target.Model}
	req := Request{Model: target.Model, JSON: true, MaxTokens: 48, Prompt: trialPrompt}
	result, err := p.Stream(ctx, req, func(part string) error {
		progress.Chunks++
		progress.Bytes += len(part)
		return emit(progress)
	})
	if err != nil {
		return Trial{}, err
	}
	return evaluateTrial(target, result, nil), nil
}

func evaluateTrial(target Target, result Result, err error) Trial {
	var compact bytes.Buffer
	ok := err == nil && json.Compact(&compact, []byte(result.Text)) == nil && compact.String() == `{"transfer_established":false}`
	result.Text = ""
	status := "unsupported_answer"
	switch {
	case ok:
		status = "verified"
	case errors.Is(err, router.ErrNoEligibleRoute), errors.Is(err, router.ErrBudgetExceeded):
		status = "blocked"
	case err != nil:
		status = "unavailable"
	}
	return Trial{RouteID: target.Route.ID, Model: target.Model, Usage: result, Status: status, Verified: ok}
}

// Compare uses just one fixed synthetic negative control. No caller-provided
// evidence, prompt, history or answer key can enter the comparison. Each
// target faces its own policy and budget decision, with fallback disabled.
func (p Pool) Compare(ctx context.Context, req Request) ([]Trial, error) {
	if len(p.Targets) == 0 || len(p.Targets) > 4 || req.System != "" || req.Prompt != "" || len(req.Schema) > 0 || req.Model != "" {
		return nil, ErrRequest
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = 48
	}
	if req.MaxTokens < 1 || req.MaxTokens > 96 {
		return nil, ErrRequest
	}
	req.JSON = true
	req.Prompt = trialPrompt
	trials := make([]Trial, 0, len(p.Targets))
	for _, target := range p.Targets {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		auto := p
		auto.Targets = []Target{target}
		req.Model = target.Model
		result, err := auto.Generate(ctx, req)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		trials = append(trials, evaluateTrial(target, result, err))
	}
	return trials, nil
}
