package adapters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"testing"

	"bluesoc/internal/providers/router"
)

// Split the same two calls as Pool.run so discovery finishes exactly
// between route selection and dispatch, without timing or a real endpoint.
func TestPoolRefreshBeforeDispatch(t *testing.T) {
	for _, mode := range []string{"generate", "stream", "cli"} {
		t.Run(mode, func(t *testing.T) {
			ctx, req := t.Context(), sample()
			calls := 0
			kind := "vllm"
			if mode == "cli" {
				kind, req = "ollama", cliSample()
			}
			client := memoryProvider(t, kind, func(r *http.Request) string {
				calls++
				if r.Method != "GET" {
					t.Fatal("unexpected inference")
				}
				if mode == "cli" {
					return fmt.Sprintf(`{"models":[{"name":%q,"remote_model":"remote"}]}`, CLIModel)
				}
				return `{"data":[{"id":"cove-7","architecture":{"output_modalities":["audio"]}}]}`
			})
			p := budgetedStream(client)
			if mode == "cli" {
				target := route("local-command", client)
				target.Model = CLIModel
				target.CLI = &CLI{
					service: memoryProvider(t, "ollama", func(*http.Request) string {
						calls++
						return `{"models":[]}`
					}),
					command: func(context.Context) (*exec.Cmd, error) {
						t.Fatal("unexpected CLI invocation")
						return nil, ErrConfig
					},
				}
				p.Targets = []Target{target}
			}
			before, tokens := p.Budget.Snapshot(), p.Tokens.Snapshot()
			d, err := p.choose(ctx, req, nil)
			if err != nil || (mode != "cli" && p.Budget.Snapshot().Reserved != 3) {
				t.Fatal("expected an initially eligible route", err)
			}
			if _, err := client.Catalog(ctx); err != nil || client.ModelPermitted(req.Model) {
				t.Fatal("fixture did not exclude the selected model", err)
			}
			var emit func(string) error
			if mode == "stream" {
				emit = func(string) error { t.Fatal("unexpected emission"); return nil }
			}
			_, err = p.attempt(ctx, req, p.Targets[0], d, emit)
			if !errors.Is(err, router.ErrNoEligibleRoute) {
				t.Errorf("expected rejection, got %v", err)
			}
			if calls != 1 || p.Budget.Snapshot() != before || p.Tokens.Snapshot() != tokens {
				t.Fatalf("expected only discovery and no charge, got %d calls, cost %+v, tokens %+v",
					calls, p.Budget.Snapshot(), p.Tokens.Snapshot())
			}
		})
	}
}

func TestPoolExternalRetryRequiresApprovedID(t *testing.T) {
	calls := 0
	c := memoryProvider(t, "vllm", func(r *http.Request) string {
		calls++
		return `{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`
	})
	p := budgetedStream(c)
	p.Requirements.ExcludedRouteIDs = []string{"previous-route"}
	p.Policy.ExplicitAlternatives = []string{"synthetic-route-other"}
	_, err := p.Generate(t.Context(), sample())
	if !errors.Is(err, router.ErrNoEligibleRoute) || calls != 0 ||
		p.Budget.Snapshot() != (router.BudgetSnapshot{Cap: 12, Remaining: 12}) ||
		p.Tokens.Snapshot() != (Usage{OutputLimit: 96}) {
		t.Fatal("an unapproved fallback called the transport or changed a ledger", err)
	}
	p.Policy.ExplicitAlternatives = []string{p.Targets[0].Route.ID}
	if _, err := p.Generate(t.Context(), sample()); err != nil || calls != 1 ||
		p.Budget.Snapshot().Committed != 3 || p.Tokens.Snapshot().OutputDebited != 1 {
		t.Fatal("approved fallback did not dispatch and charge once", err)
	}
}

func TestPoolDispatchedCallbackErrorStillCharges(t *testing.T) {
	calls := 0
	c := memoryProvider(t, "vllm", func(r *http.Request) string {
		calls++
		return "data: " + `{"choices":[{"delta":{"content":"a"}}]}` + "\n\n"
	})
	p := budgetedStream(c)
	_, err := p.Stream(t.Context(), sample(), func(string) error { return ErrRequest })
	if !errors.Is(err, ErrRequest) || calls != 1 ||
		p.Budget.Snapshot() != (router.BudgetSnapshot{Cap: 12, Committed: 3, Remaining: 9}) ||
		p.Tokens.Snapshot() != (Usage{OutputLimit: 96, OutputDebited: 24, Unmeasured: 1}) {
		t.Fatalf("post-dispatch accounting changed: %v cost %+v, tokens %+v", err, p.Budget.Snapshot(), p.Tokens.Snapshot())
	}
}
