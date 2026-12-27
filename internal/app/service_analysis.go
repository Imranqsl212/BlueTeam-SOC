package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"bluesoc/internal/localmodel"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// EnableServiceSelector offers only case focus selection. Do not initialize
// general analyst tools, the provider registry or a prompt interface here.
func (s *Store) EnableServiceSelector(endpoint, model, workspace string) error {
	if !slices.Contains(s.services.Workspaces, workspace) || s.model != nil {
		return errors.New("choose one configured service workspace for local selection")
	}
	c, err := localmodel.New(endpoint, model)
	if err != nil {
		return err
	}
	s.model = &inference{scope: workspace, model: model, client: c, slot: make(chan struct{}, 1), serviceOnly: true}
	return nil
}

// A claim is a projection over this case's retained evidence only. Its count
// may be a request count even when both observations are cited. There is no
// prompt, model prose, note, raw log line or executable action in this DTO.
type analysisFact struct {
	Kind     string   `json:"kind"`
	Count    int      `json:"count"`
	EventIDs []string `json:"event_ids"`
}

type serviceAnalysis struct {
	Workspace string         `json:"workspace"`
	Service   string         `json:"service"`
	CaseID    string         `json:"case_id"`
	Version   int            `json:"version"`
	Snapshot  string         `json:"snapshot"`
	Provider  string         `json:"provider"`
	Model     string         `json:"model,omitempty"`
	Rule      string         `json:"rule"`
	Status    string         `json:"status"`
	Training  bool           `json:"training"`
	Facts     []analysisFact `json:"facts"`
	Unknowns  []string       `json:"unknowns"`
	Next      string         `json:"next"`
	Focus     string         `json:"focus,omitempty"`
	Question  string         `json:"question,omitempty"`
	Usage     *modelUsage    `json:"usage,omitempty"`
	API       *apiReview     `json:"api,omitempty"`
}

func analysisFacts(issue serviceIncident, rows []model.Event, requests []serviceinput.Request) ([]analysisFact, error) {
	c := issue.Case
	if c == nil || len(c.Alerts) != 1 || len(rows) == 0 || len(rows) > signalEvidence || len(rows) != len(c.EventIDs) ||
		c.Source != serviceid.Source || c.Host != issue.Service || c.Alerts[0].RuleID != issue.Rule ||
		!slices.Contains(c.EventIDs, c.Alerts[0].EventID) || !slices.Equal(c.EventIDs, c.Alerts[0].EvidenceIDs) {
		return nil, errServiceMode
	}
	facts := []analysisFact{{"records", len(rows), slices.Clone(c.EventIDs)}, {"trigger", 1, []string{c.Alerts[0].EventID}}}
	counts := map[string]*analysisFact{}
	add := func(kind string, ids ...string) {
		x := counts[kind]
		if x == nil {
			x = &analysisFact{Kind: kind}
			counts[kind] = x
		}
		x.Count++
		for _, id := range ids {
			if id != "" {
				x.EventIDs = append(x.EventIDs, id)
			}
		}
	}
	for i, e := range rows {
		if e.Workspace != c.Workspace || e.Source != serviceid.Source || e.Host != issue.Service || e.ID != c.EventIDs[i] || trainingEvent(e) != issue.Example {
			return nil, errServiceMode
		}
		if e.Kind == "deploy" {
			add("deployments", e.ID)
		}
		if e.Kind == "http_request" && e.Attrs["reader"] == "app/1" && e.Attrs["route"] == issue.Route && e.Attrs["auth"] == "success" {
			add("successful_sign_ins", e.ID)
		}
	}
	for _, q := range requests {
		if q.Confidence != "paired" {
			add("unlinked", q.ProxyID, q.AppID)
		}
		if !q.Counted {
			continue
		}
		if q.Route == issue.Route {
			if q.Confidence == "paired" && q.Auth == "denied" && (q.Status == 401 || q.Status == 403) {
				add("paired_denials", q.ProxyID, q.AppID)
			}
			if q.Status >= 500 {
				add("server_errors", q.ProxyID, q.AppID)
			}
		}
		if q.Route == "/api/orders" && q.Status >= 200 && q.Status < 300 {
			add("successful_orders", q.ProxyID, q.AppID)
		}
	}
	for _, key := range []string{"paired_denials", "server_errors", "successful_sign_ins", "successful_orders", "deployments", "unlinked"} {
		if f := counts[key]; f != nil {
			facts = append(facts, *f)
		}
	}
	return facts, nil
}

func (s *Store) serviceBrief(ctx context.Context, tx *sql.Tx, w, sid, id string) (serviceAnalysis, error) {
	var out serviceAnalysis
	if !serviceid.Workspace(w) || !oneCase(id) {
		return out, sql.ErrNoRows
	}
	issue, err := serviceIssue(ctx, tx, w, sid, id)
	if err != nil {
		return out, err
	}
	c := issue.Case
	if _, ok := servicesignals.Definition(issue.Rule); !ok || c == nil || c.Workspace != w || c.ID != id || issue.ID != id {
		return out, errServiceMode
	}
	rows, err := evidence(tx, *c)
	if err != nil {
		return out, err
	}
	requests := serviceinput.Correlate(rows)
	facts, err := analysisFacts(issue, rows, requests)
	if err != nil {
		return out, err
	}
	_, role := serviceActor(ctx)
	out = serviceAnalysis{Workspace: w, Service: sid, CaseID: id, Version: c.Version, Model: s.serviceModelName(w, role),
		Rule: issue.Rule, Status: issue.Status, Training: issue.Example, Facts: facts, Provider: "built-in", Next: issue.Rule,
		Unknowns: []string{"cause", "impact"}}
	if issue.Rule == servicesignals.APIErrors {
		out.API, err = reviewAPI(ctx, tx, issue, rows, requests)
		if err != nil {
			return serviceAnalysis{}, err
		}
	}
	if issue.Rule != servicesignals.APIErrors && issue.Rule != servicesignals.Lost {
		out.Unknowns = append(out.Unknowns, "intent")
	}
	if issue.Truncated || issue.Confidence == "limited" || out.has("unlinked") || out.API != nil && out.API.Partial {
		out.Unknowns = append(out.Unknowns, "partial")
	}
	if issue.Status != "open" || c.Superseded {
		out.Next = "review_history"
		out.Unknowns = append(out.Unknowns, "changed")
	}
	if issue.Example {
		out.Unknowns = append(out.Unknowns, "example")
	}
	if out.has("deployments") {
		out.Unknowns = append(out.Unknowns, "deployment_cause")
	}
	// Include the actual frozen rows in the seal. Even a same-ID replacement
	// must not inherit a previous question, analysis or model selection.
	out.Snapshot = hash(encode([]any{"service-analysis-v1", out, rows}))
	return out, nil
}

func (a serviceAnalysis) has(kind string) bool {
	return slices.ContainsFunc(a.Facts, func(f analysisFact) bool { return f.Kind == kind })
}

func (s *Store) analysisAPI(r *http.Request, w, sid, id string) (any, error) {
	if r.URL.RawQuery != "" || !serviceid.Workspace(w) || !oneCase(id) {
		return nil, team.ErrInvalid
	}
	if r.Method == http.MethodPost {
		return s.askServiceModel(r, w, sid, id)
	}
	var result serviceAnalysis
	err := s.transaction(r.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = s.serviceBrief(r.Context(), tx, w, sid, id)
		return err
	})
	return result, err
}

// The local model sees only these pre-existing category names. It cannot
// author a fact, invent a citation or select an operation.
func (a serviceAnalysis) categories() []string {
	kinds := []string{"Correlation"}
	if a.has("deployments") || a.has("successful_orders") || a.has("successful_sign_ins") {
		kinds = append(kinds, "Alternative")
	}
	return append(kinds, "Uncertainty")
}

func (s *Store) askServiceModel(r *http.Request, w, sid, id string) (any, error) {
	_, role := serviceActor(r.Context())
	if s.serviceModelName(w, role) == "" {
		return nil, team.ErrDenied
	}
	var version int
	var snapshot, question string
	if err := adminBody(r, map[string]any{"version": &version, "snapshot": &snapshot, "question": &question}); err != nil ||
		version < 1 || len(snapshot) != 64 || !slices.Contains([]string{"lineage", "contrast", "gap", "next"}, question) {
		return nil, team.ErrInvalid
	}
	read := func(ctx context.Context, tx *sql.Tx) (serviceAnalysis, error) {
		a, err := s.serviceBrief(ctx, tx, w, sid, id)
		if err != nil {
			return serviceAnalysis{}, err
		}
		if a.Version != version || a.Snapshot != snapshot {
			return serviceAnalysis{}, stale
		}
		return a, nil
	}
	prepare := func(ctx context.Context, tx *sql.Tx) ([]string, error) {
		a, err := read(ctx, tx)
		if err != nil {
			return nil, err
		}
		return a.categories(), nil
	}
	finish := func(ctx context.Context, tx *sql.Tx, index int, usage *modelUsage) (any, error) {
		a, err := read(ctx, tx)
		if err != nil {
			return nil, err
		}
		kinds := a.categories()
		expected := "Correlation"
		if question == "gap" || question == "next" {
			expected = "Uncertainty"
		}
		if question == "contrast" && slices.Contains(kinds, "Alternative") {
			expected = "Alternative"
		}
		if index < 0 || index >= len(kinds) || kinds[index] != expected {
			return nil, providerUnavailable
		}
		a.Focus = map[string]string{"Correlation": "evidence", "Alternative": "alternative", "Uncertainty": "limits"}[expected]
		a.Question, a.Provider, a.Usage = question, "ollama-local", usage
		return a, nil
	}
	return s.selectLocalFinding(r, w, question, prepare, finish)
}
