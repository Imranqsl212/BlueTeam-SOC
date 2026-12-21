package evaluation_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

// TestCompatLocalModel exercises two Chat Completions clients against the
// same private Ollama service. The adapter name describes the wire protocol.
// The environment is an opt-in check only, never a source of arbitrary URLs.
func TestCompatLocalModel(t *testing.T) {
	switch os.Getenv("BLUE_SOC_TEST_COMPAT") {
	case "":
		t.Skip("set BLUE_SOC_TEST_COMPAT=1 alongside the isolated local evaluation settings")
	case "1":
	default:
		t.Fatal("unsupported compatibility test setting")
	}
	if os.Getenv("BLUESOC_TEST_OLLAMA") != modelEndpoint || os.Getenv("BLUESOC_TEST_MODEL") != modelName {
		t.Fatal("expected the isolated Ollama test service and approved local model")
	}
	req := adapters.Request{
		Model: modelName, MaxTokens: 16, ZeroTemperature: true,
		Prompt: "Reply with only the word ORANGE in uppercase. No punctuation or explanation.",
	}
	for _, kind := range []string{"custom", "openai"} {
		t.Run(kind, func(t *testing.T) {
			client, err := adapters.New(adapters.Config{Kind: kind, BaseURL: modelEndpoint + "/v1"})
			if err != nil {
				t.Fatal(err)
			}
			models, err := client.Models(t.Context())
			if err != nil {
				t.Fatalf("local /v1/models: %v", err)
			}
			if !slices.ContainsFunc(models, func(m adapters.Model) bool { return m.ID == req.Model }) {
				t.Fatal("approved model missing from the compatibility catalog")
			}
			t.Logf("local /v1/models listed %s", req.Model)

			plain, plainErr := client.Generate(t.Context(), req)
			var fragments strings.Builder
			chunks := 0
			streamed, streamErr := client.Stream(t.Context(), req, func(part string) error {
				fragments.WriteString(part)
				chunks++
				return nil
			})
			checkCompatAnswer(t, "nonstream", req.MaxTokens, plain, plainErr)
			checkCompatAnswer(t, "stream", req.MaxTokens, streamed, streamErr)
			if streamErr == nil && (chunks == 0 || strings.TrimSpace(fragments.String()) != streamed.Text) {
				t.Error("stream fragments did not reconstruct the completed response")
			}
			if plainErr != nil || streamErr != nil {
				return
			}
			// Two independent generations can have different token counts.
			// Never infer missing streaming usage from the nonstreaming call.
			comparison := "unavailable"
			if plain.UsageKnown && streamed.UsageKnown {
				comparison = "different"
				if plain.InputTokens == streamed.InputTokens && plain.OutputTokens == streamed.OutputTokens {
					comparison = "equal"
				}
			}
			t.Logf("chunks=%d same_text=%t usage_comparison=%s", chunks, plain.Text == streamed.Text, comparison)
		})
	}
}

func checkCompatAnswer(t *testing.T, mode string, limit int, result adapters.Result, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("local %s /v1/chat/completions: %v", mode, err)
		return
	}
	if result.Attempts != 1 || result.FinishReason != "stop" || result.Text != "ORANGE" {
		t.Errorf("%s did not return the requested single word with one completed attempt", mode)
	}
	if result.Cost != router.UnknownCost() {
		t.Errorf("%s reported a price without billing data", mode)
	}
	usage := "unknown"
	if result.UsageKnown {
		if result.InputTokens < 0 || result.OutputTokens < 1 || result.OutputTokens > limit {
			t.Errorf("%s returned invalid token counts", mode)
		}
		usage = fmt.Sprintf("input=%d output=%d", result.InputTokens, result.OutputTokens)
	}
	t.Logf("%s usage=%s elapsed_ms=%d finish=%s", mode, usage, result.ElapsedMS, result.FinishReason)
}
