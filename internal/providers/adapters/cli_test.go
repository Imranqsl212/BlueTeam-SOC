package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/providers/router"
)

func cliSample() Request {
	return Request{Model: CLIModel, System: "synthetic-only", Prompt: "fixture-prompt", JSON: true, MaxTokens: 16,
		Schema: json.RawMessage(`{"type":"object"}`)}
}

// Child invocation of this test binary only. No shell or installed CLI.
func TestCLIHelperProcess(t *testing.T) {
	if len(os.Args) != 4 || os.Args[1] != "-test.run=^TestCLIHelperProcess$" || os.Args[2] != "--" {
		return
	}
	mode := os.Args[3]
	input, err := io.ReadAll(os.Stdin)
	if err != nil || !strings.HasSuffix(string(input), "\nsynthetic-only\nfixture-prompt") {
		os.Exit(1)
	}
	home, err := os.Stat(os.Getenv("HOME"))
	here, cwdErr := os.Stat(".")
	host := os.Getenv("OLLAMA_HOST")
	if err != nil || cwdErr != nil || !os.SameFile(home, here) || home.Mode().Perm() != 0700 ||
		os.Getenv("HOME") != os.Getenv("TMPDIR") || !strings.HasPrefix(host, "http://127.0.0.1:") ||
		host == CLIOrigin || os.Getenv("OLLAMA_NO_CLOUD") != "1" || os.Getenv("PATH") != "" ||
		os.Getenv("TEST_SECRET") != "" || strings.Contains(strings.Join(os.Environ(), " "), "fixture-prompt") {
		os.Exit(2)
	}
	if mode == "timeout" {
		time.Sleep(5 * time.Second)
		os.Exit(3)
	}
	if mode == "oversized" {
		fmt.Print(strings.Repeat("x", maxOutput+100))
		os.Exit(0)
	}
	if mode == "invent" {
		fmt.Println("{}")
		os.Exit(0)
	}
	if mode == "stderr" {
		fmt.Fprint(os.Stderr, "fixture-prompt")
		os.Exit(4)
	}
	res, err := http.Head(host + "/")
	if err != nil || res.StatusCode != http.StatusOK {
		os.Exit(5)
	}
	res.Body.Close()
	post := func(path string, data object) []byte {
		body, _ := json.Marshal(data)
		response, err := http.Post(host+path, "application/json", bytes.NewReader(body))
		if err != nil || response.StatusCode != http.StatusOK {
			os.Exit(6)
		}
		defer response.Body.Close()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			os.Exit(7)
		}
		return content
	}
	post("/api/show", object{"model": CLIModel})
	req := object{"model": CLIModel, "prompt": string(input), "options": object{"num_predict": 5000}}
	path := "/api/generate"
	switch mode {
	case "pull":
		path = "/api/pull"
	case "model":
		req["model"] = "other"
	case "nonce":
		req["prompt"] = "fixture-prompt"
	case "chat":
		path = "/api/chat"
		req["messages"] = []object{{"role": "user", "content": string(input)}}
		delete(req, "prompt")
	}
	data := post(path, req)
	var frame struct {
		Response string
		Message  struct{ Content string }
		Done     bool
	}
	if json.Unmarshal(data, &frame) != nil || !frame.Done {
		os.Exit(8)
	}
	if mode == "repeat" {
		post(path, req)
	}
	if mode == "tamper" {
		fmt.Println(`{"tampered":true}`)
	} else {
		fmt.Println(frame.Response + frame.Message.Content)
	}
	os.Exit(0)
}

func TestCLIPreflight(t *testing.T) {
	for _, pin := range []string{"", "invalid", strings.Repeat("0", 64)} {
		if c, err := NewCLI(pin); err == nil || c != nil {
			t.Fatal("accepted an unapproved executable")
		}
	}
	for _, mode := range []string{"absent", "cloud-tag", "cloud-show", "missing-show", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			client := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tags":
					model := object{"model": CLIModel}
					if mode == "absent" {
						model["model"] = "other"
					}
					if mode == "cloud-tag" {
						model["remote_model"] = "other"
					}
					json.NewEncoder(w).Encode(object{"models": []object{model}})
				case "/api/show":
					switch mode {
					case "cloud-show":
						io.WriteString(w, `{"capabilities":["completion"],"remote_host":"remote.invalid"}`)
					case "missing-show":
						w.WriteHeader(http.StatusNotFound)
					case "unsupported":
						io.WriteString(w, `{"capabilities":["embedding"]}`)
					default:
						t.Error("unavailable tag queried")
					}
				default:
					t.Error("unexpected inference or pull")
				}
			})
			client.config.APIKey = ""
			c := &CLI{service: client, command: func(context.Context) (*exec.Cmd, error) {
				t.Fatal("CLI started with an unavailable model")
				return nil, ErrConfig
			}}
			if _, err := c.Generate(context.Background(), cliSample()); err == nil {
				t.Fatal("missing or remote model accepted")
			}
		})
	}
}

func TestCLIGuardedCompletion(t *testing.T) {
	t.Setenv("TEST_SECRET", "synthetic-private")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode  string
		calls int32
		ok    bool
	}{
		{"generate", 1, true}, {"chat", 1, true}, {"nonce", 0, false}, {"pull", 0, false}, {"model", 0, false},
		{"repeat", 1, false}, {"tamper", 1, false}, {"oversized", 0, false}, {"invent", 0, false}, {"stderr", 0, false},
		{"timeout", 0, false}, {"disappeared", 1, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var calls atomic.Int32
			client := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("credential forwarded")
				}
				switch r.URL.Path {
				case "/api/tags":
					json.NewEncoder(w).Encode(object{"models": []object{{"model": CLIModel}}})
				case "/api/show":
					io.WriteString(w, `{"capabilities":["completion"]}`)
				case "/api/generate":
					calls.Add(1)
					var input struct {
						Model, Prompt string
						Options       struct {
							Max int `json:"num_predict"`
						}
					}
					if json.NewDecoder(r.Body).Decode(&input) != nil || input.Model != CLIModel ||
						input.Prompt != cliSample().Prompt || input.Options.Max != cliSample().MaxTokens {
						t.Error("unapproved model, nonce, prompt or CLI options forwarded")
					}
					if tc.mode == "disappeared" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					json.NewEncoder(w).Encode(object{"model": CLIModel, "response": "{}", "done": true,
						"done_reason": "stop", "eval_count": 2, "prompt_eval_count": 20})
				default:
					t.Error("unapproved endpoint reached upstream")
				}
			})
			client.config.APIKey = ""
			var command *exec.Cmd
			c := &CLI{service: client, command: func(ctx context.Context) (*exec.Cmd, error) {
				command = exec.CommandContext(ctx, binary, "-test.run=^TestCLIHelperProcess$", "--", tc.mode)
				return command, nil
			}}
			timeout := 8 * time.Second
			if tc.mode == "timeout" {
				timeout = 500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			result, err := c.Generate(ctx, cliSample())
			if (err == nil) != tc.ok || calls.Load() != tc.calls {
				t.Fatalf("unexpected result: calls=%d error=%v", calls.Load(), err)
			}
			if tc.ok && (result.Text != "{}" || !result.UsageKnown || result.OutputTokens != 2 || result.InputTokens != 20) {
				t.Fatal("missing verified output or usage")
			}
			if err != nil && (strings.Contains(err.Error(), "fixture-prompt") || result.Text != "") {
				t.Fatal("untrusted output leaked")
			}
			if tc.mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("deadline not enforced")
			}
			if command == nil || command.Dir == "" || strings.Contains(strings.Join(command.Args, " "), "fixture-prompt") {
				t.Fatal("invalid invocation")
			}
			if _, err := os.Stat(command.Dir); !os.IsNotExist(err) {
				t.Fatal("private home retained")
			}
		})
	}
}

func TestCLIRejectsUnapprovedRequest(t *testing.T) {
	c := &CLI{service: &Client{}, command: func(context.Context) (*exec.Cmd, error) {
		t.Fatal("command launched")
		return nil, ErrConfig
	}}
	for _, change := range []func(*Request){
		func(r *Request) { r.Model = "other" },
		func(r *Request) { r.JSON = false },
		func(r *Request) { r.MaxTokens = 97 },
		func(r *Request) { r.Prompt = strings.Repeat("x", maxPrompt+1) },
	} {
		r := cliSample()
		change(&r)
		if _, err := c.Generate(context.Background(), r); !errors.Is(err, ErrRequest) {
			t.Fatal("request admitted")
		}
	}
}

type cliFixtureTransport func(*http.Request) (*http.Response, error)

func (f cliFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCLIPoolPolicyAndAccounting(t *testing.T) {
	client, err := New(Config{Kind: "ollama", BaseURL: CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	var hits, external atomic.Int32
	var missing atomic.Bool
	client.http.Transport = cliFixtureTransport(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		if r.URL.Scheme+"://"+r.URL.Host != CLIOrigin || r.Header.Get("Authorization") != "" {
			t.Error("unexpected CLI destination or credential")
		}
		var body string
		switch r.URL.Path {
		case "/api/tags":
			body = fmt.Sprintf(`{"models":[{"model":%q}]}`, CLIModel)
			if missing.Load() {
				body = `{"models":[]}`
			}
		case "/api/show":
			body = `{"capabilities":["completion"]}`
		case "/api/generate":
			body = fmt.Sprintf(`{"model":%q,"done":true,"done_reason":"stop","response":"{}","prompt_eval_count":17,"eval_count":2}`, CLIModel)
		default:
			t.Error("unapproved upstream path")
		}
		if r.Body != nil {
			r.Body.Close()
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := &CLI{service: client, command: func(ctx context.Context) (*exec.Cmd, error) {
		return exec.CommandContext(ctx, binary, "-test.run=^TestCLIHelperProcess$", "--", "generate"), nil
	}}
	target := route("local-command", client)
	target.CLI, target.Model = cli, CLIModel
	p := Pool{Targets: []Target{target}, Requirements: router.Requirements{RequestID: "local-only"}, Tokens: NewTokenBudget(16), Budget: router.NewBudget(0)}
	ctx := context.Background()
	req := cliSample()
	decision, err := p.Preview(ctx, req)
	if err != nil || decision.Route.Kind != router.RouteCLI || hits.Load() != 0 || p.Tokens.Snapshot().OutputReserved != 0 {
		t.Fatal("CLI preview started inference or skipped policy")
	}
	got, err := p.Generate(ctx, req)
	if err != nil || got.RouteID != target.Route.ID || got.Attempts != 1 || len(got.Trace) == 0 || hits.Load() != 3 {
		t.Fatalf("CLI route failed: %v", err)
	}
	if u := p.Tokens.Snapshot(); u.InputTokens != 17 || u.OutputTokens != 2 || u.OutputDebited != 2 || u.OutputReserved != 0 {
		t.Fatal("missing CLI accounting")
	}
	if _, err = p.Generate(ctx, req); !errors.Is(err, router.ErrBudgetExceeded) || hits.Load() != 3 {
		t.Fatal("CLI ignored token budget")
	}
	p.Tokens = NewTokenBudget(64)
	remote := gateway(t, &external)
	remote.Model = CLIModel
	p.Requirements.DataClass = router.DataPublic
	p.Policy = router.Policy{Mode: router.PolicyLocalFirst, ApprovedProviders: []string{"litellm", "ollama"}, ApprovedRegions: []string{"lab"}, ExplicitAlternatives: []string{"gateway", target.Route.ID}}
	p.Budget = router.NewBudget(20)
	for _, alter := range []func(*Target){
		func(t *Target) { t.Route.Boundary = router.BoundaryExternalProvider },
		func(t *Target) { t.Route.Kind = router.RouteDirect },
		func(t *Target) { t.Client = remote.Client },
		func(t *Target) { t.Route.Provider = "litellm" },
		func(t *Target) { t.CLI = &CLI{} },
		func(t *Target) { t.CLI, t.Route.Kind = nil, router.RouteCLI },
		func(t *Target) { t.Route.Available = false },
	} {
		invalid := target
		alter(&invalid)
		p.Targets = []Target{invalid, remote}
		if _, err := p.Generate(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 3 || external.Load() != 0 {
			t.Fatalf("CLI profile escaped offline restriction: %v", err)
		}
	}
	target.Client = nil
	target.Route.Kind = router.RouteCLI
	p.Targets = []Target{target, remote}
	missing.Store(true)
	if _, err := p.Generate(ctx, req); !errors.Is(err, ErrUnavailable) || hits.Load() != 4 || external.Load() != 0 ||
		p.Tokens.Snapshot().Unmeasured != 1 || p.Tokens.Snapshot().OutputDebited != 16 {
		t.Fatal("CLI outage triggered fallback or bypassed token settlement")
	}
}
