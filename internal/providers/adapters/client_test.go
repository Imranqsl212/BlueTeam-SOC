package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T, kind string, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(Config{Kind: kind, BaseURL: s.URL, APIKey: "synthetic-credential"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sample() Request {
	return Request{System: "Produce a status", Prompt: "Reply with a JSON object.", Model: "cove-7", JSON: true, MaxTokens: 24}
}

// These are synthetic, loopback protocol tests. They do not certify a
// specific vendor account, model, CLI installation or deployment.
func TestProfilesListTestAndGenerate(t *testing.T) {
	for _, kind := range Kinds() {
		t.Run(kind, func(t *testing.T) {
			metadata, generate := "/models", "/chat/completions"
			auth, value := "Authorization", "Bearer synthetic-credential"
			list := `{"data":[{"id":"cove-7"},{"id":"cove-7"}]}`
			complete := `{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":3}}`
			switch kind {
			case "xai":
				generate = "/responses"
				complete = `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{}"}]}],"usage":{"input_tokens":20,"output_tokens":3}}`
			case "azure":
				auth, value = "api-key", "synthetic-credential"
			case "gemini":
				auth, value = "x-goog-api-key", "synthetic-credential"
				generate = "/models/cove-7:generateContent"
				list = `{"models":[{"name":"models/cove-7","displayName":"Cove","supportedGenerationMethods":["generateContent"]},{"name":"models/other","supportedGenerationMethods":["embedContent"]}]}`
				complete = `{"candidates":[{"content":{"parts":[{"thought":true,"text":"private"},{"text":"{}"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":2,"thoughtsTokenCount":1}}`
			case "ollama":
				metadata, generate = "/api/tags", "/api/generate"
				list = `{"models":[{"name":"cove-7"},{"model":"blocked:cloud"},{"name":"elsewhere","remote_host":"fixture.invalid"}]}`
				complete = `{"model":"cove-7","response":"{}","done":true,"done_reason":"stop","prompt_eval_count":20,"eval_count":3}`
			case "anthropic":
				auth, value = "x-api-key", "synthetic-credential"
				generate = "/messages"
				list = `{"data":[{"id":"cove-7","display_name":"Cove"}],"has_more":false}`
				complete = `{"content":[{"type":"text","text":"{}"}],"stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":3}}`
			}
			var gets, posts atomic.Int32
			client := fixture(t, kind, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(auth) != value || r.URL.RawQuery != "" {
					t.Error("unexpected authorization or query")
				}
				if kind == "anthropic" && r.Header.Get("anthropic-version") != "2023-06-01" {
					t.Error("missing protocol version")
				}
				switch r.Method {
				case "GET":
					gets.Add(1)
					if r.URL.Path != metadata {
						t.Errorf("GET %q", r.URL.Path)
					}
					io.WriteString(w, list)
				case "POST":
					posts.Add(1)
					if r.URL.Path != generate || r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("POST %s", r.URL.Path)
					}
					data, err := io.ReadAll(r.Body)
					if err != nil || !json.Valid(data) || !strings.Contains(string(data), "24") || !strings.Contains(string(data), sample().Prompt) || strings.Contains(string(data), "synthetic-credential") {
						t.Error("bad request body")
					}
					if kind == "openrouter" && !strings.Contains(string(data), `"allow_fallbacks":false`) {
						t.Error("gateway fallback enabled")
					}
					if kind == "openai" && !strings.Contains(string(data), `"max_completion_tokens":24`) {
						t.Error("missing output cap")
					}
					io.WriteString(w, complete)
				default:
					t.Errorf("unexpected %s", r.Method)
				}
			})
			ctx := context.Background()
			if kind == "vertex" {
				if !errors.Is(client.Test(ctx), ErrDiscovery) || gets.Load() != 0 {
					t.Fatal("manufactured discovery")
				}
			} else {
				if err := client.Test(ctx); err != nil {
					t.Fatal(err)
				}
				got, err := client.Models(ctx)
				want := 1
				if kind == "gemini" {
					want = 2 // Retain the embedding-only row in the full inventory.
				}
				if err != nil || len(got) != want || got[0].ID != "cove-7" || gets.Load() != 2 {
					t.Fatalf("discovery %v %v", got, err)
				}
				if kind == "gemini" && (got[1].ID != "other" || client.ModelPermitted("other")) {
					t.Fatal("embedding-only ID was lost or allowed for generation")
				}
			}
			if posts.Load() != 0 {
				t.Fatal("discovery inferred")
			}
			got, err := client.Generate(ctx, sample())
			if err != nil || !got.UsageKnown || got.InputTokens != 20 || got.OutputTokens != 3 || got.Text != "{}" || posts.Load() != 1 {
				t.Fatalf("bad generation %#v %v", got, err)
			}
		})
	}
}

func TestBoundedCatalogPages(t *testing.T) {
	for _, kind := range []string{"gemini", "anthropic"} {
		t.Run(kind, func(t *testing.T) {
			var repeat atomic.Bool
			c := fixture(t, kind, func(w http.ResponseWriter, r *http.Request) {
				if kind == "gemini" {
					if r.URL.RawQuery == "" || repeat.Load() {
						io.WriteString(w, `{"models":[{"name":"models/a"}],"nextPageToken":"a+b &?"}`)
						return
					}
					if r.URL.Query().Get("pageToken") != "a+b &?" {
						t.Error("incorrect token")
					}
					io.WriteString(w, `{"models":[{"name":"models/b"}]}`)
				} else {
					if r.URL.RawQuery == "" || repeat.Load() {
						io.WriteString(w, `{"data":[{"id":"a"}],"has_more":true,"last_id":"a"}`)
						return
					}
					if r.URL.Query().Get("after_id") != "a" {
						t.Error("incorrect cursor")
					}
					io.WriteString(w, `{"data":[{"id":"b"}],"has_more":false}`)
				}
			})
			got, err := c.Models(context.Background())
			if err != nil || len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
				t.Fatalf("pages=%v, err=%v", got, err)
			}
			repeat.Store(true)
			if got, err := c.Models(context.Background()); !errors.Is(err, ErrResponse) || got != nil {
				t.Fatal("accepted a repeating page")
			}
		})
	}
}

func TestConfigurationAndRedaction(t *testing.T) {
	// Assemble deliberately invalid inputs in memory. No requests are made.
	unsafeURL := url.URL{Scheme: "https", Host: "example.invalid", User: url.UserPassword("example", "fixture-only")}
	userOnly := url.URL{Scheme: "https", Host: "example.invalid", User: url.User("example")}
	for _, endpoint := range []string{"http://127.0.0.1", "http://127.0.0.1:0", "https://127.0.0.1:42/%2e", "http://127.0.0.1:43/../models", "http://127.0.0.1:12?secret", "https://example.invalid#credentials", unsafeURL.String(), userOnly.String(), "http://example.invalid", "https://10.3.4.5", "http://[::1%25en0]:32", "https://169.254.169.254", "https://localhost:43", "file:///tmp/example"} {
		if _, err := New(Config{Kind: "custom", BaseURL: endpoint, AllowRemote: true}); !errors.Is(err, ErrConfig) {
			t.Error("accepted an invalid provider endpoint")
		}
	}
	for _, cfg := range []Config{{Kind: "missing"}, {Kind: "openai"}, {Kind: "ollama", APIKey: "test\ninvalid"}} {
		if _, err := New(cfg); err == nil {
			t.Fatal("bad configuration accepted")
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.1.1.3", "::1", "fe80::1", "fc00::2", "192.0.2.4", "169.254.169.254", "100.64.0.3", "64:ff9b::1234:5678", "224.0.0.1"} {
		if publicAddress(netip.MustParseAddr(ip)) {
			t.Fatal("restricted destination", ip)
		}
	}
	cfg := Config{Kind: "custom", BaseURL: "https://models.example.invalid/api/v1/", AllowRemote: true, APIKey: "redact-this"}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	if strings.Contains(fmt.Sprintf("%s %v %#v %v %#v", raw, cfg, cfg, c, c), cfg.APIKey) {
		t.Fatal("key exposed")
	}
	for _, id := range []string{"../etc", "?x", "m#fragment", "http://test", "../a/b", "x%20", "test\n", "x/../y", "", strings.Repeat("a", 257)} {
		if ValidModelID(id) {
			t.Errorf("accepted model ID %q", id)
		}
	}
	for _, id := range []string{"qwen:7b-cloud", "other:cloud", "model@cloud"} {
		if validID("ollama", id) {
			t.Errorf("accepted remote model %s", id)
		}
	}
}

func TestNoRedirectOrCredentialInErrors(t *testing.T) {
	var forwarded atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded.Add(1) }))
	defer sink.Close()
	for code, expected := range map[int]error{307: ErrRejected, 400: ErrRejected, 401: ErrCredentials, 403: ErrCredentials, 429: ErrRateLimit, 502: ErrUnavailable} {
		c := fixture(t, "custom", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", sink.URL)
			w.WriteHeader(code)
			io.WriteString(w, r.Header.Get("Authorization"))
		})
		_, err := c.Generate(context.Background(), sample())
		if !errors.Is(err, expected) || strings.Contains(err.Error(), "synthetic-credential") {
			t.Fatalf("response %d, error %v", code, err)
		}
	}
	if forwarded.Load() != 0 {
		t.Fatal("followed redirect")
	}
}

func TestInterruptedAndInvalidReplies(t *testing.T) {
	c := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("client timeout did not close the loopback request")
		}
	})
	ctx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if _, err := c.Generate(ctx, sample()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	for _, body := range []string{
		`{"choices":[{"message":{"content":"{}"},"finish_reason":"length"}]}`,
		`{"choices":[{"message":{"content":"{}","tool_calls":[{}]},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"completion_tokens":25}}`,
		`{"choices":[{"message":{"content":"unterminated"},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"{}"}}]}`, `{"choices":[]}`, strings.Repeat("a", maxResponse+1),
	} {
		c := fixture(t, "custom", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, err := c.Generate(context.Background(), sample()); !errors.Is(err, ErrResponse) {
			t.Errorf("invalid response accepted: %v", err)
		}
	}
}
