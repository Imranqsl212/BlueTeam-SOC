package analyst

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

func TestClassificationRequiresMatchingEvidence(t *testing.T) {
	cases := []struct {
		evidence chain
		output   string
	}{
		{chain{}, `{"pattern":"neither","check":"authorization"}`},
		{chain{file: "fixture-file"}, `{"pattern":"file","check":"file"}`},
		{chain{dns: "fixture-dns"}, `{"pattern":"dns","check":"network"}`},
		{chain{file: "fixture-file", dns: "fixture-dns"}, `{"pattern":"both","check":"network"}`},
	}
	for i, tc := range cases {
		for j, candidate := range cases {
			if _, ok := tc.evidence.validate(candidate.output); ok != (i == j) {
				t.Fatalf("assessment %d accepted incorrectly for evidence %d", j, i)
			}
		}
	}
	for _, answer := range []string{
		`{"pattern":"neither","check":"network"}`,
		`{"pattern":"neither","check":"file"}`,
	} {
		if _, ok := (chain{}).validate(answer); ok {
			t.Fatal("approved a check that requires missing evidence")
		}
	}
}

// The caller owns the isolated, cloud-disabled service. This test neither
// starts a model server nor downloads model weights or observes processes.
func TestFleetLocalOllama(t *testing.T) {
	if os.Getenv("BLUE_FLEET_TEST_OLLAMA") != "1" {
		t.Skip("set BLUE_FLEET_TEST_OLLAMA=1 only with the isolated loopback launcher running")
	}
	const modelID = adapters.CLIModel
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := adapters.New(adapters.Config{Kind: "ollama", BaseURL: adapters.CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(models, func(m adapters.Model) bool { return m.ID == modelID }) {
		t.Fatal("approved model not installed")
	}
	event := model.Event{ID: "fixture-node:8", Workspace: "local-fixture", Source: "authenticated-endpoint",
		TS: "2026-09-09T10:02:30Z", Kind: "process_start", Host: "linux-fixture", Product: "bluesoc-endpoint",
		Proc: "fixture-node:912:1001", Attrs: map[string]any{"device_id": "fixture-node", "name": "sleep", "pid": 912}}
	events := []model.Event{event}
	alerts := []model.Alert{{ID: "marker-start", RuleID: "lab-sleep", Revision: "sample", EventID: event.ID}}
	req := Request{Case: investigate.Group(events, alerts)[0], Events: events, Question: "What happened?", Model: modelID, Provider: "ollama"}
	for _, challenge := range []struct {
		evidence chain
		want     string
	}{
		{chain{file: "fixture-file"}, "file"},
		{chain{dns: "fixture-dns"}, "dns"},
		{chain{file: "fixture-file", dns: "fixture-dns"}, "both"},
	} {
		t.Run(challenge.want, func(t *testing.T) {
			answer, usage, err := challenge.evidence.assess(ctx, client, req.Provider, modelID, "summary")
			if err != nil || answer.Pattern != challenge.want || !usage.UsageKnown || usage.Text != "" {
				t.Fatalf("incorrect verified assessment or missing usage: %v", err)
			}
		})
	}
	t.Run("sleep", func(t *testing.T) {
		checkLocalSleep(t, ctx, req, client)
	})
	t.Run("cli", func(t *testing.T) {
		pin := os.Getenv("BLUE_FLEET_TEST_CLI_SHA256")
		if pin == "" {
			t.Skip("set BLUE_FLEET_TEST_CLI_SHA256 only for the approved local executable")
		}
		cli, err := adapters.NewCLI(pin)
		if err != nil {
			t.Fatal(err)
		}
		pool := adapters.Pool{
			Targets: []adapters.Target{{Client: client, CLI: cli, Model: modelID, Route: router.Route{
				ID: "isolated-cli", Provider: "ollama", Region: "local", Kind: router.RouteCLI, Boundary: router.BoundaryOnDevice,
				Available: true, Configured: true, UnitCost: router.KnownCost(0),
				Capabilities: []router.Capability{router.CapabilityTextOutput, router.CapabilityJSONOutput},
			}}},
			Policy:       router.Policy{Mode: router.PolicyOfflineLocalOnly},
			Requirements: router.Requirements{RequestID: "synthetic-sleep", DataClass: router.DataRestricted},
			Budget:       router.NewBudget(0), Tokens: adapters.NewTokenBudget(96),
		}
		checkLocalSleep(t, ctx, req, pool)
		if usage := pool.Tokens.Snapshot(); usage.InputTokens == 0 || usage.OutputTokens == 0 ||
			usage.OutputDebited != usage.OutputTokens || usage.OutputReserved != 0 || usage.Unmeasured != 0 {
			t.Fatal("CLI pool accounting failed")
		}
	})
}

func checkLocalSleep(t *testing.T, ctx context.Context, req Request, provider Generator) {
	t.Helper()
	report, err := Run(ctx, req, provider)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Verified || report.Abstained || report.Model != req.Model || report.Provider != req.Provider || report.ModelAssessment != "neither" ||
		!strings.Contains(report.Summary, "sleep") || len(report.Findings) != 2 ||
		!report.Usage.UsageKnown || report.Usage.InputTokens < 1 || report.Usage.OutputTokens < 1 || report.Usage.OutputTokens > 96 || report.Usage.Text != "" {
		t.Fatal("unverified classification, unsupported relationship, or missing usage")
	}
	for _, finding := range report.Findings {
		if !Verify(req, finding) || !slices.Equal(finding.EventIDs, []string{req.Events[0].ID}) {
			t.Fatal("invalid citation")
		}
	}
	t.Logf("verified synthetic sleep case with one local Ollama completion, %d citations, %d input and %d output tokens, %d ms",
		len(report.Findings), report.Usage.InputTokens, report.Usage.OutputTokens, report.Usage.ElapsedMS)
}
