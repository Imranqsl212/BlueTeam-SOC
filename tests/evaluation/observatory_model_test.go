package evaluation_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

// One serial, on-device route. Count different prompts separately from
// different cases. The model classifies finite relationship labels only.
type fieldModel struct {
	pool      adapters.Pool
	questions []string
	prompts   map[string]bool
	deadline  time.Time
	calls     int
}

func (m *fieldModel) Generate(ctx context.Context, req adapters.Request) (adapters.Result, error) {
	if req.Model != modelName || !req.JSON || !json.Valid(req.Schema) || (req.MaxTokens != 96 && req.MaxTokens != 48) {
		return adapters.Result{}, adapters.ErrRequest
	}
	payload := req.System + "\n" + req.Prompt + "\n" + string(req.Schema)
	for _, forbidden := range m.questions {
		if strings.Contains(payload, forbidden) {
			return adapters.Result{}, errors.New("unexpected private field in model input")
		}
	}
	ctx, cancel := context.WithDeadline(ctx, m.deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return adapters.Result{}, err
	}
	m.prompts[payload] = true
	m.calls++
	return m.pool.Generate(ctx, req)
}

// BLUE_SOC_HELDOUT_OLLAMA=1 only opts in to the existing project-local
// offline service. No endpoint, model or credential is read from the caller.
func TestObservatoryLocalModel(t *testing.T) {
	switch os.Getenv("BLUE_SOC_HELDOUT_OLLAMA") {
	case "":
		t.Skip("set BLUE_SOC_HELDOUT_OLLAMA=1 for the isolated local model evaluation")
	case "1":
	default:
		t.Fatal("unsupported evaluation setting")
	}
	client, err := adapters.New(adapters.Config{Kind: "ollama", BaseURL: modelEndpoint})
	if err != nil {
		t.Fatal(err)
	}
	installed, err := client.Models(t.Context())
	if err != nil || !slices.ContainsFunc(installed, func(m adapters.Model) bool { return m.ID == modelName }) {
		t.Fatalf("approved local model unavailable: %v", err)
	}
	cases := observatoryCases()
	route := router.Route{ID: "local-observatory", Provider: "ollama", Region: "local", Boundary: router.BoundaryOnDevice,
		Kind: router.RouteLocal, Available: true, Configured: true, UnitCost: router.UnknownCost(),
		Capabilities: []router.Capability{router.CapabilityTextOutput, router.CapabilityJSONOutput}}
	model := &fieldModel{
		questions: []string{privateMarker, "/instruments/", "/plates/", "dome-alder", "night-shift", "relay.observatory.invalid", "night-lab", "synthetic-observatory", "2026-10-09"},
		prompts:   map[string]bool{}, deadline: time.Now().Add(150 * time.Second),
		pool: adapters.Pool{
			Targets:      []adapters.Target{{Client: client, Model: modelName, Route: route}},
			Policy:       router.Policy{Mode: router.PolicyOfflineLocalOnly},
			Requirements: router.Requirements{RequestID: "held-out", DataClass: router.DataRestricted},
			Tokens:       adapters.NewTokenBudget(uint64(len(cases) * (96 + 48))), Budget: router.NewBudget(0),
		},
	}
	for _, c := range cases {
		model.questions = append(model.questions, c.question)
	}
	start := time.Now()
	totals := evaluateObservatory(t, model)
	u := model.pool.Tokens.Snapshot()
	t.Logf("model=%s cases=%d calls=%d distinct_prompts=%d elapsed_ms=%d input_tokens=%d output_tokens=%d unmeasured=%d cost=unknown", modelName, totals.Cases, model.calls, len(model.prompts), time.Since(start).Milliseconds(), u.InputTokens, u.OutputTokens, u.Unmeasured)
	if totals.Classifications != len(cases) || totals.Chronologies != len(cases) || model.calls != 2*len(cases) || len(model.prompts) < 10 ||
		u.OutputTokens == 0 || u.InputTokens == 0 || u.Unmeasured != 0 || u.OutputReserved != 0 || u.OutputDebited != u.OutputTokens {
		t.Fatal("incomplete model coverage or usage")
	}
}
