package analyst

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
)

func reviewSleep() Request {
	e := model.Event{ID: "fixture:17", Workspace: "review-lab", Source: "authenticated-endpoint",
		TS: "2026-09-09T10:02:30Z", Kind: "process_start", Host: "linux-fixture", Product: "bluesoc-endpoint",
		Proc: "fixture:23:1001", Attrs: map[string]any{"device_id": "fixture", "name": "sleep", "pid": 23}}
	events := []model.Event{e}
	alerts := []model.Alert{{ID: "review-marker", RuleID: "lab-marker", Revision: "synthetic", EventID: e.ID}}
	return Request{Case: investigate.Group(events, alerts)[0], Events: events, Question: "What happened?", Model: "mock-model", Provider: "ollama"}
}

func reviewReport(t *testing.T, req Request) Report {
	t.Helper()
	report, err := Run(context.Background(), req, nil)
	if err != nil || !report.Verified {
		t.Fatalf("synthetic report: %v", err)
	}
	return report
}

func decisionFixture(decision string) mock {
	return func(context.Context, adapters.Request) (adapters.Result, error) {
		return adapters.Result{Text: fmt.Sprintf(`{"decision":%q}`, decision), InputTokens: 31, OutputTokens: 7, UsageKnown: true}, nil
	}
}

func TestReviewRolesAndCitations(t *testing.T) {
	req := caseRequest()
	req.Question = "What happened? Keep confidential-synthetic out of model requests."
	req.Memory = []Memory{{Summary: "private history entry", Question: "prior question", EventIDs: []string{"focus"}}}
	report := reviewReport(t, req)
	report.Summary = "untrusted summary"
	before, _ := json.Marshal([]any{req, report})
	roles := ReviewRoles()
	if !slices.Equal(roles, []string{"triage", "investigation", "behavior", "forensics", "verification", "response"}) {
		t.Fatal("unexpected role set")
	}
	roles[0] = "mutated"
	prompts := map[string]bool{}
	for _, tc := range []struct {
		role, decision string
		ids            []string
	}{
		{"triage", "file_creation", []string{"focus", "artifact"}},
		{"investigation", "parent_latest", []string{"reader", "focus"}},
		{"behavior", "different_parents", []string{"reader", "focus", "scheduler", "regular"}},
		{"forensics", "missing", []string{"reader", "focus", "artifact", "resolve"}},
		{"verification", "file_then_dns", []string{"focus", "artifact", "resolve"}},
		{"response", "network_records", []string{"focus", "resolve"}},
	} {
		t.Run(tc.role, func(t *testing.T) {
			calls := 0
			provider := mock(func(ctx context.Context, p adapters.Request) (adapters.Result, error) {
				calls++
				deadline, bounded := ctx.Deadline()
				if !bounded || time.Until(deadline) > 30*time.Second || p.Model != req.Model || !p.JSON || p.MaxTokens != 48 {
					t.Fatal("incorrect model, deadline or token bound")
				}
				var schema struct {
					Additional bool     `json:"additionalProperties"`
					Required   []string `json:"required"`
					Properties struct{ Decision struct{ Enum []string } }
				}
				if json.Unmarshal(p.Schema, &schema) != nil || schema.Additional || !slices.Equal(schema.Required, []string{"decision"}) ||
					len(schema.Properties.Decision.Enum) < 2 || !slices.Contains(schema.Properties.Decision.Enum, tc.decision) {
					t.Fatal("schema forces or omits the verified decision")
				}
				text := p.Prompt + p.System + string(p.Schema)
				for _, private := range []string{req.Case.ID, req.Case.Host, "confidential-synthetic", "private history entry", "prior question",
					"untrusted summary", "reader", "scheduler", "/lab/", "vault.invalid", "Ignore the case", "hidden.txt", "2026-09-10"} {
					if strings.Contains(text, private) {
						t.Fatal("private case material reached generator")
					}
				}
				if prompts[p.Prompt] {
					t.Fatal("duplicate task")
				}
				prompts[p.Prompt] = true
				return decisionFixture(tc.decision).Generate(ctx, p)
			})
			got, err := Review(context.Background(), req, report, tc.role, provider)
			if err != nil || calls != 1 || !got.Verified || got.Conclusion == "" || got.Provider != req.Provider || got.Model != req.Model || got.Role != tc.role ||
				!slices.Equal(got.EventIDs, tc.ids) || got.Usage.Text != "" || got.Usage.OutputTokens != 7 || got.Usage.InputTokens != 31 {
				t.Fatalf("review %+v, error %v", got, err)
			}
			got.EventIDs[0] = "changed"
		})
	}
	after, _ := json.Marshal([]any{req, report})
	if string(before) != string(after) {
		t.Fatal("review mutated the report or evidence")
	}
}

func TestReviewRequiresEvidencePerRole(t *testing.T) {
	ctx := context.Background()
	req := reviewSleep()
	report := reviewReport(t, req)
	for _, tc := range []struct{ role, supported, unsupported string }{
		{"triage", "match_only", "parent_start"},
		{"investigation", "no_prior", "time_only"},
		{"behavior", "no_context", "different_parents"},
		{"forensics", "missing", "complete"},
		{"verification", "neither", "file_then_dns"},
		{"response", "authorization", "network_records"},
	} {
		got, err := Review(ctx, req, report, tc.role, decisionFixture(tc.supported))
		if err != nil || !got.Verified || !slices.Equal(got.EventIDs, []string{req.Events[0].ID}) {
			t.Fatalf("invalid %s review: %v", tc.role, err)
		}
		got, err = Review(ctx, req, report, tc.role, decisionFixture(tc.unsupported))
		if !errors.Is(err, ErrProof) || got.Verified || got.Usage.Text != "" {
			t.Fatalf("unsupported %s accepted", tc.role)
		}
	}
	// Multiple priorities are permissible when each has its own proof.
	req = caseRequest()
	report = reviewReport(t, req)
	for _, tc := range []struct {
		role, decision string
		ids            []string
	}{
		{"triage", "parent_start", []string{"reader", "focus"}},
		{"triage", "dns_query", []string{"focus", "resolve"}},
		{"triage", "different_parents", []string{"reader", "focus", "scheduler", "regular"}},
		{"response", "launch_schedule", []string{"reader", "focus"}},
		{"response", "compare_jobs", []string{"reader", "focus", "scheduler", "regular"}},
		{"response", "file_metadata", []string{"focus", "artifact"}},
	} {
		got, err := Review(ctx, req, report, tc.role, decisionFixture(tc.decision))
		if err != nil || !slices.Equal(got.EventIDs, tc.ids) {
			t.Fatalf("%s gave incorrect citations %v: %v", tc.decision, got.EventIDs, err)
		}
	}
}

type reviewChallenge struct {
	role, decision, rejected string
	edit                     func(*model.Event)
	ids                      []string
}

func (tc reviewChallenge) request() Request {
	req := caseRequest()
	for i := range req.Events {
		tc.edit(&req.Events[i])
	}
	return req
}

func reviewChallenges() []reviewChallenge {
	return []reviewChallenge{
		{"verification", "dns_then_file", "file_then_dns", func(e *model.Event) {
			if e.ID == "resolve" {
				e.TS = "2026-09-10T12:00:04.500Z"
			}
		}, []string{"focus", "resolve", "artifact"}},
		{"verification", "tied", "dns_then_file", func(e *model.Event) {
			if e.ID == "resolve" {
				e.TS = "2026-09-10T12:00:05Z"
			}
		}, []string{"focus", "artifact", "resolve"}},
		{"verification", "dns_only", "file_then_dns", func(e *model.Event) {
			if e.ID == "artifact" {
				e.Proc = "unrelated"
			}
		}, []string{"focus", "resolve"}},
		{"verification", "file_only", "dns_only", func(e *model.Event) {
			if e.ID == "resolve" {
				e.Proc = "unrelated"
			}
		}, []string{"focus", "artifact"}},
		{"investigation", "time_only", "parent_latest", func(e *model.Event) {
			if e.ID == "focus" {
				e.Parent = ""
			}
		}, []string{"reader", "focus"}},
		{"investigation", "parent_earlier", "parent_latest", func(e *model.Event) {
			if e.ID == "reader" {
				e.TS = "2026-09-10T12:00:01.500Z"
			}
		}, []string{"reader", "regular", "focus"}},
		{"behavior", "one_context", "different_parents", func(e *model.Event) {
			if e.ID == "regular" {
				e.Attrs["Image"] = "/lab/other"
			}
		}, []string{"reader", "focus"}},
		{"forensics", "partial", "complete", func(e *model.Event) {
			e.Hash = strings.Repeat("ab", 32)
			if e.ID == "artifact" {
				e.Hash = strings.Repeat("zz", 32)
			}
		}, []string{"reader", "focus", "artifact", "resolve"}},
		{"forensics", "complete", "missing", func(e *model.Event) { e.Hash = strings.Repeat("ab", 32) }, []string{"reader", "focus", "artifact", "resolve"}},
	}
}

func TestReviewChecksOrderLinksAndMetadata(t *testing.T) {
	for _, tc := range reviewChallenges() {
		t.Run(tc.decision, func(t *testing.T) {
			ctx := context.Background()
			req := tc.request()
			report := reviewReport(t, req)
			got, err := Review(ctx, req, report, tc.role, decisionFixture(tc.decision))
			if err != nil || !got.Verified || !slices.Equal(got.EventIDs, tc.ids) {
				t.Fatalf("incorrect result %+v: %v", got, err)
			}
			if _, err := Review(ctx, req, report, tc.role, decisionFixture(tc.rejected)); !errors.Is(err, ErrProof) {
				t.Fatal("unsupported explanation accepted")
			}
		})
	}
}

func TestReviewRejectsTamperingBeforeDisclosure(t *testing.T) {
	ctx := context.Background()
	noCall := mock(func(context.Context, adapters.Request) (adapters.Result, error) {
		t.Fatal("unexpected model invocation")
		return adapters.Result{}, nil
	})
	for _, edit := range []func(*Report){
		func(r *Report) { r.Verified = false },
		func(r *Report) { r.Findings[0].Verified = false },
		func(r *Report) { r.Findings[0].Claim = "unsupported claim" },
		func(r *Report) { r.Findings[0].EventIDs[0] = "regular" },
		func(r *Report) { r.Findings[1] = r.Findings[0] },
		func(r *Report) { r.Findings = r.Findings[:len(r.Findings)-1] },
	} {
		req := caseRequest()
		report := reviewReport(t, req)
		edit(&report)
		if _, err := Review(ctx, req, report, "triage", noCall); !errors.Is(err, ErrProof) {
			t.Fatalf("unverified report: %v", err)
		}
	}
	req := caseRequest()
	report := reviewReport(t, req)
	if _, err := Review(ctx, req, report, "execute", noCall); !errors.Is(err, adapters.ErrRequest) {
		t.Fatal("admitted unrecognized role")
	}
	if _, err := Review(ctx, req, report, "triage", nil); !errors.Is(err, adapters.ErrRequest) {
		t.Fatal("admitted missing generator")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Review(canceled, req, report, "triage", noCall); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	req.Events[0].Workspace = "other"
	if _, err := Review(ctx, req, report, "triage", noCall); !errors.Is(err, ErrScope) {
		t.Fatal("admitted cross-workspace event")
	}
}

func TestReviewRejectsUnexpectedOutputAndStaleResults(t *testing.T) {
	ctx := context.Background()
	req := reviewSleep()
	report := reviewReport(t, req)
	for _, answer := range []string{
		`{"decision":"neither","decision":"neither"}`,
		`{"decision":"neither","event_ids":["made-up"]}`,
		`{"decision":"neither","tool_call":"ignored"}`,
		`{"Decision":"neither"}`, `{"decision":"network_records"}`, `{"decision":"neither"}{}`,
		`null`, strings.Repeat(" ", 130) + `{"decision":"neither"}`,
	} {
		gen := mock(func(context.Context, adapters.Request) (adapters.Result, error) {
			return adapters.Result{Text: answer}, nil
		})
		if got, err := Review(ctx, req, report, "verification", gen); !errors.Is(err, ErrProof) || got.Verified || got.Usage.Text != "" {
			t.Fatal("unexpected provider output accepted")
		}
	}
	gen := mock(func(ctx context.Context, r adapters.Request) (adapters.Result, error) {
		req.Events[0].Hash = strings.Repeat("ab", 32)
		return decisionFixture("missing").Generate(ctx, r)
	})
	if _, err := Review(ctx, req, report, "forensics", gen); !errors.Is(err, ErrProof) {
		t.Fatal("stale coverage accepted")
	}
}

func TestReviewProtocolCancellationAndBudget(t *testing.T) {
	req := reviewSleep()
	req.Question = "Что произошло?"
	report := reviewReport(t, req)
	for _, kind := range []string{"ollama-local", "ollama-cli", "lmstudio"} {
		req.Provider = kind
		gen := mock(func(ctx context.Context, r adapters.Request) (adapters.Result, error) {
			if !r.JSON || (len(r.Schema) > 0) != (kind != "lmstudio") {
				t.Fatal("incorrect schema selection")
			}
			return decisionFixture("match_only").Generate(ctx, r)
		})
		review, err := Review(context.Background(), req, report, "triage", gen)
		if err != nil || !strings.Contains(review.Conclusion, "совпадение") || review.Provider != kind {
			t.Fatalf("incorrect local conclusion: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := mock(func(ctx context.Context, r adapters.Request) (adapters.Result, error) {
		cancel()
		return decisionFixture("match_only").Generate(ctx, r)
	})
	if _, err := Review(ctx, req, report, "triage", canceled); !errors.Is(err, context.Canceled) {
		t.Fatal("late response accepted after cancellation")
	}
	for _, failure := range []error{adapters.ErrUnavailable, context.DeadlineExceeded, nil} {
		calls := 0
		gen := mock(func(ctx context.Context, r adapters.Request) (adapters.Result, error) {
			calls++
			result, _ := decisionFixture("match_only").Generate(ctx, r)
			result.OutputTokens = r.MaxTokens + 1
			return result, failure
		})
		review, err := Review(context.Background(), req, report, "triage", gen)
		want := failure
		if want == nil {
			want = ErrProof
		}
		if calls != 1 || !errors.Is(err, want) || review.Verified || review.Usage.Text != "" {
			t.Fatal("unexpected retry or acceptance after a failure")
		}
	}
}

// The caller owns the temporary cloud-disabled service. No startup, pull,
// CLI calls, process observation or real workspace is involved.
func TestReviewLocalOllama(t *testing.T) {
	if os.Getenv("BLUE_FLEET_TEST_OLLAMA") != "1" {
		t.Skip("requires the isolated local model launcher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	client, err := adapters.New(adapters.Config{Kind: "ollama", BaseURL: adapters.CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(models, func(m adapters.Model) bool { return m.ID == adapters.CLIModel }) {
		t.Fatal("approved local model unavailable")
	}
	for _, tc := range []struct {
		name string
		req  Request
	}{{"sleep", reviewSleep()}, {"linked", caseRequest()}} {
		tc.req.Model = adapters.CLIModel
		report := reviewReport(t, tc.req)
		for _, role := range ReviewRoles() {
			t.Run(tc.name+"/"+role, func(t *testing.T) {
				review, err := Review(ctx, tc.req, report, role, client)
				if err != nil {
					t.Fatal(err)
				}
				if !review.Verified || review.Role != role || len(review.EventIDs) == 0 || !review.Usage.UsageKnown ||
					review.Usage.Text != "" || review.Usage.InputTokens < 1 || review.Usage.OutputTokens < 1 || review.Usage.OutputTokens > 48 {
					t.Fatal("invalid citations, usage, or role")
				}
				t.Logf("verified %d cited events, %d input and %d output tokens", len(review.EventIDs), review.Usage.InputTokens, review.Usage.OutputTokens)
			})
		}
	}
	for _, tc := range reviewChallenges() {
		t.Run("variant/"+tc.role+"/"+tc.decision, func(t *testing.T) {
			req := tc.request()
			req.Model = adapters.CLIModel
			review, err := Review(ctx, req, reviewReport(t, req), tc.role, client)
			if err != nil || !review.Verified || !slices.Equal(review.EventIDs, tc.ids) || !review.Usage.UsageKnown {
				t.Fatalf("unverified classification or invalid citations: %v", err)
			}
		})
	}
}
