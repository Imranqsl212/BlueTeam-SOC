package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/providers/router"
)

// A nonzero tariff and an external-policy route exercise both ledgers.
// The actual service in these protocol tests always runs on loopback.
func budgetedStream(c *Client) Pool {
	t := route("synthetic-route", c)
	t.Route.Kind = router.RouteDirect
	t.Route.Boundary = router.BoundaryExternalProvider
	t.Route.UnitCost = router.KnownCost(3)
	return Pool{
		Targets: []Target{t}, Tokens: NewTokenBudget(96), Budget: router.NewBudget(12),
		Requirements: router.Requirements{RequestID: "synthetic-stream", DataClass: router.DataPublic},
		Policy:       router.Policy{Mode: router.PolicyBalanced, ApprovedProviders: []string{c.config.Kind}, ApprovedRegions: []string{"lab"}},
	}
}

func TestPoolStreamHTTPProfiles(t *testing.T) {
	for _, name := range append(Kinds(), "openai-responses", "custom-responses", "azure-responses") {
		t.Run(name, func(t *testing.T) {
			kind, responses := strings.CutSuffix(name, "-responses")
			protocol := kind
			if responses {
				protocol = "xai"
			}
			samples := streamSamples()
			frames := samples[protocol]
			if len(frames) == 0 {
				frames = samples["openai"]
			}
			var calls atomic.Int32
			client := fixture(t, kind, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct{ Stream bool }
				if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid stream request")
				}
				if kind == "gemini" {
					if !strings.HasSuffix(r.URL.Path, ":streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
						t.Error("missing SSE endpoint")
					}
				} else if !body.Stream {
					t.Error("streaming disabled")
				}
				if (r.URL.Path == "/responses") != (protocol == "xai") {
					t.Error("incorrect response protocol")
				}
				for _, frame := range frames {
					if kind == "ollama" {
						io.WriteString(w, frame+"\n")
					} else {
						io.WriteString(w, "data: "+frame+"\n\n")
					}
					w.(http.Flusher).Flush()
				}
			})
			client.config.Responses = responses
			p := budgetedStream(client)
			req := sample()
			req.JSON = false
			var chunks []string
			got, err := p.Stream(context.Background(), req, func(text string) error {
				if p.Budget.Snapshot().Reserved != 3 || p.Tokens.Snapshot().OutputReserved != 24 {
					t.Error("output delivered before reservation")
				}
				chunks = append(chunks, text)
				return nil
			})
			if err != nil || calls.Load() != 1 || !slices.Equal(chunks, []string{"Лёд", "!"}) ||
				got.Text != "Лёд!" || !got.UsageKnown || got.Attempts != 1 || got.RouteID != "synthetic-route" || got.Cost != router.KnownCost(3) || len(got.Trace) == 0 {
				t.Fatalf("stream %v, response %+v, error %v", chunks, got, err)
			}
			u, b := p.Tokens.Snapshot(), p.Budget.Snapshot()
			if u.InputTokens != 8 || u.OutputTokens != 3 || u.OutputDebited != 3 || u.OutputReserved != 0 || u.Unmeasured != 0 || b.Committed != 3 || b.Reserved != 0 {
				t.Fatalf("incorrect accounting %+v %+v", u, b)
			}
		})
	}
}

func TestPoolStreamTrialHidesGeneratedText(t *testing.T) {
	var calls atomic.Int32
	c := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Prompt  string
			Stream  bool
			Options struct {
				Limit int `json:"num_predict"`
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Prompt != trialPrompt || !req.Stream || req.Options.Limit != 48 {
			t.Error("unexpected trial input")
		}
		chunks := []string{`{"transfer_`, `established":false}`}
		if calls.Add(1) == 2 {
			chunks = []string{`{"transfer_established":false,`, `"note":"untrusted-provider-text"}`}
		}
		for _, part := range chunks {
			json.NewEncoder(w).Encode(object{"model": "cove-7", "response": part, "done": false})
		}
		json.NewEncoder(w).Encode(object{"model": "cove-7", "done": true, "done_reason": "stop"})
	})
	p := budgetedStream(c)
	for i := range 2 {
		var previous TrialProgress
		got, err := p.StreamTrial(context.Background(), func(progress TrialProgress) error {
			data, _ := json.Marshal(progress)
			if progress.RouteID != "synthetic-route" || progress.Model != "cove-7" || progress.Chunks != previous.Chunks+1 || progress.Bytes <= previous.Bytes ||
				strings.Contains(string(data), "transfer_") || strings.Contains(string(data), "untrusted-provider-text") {
				t.Error("non-monotonic or unsafe progress")
			}
			previous = progress
			return nil
		})
		data, _ := json.Marshal(got)
		if err != nil || got.Verified != (i == 0) || got.Usage.Text != "" || previous.Chunks != 2 || got.Usage.UsageKnown ||
			strings.Contains(string(data), "untrusted-provider-text") || strings.Contains(string(data), "transfer_") {
			t.Fatalf("incorrect synthetic trial outcome: %v", err)
		}
	}
	if u := p.Tokens.Snapshot(); u.Unmeasured != 2 || u.OutputDebited != 96 || u.OutputReserved != 0 {
		t.Fatal("missing usage was treated as free")
	}
	if _, err := p.StreamTrial(context.Background(), func(TrialProgress) error { return nil }); !errors.Is(err, router.ErrBudgetExceeded) ||
		calls.Load() != 2 || p.Budget.Snapshot().Committed != 6 || p.Budget.Snapshot().Reserved != 0 {
		t.Fatal("token rejection leaked a charge or reached the model")
	}
}

func TestPoolStreamNeverChangesRoutes(t *testing.T) {
	var hits, fallback atomic.Int32
	first := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, `{"model":"cove-7","response":"prefix","done":false}`+"\n")
	})
	edge := gateway(t, &fallback)
	p := Pool{
		Targets:      []Target{route("first", first), edge},
		Requirements: router.Requirements{RequestID: "fixture", DataClass: router.DataPublic},
		Policy:       router.Policy{Mode: router.PolicyLocalFirst, ExplicitAlternatives: []string{"gateway"}, ApprovedProviders: []string{"litellm"}, ApprovedRegions: []string{"lab"}},
		Tokens:       NewTokenBudget(96), Budget: router.NewBudget(20),
	}
	req := sample()
	for _, tc := range []struct {
		callback, errorWant error
		chunks              int
	}{
		{nil, ErrUnavailable, 0}, {nil, ErrResponse, 1}, {ErrUnavailable, ErrUnavailable, 1},
	} {
		var chunks int
		got, err := p.Stream(context.Background(), req, func(string) error { chunks++; return tc.callback })
		if !errors.Is(err, tc.errorWant) || chunks != tc.chunks || got.Text != "" || fallback.Load() != 0 {
			t.Fatalf("unexpected retry or partial result: %v", err)
		}
	}
	p.Targets[0].Route.Available = false
	if _, err := p.Stream(context.Background(), req, func(string) error { return nil }); !errors.Is(err, router.ErrNoEligibleRoute) || hits.Load() != 3 || fallback.Load() != 0 {
		t.Fatal("unavailable local stream silently changed boundary")
	}
	if u, b := p.Tokens.Snapshot(), p.Budget.Snapshot(); u.Unmeasured != 3 || u.OutputDebited != 72 || u.OutputReserved != 0 || b.Reserved != 0 || b.Committed != 0 {
		t.Fatalf("unexpected accounting %+v %+v", u, b)
	}
}

func TestPoolStreamDisconnectAndCancellation(t *testing.T) {
	writeFailure := errors.New("fixture disconnected")
	for _, mode := range []string{"cancel", "disconnect", "waiting"} {
		t.Run(mode, func(t *testing.T) {
			stopped := make(chan struct{})
			c := fixture(t, "custom", func(w http.ResponseWriter, r *http.Request) {
				defer close(stopped)
				io.Copy(io.Discard, r.Body)
				io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(4 * time.Second):
					t.Error("client did not abandon the stream")
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			p := budgetedStream(c)
			calls := 0
			got, err := p.StreamTrial(ctx, func(progress TrialProgress) error {
				calls++
				switch mode {
				case "cancel":
					cancel()
				case "disconnect":
					return writeFailure
				case "waiting":
					time.AfterFunc(20*time.Millisecond, cancel)
				}
				return nil
			})
			want := context.Canceled
			if mode == "disconnect" {
				want = writeFailure
			}
			if !errors.Is(err, want) || calls != 1 || got.Verified || got.Usage.Text != "" {
				t.Fatalf("unexpected completion: callbacks=%d err=%v", calls, err)
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("upstream request still open")
			}
			if u, b := p.Tokens.Snapshot(), p.Budget.Snapshot(); u.Unmeasured != 1 || u.OutputDebited != 48 || u.OutputReserved != 0 || b.Reserved != 0 || b.Committed != 3 {
				t.Fatalf("disconnect escaped accounting: %+v %+v", u, b)
			}
		})
	}
}

func TestPoolStreamNoDispatchAndSharedLimits(t *testing.T) {
	var calls atomic.Int32
	c := fixture(t, "custom", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	})
	p := budgetedStream(c)
	p.Tokens = NewTokenBudget(24)
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ignore := func(string) error { return nil }
	if _, err := p.Stream(canceled, sample(), ignore); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored preflight cancellation")
	}
	if _, err := p.Stream(ctx, sample(), nil); !errors.Is(err, ErrRequest) {
		t.Fatal("missing callback accepted")
	}
	if _, err := p.StreamTrial(ctx, nil); !errors.Is(err, ErrRequest) {
		t.Fatal("missing progress callback accepted")
	}
	cli := p
	cli.Targets = slices.Clone(p.Targets)
	cli.Targets[0].CLI = &CLI{}
	if _, err := cli.StreamTrial(ctx, func(TrialProgress) error { return nil }); !errors.Is(err, ErrRequest) {
		t.Fatal("unsupported CLI trial accepted")
	}
	if _, err := cli.Stream(ctx, sample(), ignore); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Fatal("unsupported CLI stream accepted")
	}
	multi := p
	multi.Targets = []Target{p.Targets[0], p.Targets[0]}
	if _, err := multi.StreamTrial(ctx, func(TrialProgress) error { return nil }); !errors.Is(err, ErrRequest) {
		t.Fatal("ambiguous synthetic target")
	}
	p.Budget = router.NewBudget(2)
	if _, err := p.Stream(ctx, sample(), ignore); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Fatal("cost limit ignored")
	}
	if calls.Load() != 0 || p.Tokens.Snapshot().OutputReserved != 0 || p.Tokens.Snapshot().OutputDebited != 0 {
		t.Fatal("request dispatched during rejection")
	}
	p.Budget = router.NewBudget(12)
	if _, err := p.Stream(ctx, sample(), func(string) error {
		// Call both APIs while this stream still holds the whole allowance.
		if _, err := p.Generate(ctx, sample()); !errors.Is(err, router.ErrBudgetExceeded) {
			t.Fatal("concurrent non-stream exceeded token cap")
		}
		if _, err := p.Stream(ctx, sample(), ignore); !errors.Is(err, router.ErrBudgetExceeded) {
			t.Fatal("concurrent stream exceeded token cap")
		}
		if p.Budget.Snapshot().Reserved != 3 {
			t.Fatal("rejected call leaked cost hold")
		}
		return nil
	}); err != nil || calls.Load() != 1 || p.Tokens.Snapshot().OutputDebited != 2 || p.Budget.Snapshot().Committed != 3 {
		t.Fatalf("shared limits failed: %v", err)
	}
}

func TestPoolStreamRejectsRepeatedSequenceAndInvalidUsage(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		frames  []string
		visible int
	}{
		{"xai", []string{`{"type":"response.output_text.delta","delta":"first","sequence_number":1}`, `{"type":"response.output_text.delta","delta":"first","sequence_number":1}`}, 1},
		{"openai", []string{`{"choices":[{"delta":{"content":"bad"}}],"usage":{"prompt_tokens":8,"completion_tokens":25}}`}, 0},
		{"openai", []string{`{"choices":[{"delta":{"content":"a"}}],"usage":{"prompt_tokens":8,"completion_tokens":5}}`, `{"choices":[{"delta":{"content":"b"}}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`}, 1},
	} {
		c := fixture(t, tc.kind, func(w http.ResponseWriter, r *http.Request) {
			for _, frame := range tc.frames {
				io.WriteString(w, "data: "+frame+"\n\n")
			}
		})
		p := budgetedStream(c)
		n := 0
		got, err := p.Stream(context.Background(), sample(), func(string) error { n++; return nil })
		if !errors.Is(err, ErrResponse) || got.Text != "" || n != tc.visible || p.Tokens.Snapshot().OutputDebited != 24 || p.Budget.Snapshot().Committed != 3 {
			t.Fatalf("%s invalid stream: chunks=%d err=%v", tc.kind, n, err)
		}
	}
}

// Requires the separately managed cloud-disabled launcher. A synthetic
// negative control is the only input to the approved local model.
func TestPoolStreamLocalOllama(t *testing.T) {
	if os.Getenv("BLUE_FLEET_TEST_OLLAMA") != "1" {
		t.Skip("requires the isolated local model launcher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := New(Config{Kind: "ollama", BaseURL: CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(ctx)
	if err != nil || !slices.ContainsFunc(models, func(m Model) bool { return m.ID == CLIModel }) {
		t.Fatalf("approved local model unavailable: %v", err)
	}
	target := route("local-test", client)
	target.Model = CLIModel
	pool := Pool{Targets: []Target{target}, Tokens: NewTokenBudget(96), Budget: router.NewBudget(0),
		Requirements: router.Requirements{RequestID: "synthetic-stream", DataClass: router.DataRestricted}}
	var progress TrialProgress
	trial, err := pool.StreamTrial(ctx, func(p TrialProgress) error {
		if p.RouteID != target.Route.ID || p.Model != target.Model || p.Chunks != progress.Chunks+1 || p.Bytes <= progress.Bytes {
			t.Fatal("invalid progress")
		}
		progress = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	u := pool.Tokens.Snapshot()
	t.Logf("synthetic trial status %s, %d chunks, %d bytes, %d input and %d output tokens", trial.Status, progress.Chunks, progress.Bytes, u.InputTokens, u.OutputTokens)
	if !trial.Verified || trial.Status != "verified" || trial.Usage.Text != "" || progress.Chunks < 2 || !trial.Usage.UsageKnown ||
		u.InputTokens == 0 || u.OutputTokens == 0 || u.OutputDebited != u.OutputTokens || u.OutputReserved != 0 || u.Unmeasured != 0 {
		t.Fatal("unverified completion or incorrect accounting")
	}
	abort, stop := context.WithCancel(ctx)
	defer stop()
	n := 0
	trial, err = pool.StreamTrial(abort, func(TrialProgress) error {
		n++
		stop()
		return nil
	})
	after := pool.Tokens.Snapshot()
	if !errors.Is(err, context.Canceled) || trial.Verified || n != 1 || after.OutputReserved != 0 || after.Unmeasured != 1 || after.OutputDebited != u.OutputDebited+48 {
		t.Fatal("local cancellation or accounting failed")
	}
}
