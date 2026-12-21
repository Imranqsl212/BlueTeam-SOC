package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Synthetic, loopback protocol exercises. No vendor endpoints or credentials.
func TestStructuredTextAcrossProtocols(t *testing.T) {
	for _, tc := range []struct{ kind, answer string }{
		{"anthropic", `{"type":"message","content":[{"type":"thinking","thinking":"omitted"},{"type":"text","text":"{"},{"type":"redacted_thinking","data":"omitted"},{"type":"text","text":"}"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"cache_creation_input_tokens":1,"cache_read_input_tokens":4,"output_tokens":2}}`},
		{"custom", `{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"{"},{"type":"text","text":"}"}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`},
		{"deepseek", `{"choices":[{"message":{"role":"assistant","reasoning_content":"omitted","content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			c := fixture(t, tc.kind, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.answer) })
			result, err := c.Generate(t.Context(), sample())
			if err != nil || result.Text != "{}" || !result.UsageKnown || result.InputTokens != 8 || result.OutputTokens != 2 {
				t.Fatalf("unexpected visible completion or usage: %v", err)
			}
		})
	}
}

func TestStreamingTextAndAccounting(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		frames []string
	}{
		{"anthropic", []string{
			`{"type":"message_start","message":{"role":"assistant","usage":{"input_tokens":3,"cache_creation_input_tokens":1,"cache_read_input_tokens":4,"output_tokens":1}}}`,
			`{"type":"ping"}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"omitted"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"omitted"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"{"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		}},
		{"gemini", []string{
			`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"thought":true,"text":"omitted"},{"text":"{"}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"}"}]},"finishReason":"STOP"}]}`,
			`{"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":2,"thoughtsTokenCount":1}}`,
		}},
		{"openai", []string{
			`{"type":"response.queued","sequence_number":0}`,
			`{"type":"response.reasoning_summary_text.delta","delta":"omitted","sequence_number":1}`,
			`{"type":"response.output_text.delta","delta":"{","sequence_number":2}`,
			`{"type":"response.output_text.delta","delta":"}","sequence_number":3}`,
			`{"type":"response.completed","sequence_number":4,"response":{"status":"completed","usage":{"input_tokens":8,"output_tokens":3},"output":[{"type":"reasoning"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{}"}]}]}}`,
		}},
		{"openrouter", nil}, {"deepseek", nil}, {"custom", nil},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if tc.frames == nil {
				tc.frames = []string{
					`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"omitted"}}]}`,
					`{"choices":[{"index":0,"delta":{"content":[{"type":"text","text":"{"}]}}]}`,
					`{"choices":[{"index":0,"delta":{"content":"}"},"finish_reason":"stop"}]}`,
					`{"usage":{"prompt_tokens":8,"completion_tokens":3},"choices":[]}`,
					"[DONE]",
				}
			}
			c := fixture(t, tc.kind, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept") != "text/event-stream" || r.Method != "POST" {
					t.Error("unexpected streaming request")
				}
				var v object
				if json.NewDecoder(r.Body).Decode(&v) != nil {
					t.Error("invalid request body")
				}
				switch tc.kind {
				case "openai":
					if r.URL.Path != "/responses" || v["store"] != false {
						t.Error("response storage enabled")
					}
				case "openrouter":
					provider, _ := v["provider"].(map[string]any)
					if provider["allow_fallbacks"] != false || provider["data_collection"] != "deny" || provider["require_parameters"] != true {
						t.Error("gateway privacy policy lost")
					}
				case "deepseek":
					settings, _ := v["stream_options"].(map[string]any)
					if settings["include_usage"] != true || v["max_tokens"] != float64(24) {
						t.Error("missing stream usage request or token cap")
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, ": keepalive\n\n")
				for _, frame := range tc.frames {
					io.WriteString(w, "data: "+frame+"\n\n")
					w.(http.Flusher).Flush()
				}
			})
			if tc.kind == "openai" {
				c.config.Responses = true
			}
			p := budgetedStream(c)
			var shown []string
			got, err := p.Stream(t.Context(), sample(), func(s string) error { shown = append(shown, s); return nil })
			if err != nil || got.Text != "{}" || strings.Join(shown, "/") != "{/}" || !got.UsageKnown ||
				got.InputTokens != 8 || got.OutputTokens != 3 || p.Tokens.Snapshot().OutputDebited != 3 {
				t.Fatalf("unexpected reply, provisional text or usage: %v", err)
			}
		})
	}
}

func TestRejectUnsafeOrIncompleteProviderEvents(t *testing.T) {
	for _, tc := range []struct{ kind, event string }{
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"bad"}]},"finishReason":"STOP","safetyRatings":[{"blocked":true}]}]}`},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"bad","executableCode":{}}]},"finishReason":"STOP"}]}`},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"bad"}]},"finishReason":"STOP"}],"promptFeedback":{"blockReason":"SAFETY"}}`},
		{"gemini", `{"candidates":[{"index":1,"content":{"parts":[{"text":"bad"}]},"finishReason":"STOP"}]}`},
		{"anthropic", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"bad"}}`},
		{"anthropic", `{"type":"message_start","message":{"usage":{"input_tokens":1,"cache_read_input_tokens":-1}}}`},
		{"openai", `{"choices":[{"delta":{"role":"tool","content":"bad"}}]}`},
		{"openrouter", `{"choices":[{"index":1,"delta":{"content":"bad"}}]}`},
		{"custom", `{"choices":[{"delta":{"content":[{"type":"text","text":"bad"},{"type":"audio"}]}}]}`},
	} {
		var reply completion
		if json.Unmarshal([]byte(tc.event), &reply) != nil && tc.kind == "custom" {
			continue
		}
		out := output{limit: 24, emit: func(string) error { t.Fatal("unsafe text forwarded"); return nil }}
		if err := out.consume(tc.kind, "cove-7", reply); !errors.Is(err, ErrResponse) {
			t.Errorf("%s accepted an unexpected event", tc.kind)
		}
	}
	out := output{limit: 24, emit: func(string) error { t.Fatal("SSE error forwarded"); return nil }}
	data := "event: error\ndata: {\"choices\":[{\"delta\":{\"content\":\"bad\"}}]}\n\n"
	if err := out.stream(context.Background(), "custom", "cove-7", io.NopCloser(strings.NewReader(data))); !errors.Is(err, ErrResponse) {
		t.Fatal(err)
	}
}

func TestAnthropicRequiresOrderedCompleteBlocks(t *testing.T) {
	good := streamSamples()["anthropic"]
	for _, chunks := range [][]string{
		{good[0], good[0]},
		{good[0], good[1], good[2], good[5], good[6]},
		{good[0], good[1], `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"bad"}}`},
		{good[0], good[1], good[2], good[4], good[6]},
		{good[0], good[1], good[2], good[4], good[5], good[1], good[6]},
	} {
		out := output{limit: 24, emit: func(string) error { return nil }}
		stream := "data: " + strings.Join(chunks, "\n\ndata: ") + "\n\n"
		if err := out.stream(t.Context(), "anthropic", "cove-7", io.NopCloser(strings.NewReader(stream))); !errors.Is(err, ErrResponse) {
			t.Fatal("incomplete message accepted", err)
		}
	}
}

func TestChatZeroTemperatureOptIn(t *testing.T) {
	for _, kind := range []string{"openai", "custom"} {
		for _, stream := range []bool{true, false} {
			r := Request{Model: "demo", Prompt: "Sample.", MaxTokens: 8}
			_, p, err := payload(kind, r, stream)
			if _, exists := p["temperature"]; err != nil || exists {
				t.Fatal(kind, stream, p, err)
			}
			r.ZeroTemperature = true
			_, p, err = payload(kind, r, stream)
			if err != nil || p["temperature"] != 0 {
				t.Fatal(kind, stream, p, err)
			}
			if _, _, err = payload("responses", r, stream); err != ErrRequest {
				t.Fatal(err)
			}
		}
	}
}
