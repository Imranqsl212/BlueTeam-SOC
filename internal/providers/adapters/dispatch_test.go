package adapters

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"bluesoc/internal/providers/router"
)

// No listeners, installed commands or credentials. Every HTTP exchange
// terminates in the fixture, including the negative preflight control.
func memoryProvider(t *testing.T, kind string, reply func(*http.Request) string) *Client {
	t.Helper()
	c, err := New(Config{Kind: kind, BaseURL: CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = cliFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" {
			t.Fatal("unexpected fixture credential")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply(r)))}, nil
	})
	return c
}

func TestCLIExclusionBeforePreflight(t *testing.T) {
	for _, mode := range []string{"metadata", "service", "service-only"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			directory := ""
			serve := func(r *http.Request) string {
				calls++
				if r.Method != "GET" || r.URL.Path != "/api/tags" {
					t.Fatal("unexpected inference or model inspection")
				}
				return directory
			}
			service := memoryProvider(t, "ollama", serve)
			metadata := memoryProvider(t, "ollama", serve)
			source := service
			if mode == "metadata" {
				source = metadata
			}
			target := route("local-command", metadata)
			target.Model = CLIModel
			target.CLI = &CLI{service: service, command: func(context.Context) (*exec.Cmd, error) {
				t.Fatal("unexpected CLI invocation")
				return nil, ErrConfig
			}}
			if mode == "service-only" {
				target.Client = nil
			}
			pool := Pool{Targets: []Target{target}, Requirements: router.Requirements{RequestID: "fixture"}, Tokens: NewTokenBudget(96), Budget: router.NewBudget(0)}
			ctx, req := t.Context(), cliSample()
			if _, err := pool.Preview(ctx, req); err != nil || calls != 0 {
				t.Fatal("expected an eligible local preview")
			}
			directory = fmt.Sprintf(`{"models":[{"name":"registry.ollama.ai/library/%s","remote_model":"upstream"}],"has_more":true}`, CLIModel)
			if _, err := source.Catalog(ctx); !errors.Is(err, ErrResponse) || calls != 1 {
				t.Fatal("expected incomplete remote-alias metadata")
			}
			// If the gate regresses, even the preflight stops at this empty directory.
			directory = `{"models":[]}`
			if _, err := pool.Preview(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
				t.Error("preview allowed the denied alias")
			}
			if _, err := pool.Generate(ctx, req); !errors.Is(err, router.ErrNoEligibleRoute) {
				t.Error("generation admitted a denied CLI route")
			}
			if source == service {
				if _, err := target.CLI.Generate(ctx, req); !errors.Is(err, ErrRequest) {
					t.Error("direct CLI preflight ignored an existing exclusion")
				}
			}
			if calls != 1 || pool.Tokens.Snapshot() != (Usage{OutputLimit: 96}) {
				t.Error("denied alias incurred a preflight or a token charge")
			}
			directory = fmt.Sprintf(`{"models":[{"model":%q}]}`, CLIModel)
			if err := source.Test(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Preview(ctx, req); err != nil {
				t.Error("fresh local confirmation failed to restore eligibility")
			}
		})
	}
}

func TestAnthropicAssistantRole(t *testing.T) {
	for _, role := range []string{"assistant", "", "user", "system", "tool"} {
		t.Run(role, func(t *testing.T) {
			field := ""
			if role != "" {
				field = fmt.Sprintf(`"role":%q,`, role)
			}
			stream := false
			c := memoryProvider(t, "anthropic", func(r *http.Request) string {
				if r.Method != "POST" || r.URL.Path != "/messages" {
					t.Fatal("unexpected message request")
				}
				if !stream {
					return `{"type":"message",` + field + `"content":[{"type":"text","text":"{}"}],"stop_reason":"end_turn"}`
				}
				parts := streamSamples()["anthropic"]
				parts[0] = `{"type":"message_start","message":{` + field + `"usage":{"input_tokens":8}}}`
				return "data: " + strings.Join(parts, "\n\ndata: ") + "\n\n"
			})
			req := sample()
			complete, err := c.Generate(t.Context(), req)
			stream, req.JSON = true, false
			var shown strings.Builder
			chunked, streamErr := c.Stream(t.Context(), req, func(s string) error { shown.WriteString(s); return nil })
			if role == "assistant" || role == "" {
				if err != nil || streamErr != nil || complete.Text != "{}" || chunked.Text != "Лёд!" || shown.String() != chunked.Text {
					t.Error("valid assistant response rejected")
				}
			} else if !errors.Is(err, ErrResponse) || !errors.Is(streamErr, ErrResponse) || complete.Text != "" || chunked.Text != "" || shown.Len() != 0 {
				t.Error("non-assistant output accepted")
			}
		})
	}
}
