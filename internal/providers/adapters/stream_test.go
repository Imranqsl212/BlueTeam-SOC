package adapters

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func streamSamples() map[string][]string {
	return map[string][]string{
		"xai": {
			`{"type":"response.output_text.delta","delta":"Лёд"}`,
			`{"type":"response.output_text.delta","delta":"!"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Лёд!"}]}],"usage":{"input_tokens":8,"output_tokens":3}}}`,
		},
		"openai": {
			`{"choices":[{"delta":{"content":"Лёд"}}]}`,
			`{"choices":[{"delta":{"content":"!"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":3}}`,
			"[DONE]",
		},
		"ollama": {
			`{"model":"cove-7","response":"Лёд","done":false}`,
			`{"model":"cove-7","response":"!","done":true,"done_reason":"stop","prompt_eval_count":8,"eval_count":3}`,
		},
		"anthropic": {
			`{"type":"message_start","message":{"usage":{"input_tokens":8}}}`,
			`{"type":"content_block_start","content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"Лёд"}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"!"}}`,
			`{"type":"content_block_stop"}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		},
		"gemini": {
			`{"candidates":[{"content":{"parts":[{"text":"Лёд"}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"!"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3}}`,
		},
	}
}

func TestCustomDataFieldsAtByteBoundaries(t *testing.T) {
	for _, eol := range []string{"\r", "\n", "\r\n"} {
		header := strings.Join([]string{
			": keepalive", "data", "data: {", ": between fields",
			`data: "choices":[{"delta":{"content":"Лёд"},"finish_reason":"stop"}]}`, "", "",
		}, eol)
		for _, tc := range []struct {
			prefix, suffix string
			valid          bool
		}{
			{"", "", true},
			{"data:" + eol, "", false},
			{"data" + eol, "", false},
			{"", "data:", false},
		} {
			stream := header + tc.prefix + "data: [DONE]" + eol + eol + tc.suffix
			body := io.NopCloser(iotest.OneByteReader(strings.NewReader(stream)))
			var shown []string
			out := output{limit: 24, emit: func(s string) error { shown = append(shown, s); return nil }}
			err := out.stream(t.Context(), "custom", "cove-7", body)
			if len(shown) != 1 || shown[0] != "Лёд" || tc.valid && err != nil || !tc.valid && !errors.Is(err, ErrResponse) {
				t.Errorf("EOL %q, prefix %q, suffix %q: chunks %q, err %v", eol, tc.prefix, tc.suffix, shown, err)
			}
		}
	}
}

func TestProtocolStreams(t *testing.T) {
	for kind, parts := range streamSamples() {
		t.Run(kind, func(t *testing.T) {
			if kind != "ollama" {
				for i := range parts {
					parts[i] = "event: message\r\ndata: " + parts[i] + "\r\n\r\n"
				}
			} else {
				for i := range parts {
					parts[i] += "\n"
				}
			}
			c := fixture(t, kind, func(w http.ResponseWriter, r *http.Request) {
				if kind == "gemini" && r.URL.Query().Get("alt") != "sse" {
					t.Error("missing stream encoding")
				}
				for _, part := range parts {
					// Flush across a UTF-8 boundary, before every event ends.
					if i := strings.Index(part, "Л"); i >= 0 {
						io.WriteString(w, part[:i+1])
						w.(http.Flusher).Flush()
						part = part[i+1:]
					}
					io.WriteString(w, part)
				}
			})
			req := sample()
			req.JSON = false
			var chunks []string
			got, err := c.Stream(context.Background(), req, func(s string) error { chunks = append(chunks, s); return nil })
			if err != nil || !got.UsageKnown || got.InputTokens != 8 || got.OutputTokens != 3 || got.Text != "Лёд!" || strings.Join(chunks, "/") != "Лёд/!" {
				t.Fatalf("stream %v %#v, %v", chunks, got, err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			got, err = c.Stream(ctx, req, func(s string) error { cancel(); return nil })
			if !errors.Is(err, context.Canceled) || got.Text != "" {
				t.Fatalf("partial reply %v %v", got, err)
			}
			partial := strings.Join(parts[:len(parts)-1], "")
			out := output{emit: func(string) error { return nil }, limit: 24}
			err = out.stream(context.Background(), kind, req.Model, io.NopCloser(strings.NewReader(partial)))
			if !errors.Is(err, ErrResponse) {
				t.Fatal("truncated stream accepted")
			}
		})
	}
}

func TestPartialAndRejectedContent(t *testing.T) {
	for _, part := range []string{
		"data: {\n\n", "data: [DONE]\n\ndata: {}\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"\xff\"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{}]}}]}\n\n",
		"data: {\"error\":{\"message\":\"not available\"}}\n\n",
		"data: " + strings.Repeat("x", 150<<10),
	} {
		out := output{emit: func(string) error { t.Fatal("unsafe or malformed chunk"); return nil }, limit: 24}
		if !errors.Is(out.stream(context.Background(), "custom", "cove-7", io.NopCloser(strings.NewReader(part))), ErrResponse) {
			t.Fatal("invalid stream accepted")
		}
	}
}

func TestCustomEventStreamFraming(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, end string
		reject            bool
	}{
		{"leading BOM", "\ufeff", "\n", false},
		{"bare CR", "", "\r", false},
		{"split CRLF", "\ufeff", "\r\n", false},
		{"first event is an error", "\ufeffevent: error\n", "\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const base = "/tenant/blue/v1"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected authentication or query")
				}
				switch r.Method + " " + r.URL.Path {
				case "GET " + base + "/models":
					io.WriteString(w, `{"data":[{"id":"cove-7"}]}`)
				case "POST " + base + "/chat/completions":
					w.Header().Set("Content-Type", "text/event-stream")
					for _, b := range []byte(tc.prefix) {
						w.Write([]byte{b})
						w.(http.Flusher).Flush()
					}
					for _, frame := range streamSamples()["openai"] {
						io.WriteString(w, "data: "+frame)
						for _, b := range []byte(tc.end + tc.end) {
							w.Write([]byte{b})
							w.(http.Flusher).Flush()
						}
					}
				default:
					t.Error("unexpected custom API path")
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client, err := New(Config{Kind: "custom", BaseURL: server.URL + base + "/"})
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := client.Catalog(t.Context())
			if err != nil || len(catalog.Models) != 1 {
				t.Fatal("discovery failed", err)
			}
			req := Request{Model: catalog.Models[0].ID, Prompt: "Synthetic test", MaxTokens: 24}
			var chunks []string
			result, err := client.Stream(t.Context(), req, func(s string) error {
				chunks = append(chunks, s)
				return nil
			})
			if tc.reject {
				if !errors.Is(err, ErrResponse) || len(chunks) != 0 || result.Text != "" {
					t.Fatalf("error event forwarded %q, err %v", chunks, err)
				}
				return
			}
			if err != nil || strings.Join(chunks, "/") != "Лёд/!" || result.Text != "Лёд!" ||
				!result.UsageKnown || result.InputTokens != 8 || result.OutputTokens != 3 {
				t.Fatalf("fragments %q, result %q, err %v", chunks, result.Text, err)
			}
		})
	}
}
