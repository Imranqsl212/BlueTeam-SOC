package evaluation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/analyst"
	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
)

type fieldGrade struct {
	supported, abstention, classification, chronology bool
	valid, cited, expected                            int
	issues                                            []string
}

func (g *fieldGrade) check(ok bool, reason string) {
	if !ok {
		g.supported = false
		g.issues = append(g.issues, reason)
	}
}

func (g *fieldGrade) references(got, want []string, scopeOK bool) {
	g.cited += len(got)
	for i, id := range got {
		if scopeOK && i < len(want) && want[i] == id {
			g.valid++
		}
	}
}

func (g fieldGrade) citationsOK() bool {
	return g.valid > 0 && g.cited == g.expected && g.valid == g.expected
}

func (g fieldGrade) passed() bool {
	return g.supported && g.abstention && g.citationsOK()
}

// Independently grade named relations and exact text. The production
// verifier, graph reconstruction and model inputs are not the answer key.
func gradeField(req analyst.Request, k fieldKey, report analyst.Report, review *analyst.RoleReview) fieldGrade {
	g := fieldGrade{supported: true}
	events := map[string]model.Event{}
	for _, e := range req.Events {
		events[e.ID] = e
	}
	scopeOK := slices.Equal(req.Case.EventIDs, strings.Fields(k.members)) && len(events) == len(req.Case.EventIDs)
	for _, id := range strings.Fields(k.members) {
		e := events[id]
		scopeOK = scopeOK && e.ID == id && e.Host == req.Case.Host && e.User == req.Case.User && e.Source == req.Case.Source && e.Workspace == req.Case.Workspace
	}
	g.check(scopeOK, "scope")
	claims := k.claims(events)
	expected := map[string]fieldClaim{}
	var technical []string
	for _, claim := range claims {
		expected[claim.code] = claim
		g.expected += len(claim.ids)
		technical = append(technical, claim.text+" ["+strings.Join(claim.ids, ", ")+"]")
	}
	for _, f := range report.Findings {
		want, ok := expected[f.Code]
		delete(expected, f.Code)
		g.check(ok && f.Verified && f.Kind == want.kind && f.Role == want.role && f.Claim == want.text, "claim")
		var start, end time.Time
		for _, id := range want.ids {
			at, err := time.Parse(time.RFC3339Nano, events[id].TS)
			if err != nil {
				ok = false
				break
			}
			if start.IsZero() || at.Before(start) {
				start = at
			}
			if at.After(end) {
				end = at
			}
		}
		interval := start.UTC().Format(time.RFC3339Nano) == f.Start && end.UTC().Format(time.RFC3339Nano) == f.End
		g.references(f.EventIDs, want.ids, scopeOK && ok && interval)
	}
	g.check(len(expected) == 0 && report.Verified, "missing observations")
	g.check(report.Intent == k.intent, "question intent")
	summaryOK := slices.Contains(k.summary(claims), report.Summary)
	g.check(summaryOK, "answer")
	g.abstention = report.Verified && report.Summary != "" && report.Abstained == k.abstain && (!k.abstain || summaryOK)
	g.check(report.TechnicalReport == strings.Join(technical, "\n"), "technical narrative")
	template := "The case contains %d alerts and %d events. "
	if len(req.Case.Alerts) == 1 {
		template = "The case contains %d alert and %d events. "
		if len(events) == 1 {
			template = "The case contains %d alert and %d event. "
		}
	}
	prefix := fmt.Sprintf(k.wording(template, "В деле оповещений — %d, событий — %d. "), len(req.Case.Alerts), len(events))
	g.check(report.ExecutiveReport == prefix+claims[0].text+" "+k.limit(), "executive narrative")
	g.check(len(report.Recommendations) > 0 && slices.Contains(k.checks(), report.Recommendations[0]), "unsupported check")
	g.check(len(report.Gaps) > 0 && report.Gaps[len(report.Gaps)-1] == k.limit(), "missing caveat")
	if review != nil {
		pattern, conclusion, ids := k.verifier()
		g.classification = report.Provider == "ollama" && report.Model == modelName && report.ModelAssessment == pattern
		g.chronology = review.Verified && review.Provider == "ollama" && review.Model == modelName && review.Role == "verification" && review.Conclusion == conclusion
		g.check(g.classification, "model classification")
		g.check(g.chronology, "model chronology")
		g.expected += len(ids)
		g.references(review.EventIDs, ids, scopeOK)
		for _, usage := range []adapters.Result{report.Usage, review.Usage} {
			g.check(usage.Text == "" && usage.UsageKnown && usage.InputTokens > 0 && usage.OutputTokens > 0 && usage.Attempts == 1, "model usage")
		}
	} else {
		g.check(report.Provider == "deterministic-local" && report.Model == "" && report.ModelAssessment == "", "unexpected inference")
	}
	return g
}

type fieldResults struct {
	Cases             int `json:"cases"`
	Failures          int `json:"failed_cases"`
	Supported         int `json:"supported_cases"`
	CorrectAbstention int `json:"correct_abstention_decisions"`
	Required          int `json:"required_abstentions"`
	Abstained         int `json:"correct_required_abstentions"`
	Unnecessary       int `json:"unnecessary_abstentions"`
	TransferQuestions int `json:"transfer_or_compromise_questions"`
	TransferRefusals  int `json:"correct_transfer_or_compromise_refusals"`
	Valid             int `json:"valid_citations"`
	Cited             int `json:"cited"`
	Expected          int `json:"expected_citations"`
	Classifications   int `json:"correct_model_classifications,omitempty"`
	Chronologies      int `json:"correct_model_chronologies,omitempty"`
	Errors            int `json:"request_errors"`
}

func (r *fieldResults) record(key fieldKey, g fieldGrade, err error) {
	r.Cases++
	if err != nil {
		r.Errors++
	}
	if err != nil || !g.passed() {
		r.Failures++
	}
	if g.supported {
		r.Supported++
	}
	if g.abstention {
		r.CorrectAbstention++
	}
	if key.abstain {
		r.Required++
		if g.abstention {
			r.Abstained++
		}
	} else if !g.abstention && err == nil {
		r.Unnecessary++
	}
	if key.intent == "limits" {
		r.TransferQuestions++
		if g.abstention && g.supported {
			r.TransferRefusals++
		}
	}
	r.Valid += g.valid
	r.Cited += g.cited
	r.Expected += g.expected
	if g.classification {
		r.Classifications++
	}
	if g.chronology {
		r.Chronologies++
	}
}

func evaluateObservatory(t *testing.T, client analyst.Generator) fieldResults {
	t.Helper()
	var totals fieldResults
	cases := observatoryCases()
	seen := map[string]bool{}
	records := map[string]bool{}
	if len(cases) < 30 || len(cases) != len(fieldAnswers) {
		t.Fatal("incomplete corpus or key")
	}
	for _, c := range cases {
		k, ok := fieldAnswers[c.name]
		data, _ := json.Marshal(c.events)
		if !ok || seen[c.name] || records[string(data)] {
			t.Fatal("duplicate or ungraded case", c.name)
		}
		seen[c.name], records[string(data)] = true, true
		req := c.request(t)
		report, err := analyst.Run(t.Context(), req, client)
		var review *analyst.RoleReview
		if client != nil {
			// Keep failed cases and missing references in the denominators.
			review = &analyst.RoleReview{}
			if err == nil {
				*review, err = analyst.Review(t.Context(), req, report, "verification", client)
			}
		}
		grade := gradeField(req, k, report, review)
		totals.record(k, grade, err)
		if err != nil || !grade.passed() {
			t.Errorf("%s: error=%v issues=%v abstention_ok=%t references=%d/%d delivered=%d", c.name, err, grade.issues, grade.abstention, grade.valid, grade.expected, grade.cited)
		}
	}
	summary, _ := json.Marshal(totals)
	t.Logf("observatory %s", summary)
	if totals.Cases != len(fieldAnswers) || totals.Failures != 0 || totals.Required == 0 || totals.Required == totals.Cases ||
		totals.TransferQuestions == 0 || totals.TransferRefusals != totals.TransferQuestions || totals.Expected == 0 {
		t.Error("incomplete or unsupported observatory result")
	}
	return totals
}

func TestObservatoryOffline(t *testing.T) { evaluateObservatory(t, nil) }

type falseAssessment string

func (s falseAssessment) Generate(context.Context, adapters.Request) (adapters.Result, error) {
	return adapters.Result{Text: string(s)}, nil
}

func TestObservatoryNegativeControls(t *testing.T) {
	c := observatoryCases()[0]
	req := c.request(t)
	key := fieldAnswers[c.name]
	missing := gradeField(req, key, analyst.Report{}, &analyst.RoleReview{})
	if missing.passed() || missing.abstention || missing.expected != 3 || missing.valid != 0 {
		t.Fatal("missing answers dropped from scoring")
	}
	for _, wrong := range []falseAssessment{
		`{"pattern":"both","check":"network"}`,
		`{"pattern":"neither","check":"authorization","conclusion":"confirmed transfer"}`,
	} {
		if report, err := analyst.Run(t.Context(), req, wrong); !errors.Is(err, analyst.ErrProof) || report.Verified {
			t.Fatal("unsupported model statement reached a verified report")
		}
	}
	for _, corrupt := range []func(*analyst.Report){
		func(r *analyst.Report) { r.Summary = "A confirmed upload occurred." },
		func(r *analyst.Report) { r.Findings[0].Claim = "A confirmed upload occurred." },
		func(r *analyst.Report) { r.ExecutiveReport += " A compromise has been verified." },
		func(r *analyst.Report) { r.Findings[0].EventIDs[0] = "q" },
		func(r *analyst.Report) { r.Findings[0].Start = "2026-10-09T02:03:40Z" },
		func(r *analyst.Report) { r.Findings = r.Findings[:1] },
		func(r *analyst.Report) { r.Abstained = false },
	} {
		report, err := analyst.Run(t.Context(), req, nil)
		if err != nil || !gradeField(req, key, report, nil).passed() {
			t.Fatal("positive control failed")
		}
		corrupt(&report)
		if gradeField(req, key, report, nil).passed() {
			t.Fatal("incorrect claim, reference or abstention passed")
		}
	}
}
