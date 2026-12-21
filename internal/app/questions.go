package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"
)

type questionRequest struct {
	CaseID   string `json:"case_id"`
	Version  int    `json:"version"`
	Snapshot string `json:"snapshot"`
	Question string `json:"question"`
}

type questionAnswer struct {
	Question string      `json:"question"`
	Answer   string      `json:"answer"`
	Evidence []string    `json:"evidence"`
	Counter  []string    `json:"counter"`
	Start    string      `json:"start"`
	End      string      `json:"end"`
	Query    string      `json:"query"`
	Snapshot string      `json:"snapshot"`
	Provider string      `json:"provider"`
	Usage    *modelUsage `json:"usage,omitempty"`
}

// A provider selects references only. It receives no raw fields, notes,
// credentials, database handle or action capability. The application owns
// both the verification policy and every sentence displayed to the analyst.
type questionSource struct {
	kind              string
	evidence, counter []string
}
type questionProvider interface {
	selectSource(context.Context, string, []questionSource) (questionSource, error)
}

type localQuestions struct{}

func (localQuestions) selectSource(ctx context.Context, key string, sources []questionSource) (questionSource, error) {
	if err := ctx.Err(); err != nil {
		return questionSource{}, err
	}
	var fallback questionSource
	for _, source := range sources {
		switch source.kind {
		case "Correlation":
			if key == "lineage" {
				return source, nil
			}
			if key == "contrast" {
				fallback = source
			}
		case "Alternative":
			if key == "contrast" {
				return source, nil
			}
		case "Uncertainty":
			if key == "gap" || key == "next" {
				return source, nil
			}
		}
	}
	if fallback.kind != "" {
		return fallback, nil
	}
	return questionSource{}, missingProof
}

var invalidQuestion = errors.New("choose lineage, contrast, gap or next for the current case")
var providerUnavailable = errors.New("local answers unavailable, review the case evidence directly")

func parseQuestion(raw []byte) (questionRequest, error) {
	var q questionRequest
	if len(raw) > 2048 || !utf8.Valid(raw) || !json.Valid(raw) {
		return q, invalidQuestion
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return q, invalidQuestion
	}
	fields := map[string]any{"case_id": &q.CaseID, "version": &q.Version, "snapshot": &q.Snapshot, "question": &q.Question}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return q, invalidQuestion
		}
		delete(fields, name)
	}
	if len(fields) != 0 || q.CaseID == "" || q.Version < 1 || len(q.Snapshot) != 64 {
		return q, invalidQuestion
	}
	switch q.Question {
	case "lineage", "contrast", "gap", "next":
		return q, nil
	}
	return q, invalidQuestion
}

func questions(tx *sql.Tx, w string, r *http.Request) (any, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2049))
	if err != nil {
		return nil, invalidQuestion
	}
	q, err := parseQuestion(raw)
	if err != nil {
		return nil, err
	}
	b, err := questionBrief(r.Context(), tx, w, q)
	if err != nil {
		return nil, err
	}
	return answerQuestion(r.Context(), q.Question, b, localQuestions{})
}

func questionBrief(ctx context.Context, tx *sql.Tx, w string, q questionRequest) (localBrief, error) {
	c, err := scopedCase(ctx, tx, w, q.CaseID)
	if err != nil {
		return localBrief{}, err
	}
	if c.Workspace != w || c.ID != q.CaseID || c.Version != q.Version {
		return localBrief{}, stale
	}
	if len(c.EventIDs) > 2000 {
		return localBrief{}, errors.New("local review is limited to 2000 case events")
	}
	events, err := evidence(tx, c)
	if err != nil {
		return localBrief{}, err
	}
	brief, err := briefFor(c, events)
	if err != nil {
		return localBrief{}, err
	}
	if brief.Snapshot != q.Snapshot {
		return localBrief{}, stale
	}
	return brief, nil
}

func answerQuestion(parent context.Context, key string, b localBrief, provider questionProvider) (questionAnswer, error) {
	var empty questionAnswer
	if err := parent.Err(); err != nil {
		return empty, err
	}
	if provider == nil {
		return empty, providerUnavailable
	}
	sources := make([]questionSource, 0, len(b.Findings))
	for _, f := range b.Findings {
		sources = append(sources, questionSource{f.Kind, slices.Clone(f.Evidence), slices.Clone(f.Counter)})
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	selected, err := provider.selectSource(ctx, key, sources)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		return empty, providerUnavailable
	}

	// Reject even real in-scope IDs when they support a different question.
	expected := "Correlation"
	switch key {
	case "lineage":
	case "contrast":
		if b.Checks["contrast"] {
			expected = "Alternative"
		}
	case "gap", "next":
		expected = "Uncertainty"
	default:
		return empty, invalidQuestion
	}
	for _, f := range b.Findings {
		if f.Kind != expected {
			continue
		}
		if selected.kind != expected || len(f.Evidence) == 0 || !slices.Equal(f.Evidence, selected.evidence) || !slices.Equal(f.Counter, selected.counter) {
			return empty, missingProof
		}
		answer := f.Claim
		switch {
		case key == "lineage" && !b.Checks["parent"]:
			answer = "The matched process has no unique earlier parent start in this case. Its parent remains uncertain."
		case key == "contrast" && !b.Checks["contrast"]:
			answer = "This review could not resolve two launches of the same image under distinct parent instances. Routine use remains uncertain."
		case key == "next":
			answer = b.Next
		}
		return questionAnswer{Question: key, Answer: answer, Evidence: f.Evidence, Counter: f.Counter,
			Start: f.Start, End: f.End, Query: f.Query, Snapshot: b.Snapshot, Provider: "deterministic-local"}, nil
	}
	return empty, missingProof
}
