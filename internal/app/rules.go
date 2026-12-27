package app

import (
	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

type Evaluation struct {
	Matches  []string                `json:"matches"`
	Traces   map[string]detect.Trace `json:"traces"`
	Digest   string                  `json:"digest"`
	Engine   string                  `json:"engine"`
	Mapping  string                  `json:"mapping"`
	Snapshot string                  `json:"snapshot"`
	At       string                  `json:"at"`
}
type Preview struct {
	BaseRule  string     `json:"base_rule,omitempty"`
	Base      Evaluation `json:"base"`
	Candidate Evaluation `json:"candidate"`
	Removed   []string   `json:"removed"`
	Retained  []string   `json:"retained"`
	Added     []string   `json:"added"`
}
type Test struct {
	ID       string   `json:"id"`
	CaseID   string   `json:"case_id"`
	Rule     string   `json:"rule"`
	Positive []string `json:"positive"`
	Negative []string `json:"negative"`
	Snapshot string   `json:"snapshot"`
}
type Result struct {
	ID         string   `json:"id"`
	Matches    []string `json:"matches"`
	Missed     []string `json:"missed"`
	Unexpected []string `json:"unexpected"`
	Pass       bool     `json:"pass"`
}

func evaluate(r *detect.Rule, events []model.Event) Evaluation {
	ev := Evaluation{[]string{}, map[string]detect.Trace{}, r.Digest, detect.EngineVersion, detect.MappingVersion, hash(encode(events)), now()}
	for _, e := range events {
		tr := r.Eval(e)
		ev.Traces[e.ID] = tr
		if tr.Match {
			ev.Matches = append(ev.Matches, e.ID)
		}
	}
	return ev
}
func recordRule(tx *sql.Tx, w, text string) (*detect.Rule, error) {
	r, err := detect.Parse(text)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec("INSERT OR IGNORE INTO revisions VALUES(?,?,?,?)", w, r.Digest, now(), text)
	return r, err
}
func recordRun(tx *sql.Tx, w string, e Evaluation) error {
	_, err := tx.Exec("INSERT OR IGNORE INTO runs VALUES(?,?,?,?,?)", w, e.Snapshot, e.Digest, e.At, encode(e))
	return err
}
func preview(tx *sql.Tx, w, id, text string) (Preview, []model.Event, error) {
	p := Preview{Removed: []string{}, Retained: []string{}, Added: []string{}}
	c, err := caseByID(tx, w, id)
	if err != nil {
		return p, nil, err
	}
	if c.Superseded {
		return p, nil, supersededCase
	}
	ev, err := evidence(tx, c)
	if err != nil {
		return p, nil, err
	}
	a, err := caseRule(tx, w, c)
	if err != nil {
		return p, nil, err
	}
	if strings.HasPrefix(w, "stream-") || gatewayCase(c) {
		p.BaseRule = a
	}
	base, err := detect.Parse(a)
	if err != nil {
		return p, nil, err
	}
	r, err := recordRule(tx, w, text)
	if err != nil {
		return p, nil, err
	}
	if base.ID != r.ID {
		return p, nil, errors.New("keep the same rule ID when comparing revisions")
	}
	p.Base = evaluate(base, ev)
	p.Candidate = evaluate(r, ev)
	for _, run := range []Evaluation{p.Base, p.Candidate} {
		if err = recordRun(tx, w, run); err != nil {
			return p, nil, err
		}
	}
	for _, e := range ev {
		before, after := p.Base.Traces[e.ID].Match, p.Candidate.Traces[e.ID].Match
		switch {
		case before && after:
			p.Retained = append(p.Retained, e.ID)
		case before:
			p.Removed = append(p.Removed, e.ID)
		case after:
			p.Added = append(p.Added, e.ID)
		}
	}
	return p, ev, nil
}
func check(t Test, run Evaluation) (Result, error) {
	result := Result{t.ID, run.Matches, []string{}, []string{}, false}
	if t.Snapshot != run.Snapshot {
		return result, errors.New("evidence changed, refresh preview")
	}
	if len(t.Positive) == 0 {
		return result, errors.New("choose at least one required positive")
	}
	seen := map[string]bool{}
	for _, id := range slices.Concat(t.Positive, t.Negative) {
		if _, ok := run.Traces[id]; !ok || seen[id] {
			return result, errors.New("expected IDs must be unique and in scope")
		}
		seen[id] = true
	}
	for _, id := range t.Positive {
		if !run.Traces[id].Match {
			result.Missed = append(result.Missed, id)
		}
	}
	for _, id := range t.Negative {
		if run.Traces[id].Match {
			result.Unexpected = append(result.Unexpected, id)
		}
	}
	result.Pass = len(result.Missed)+len(result.Unexpected) == 0
	return result, nil
}
func saveTest(tx *sql.Tx, w string, t Test) (Test, error) {
	p, ev, err := preview(tx, w, t.CaseID, t.Rule)
	if err != nil {
		return t, err
	}
	result, err := check(t, p.Candidate)
	if err != nil {
		return t, err
	}
	if !result.Pass {
		return t, errors.New("expectations disagree with this revision")
	}
	if t.Negative == nil {
		t.Negative = []string{}
	}
	t.ID = ""
	t.ID = hash(encode(t))[:24]
	_, err = tx.Exec("INSERT OR IGNORE INTO tests VALUES(?,?,?,?)", w, t.ID, encode(t), encode(ev))
	return t, err
}
func frozen(tx *sql.Tx, w, id string) (Test, []model.Event, error) {
	var t Test
	var ev []model.Event
	var data, raw string
	if err := tx.QueryRow("SELECT data,events FROM tests WHERE w=? AND id=?", w, id).Scan(&data, &raw); err != nil {
		return t, nil, err
	}
	if err := decode(data, &t); err != nil {
		return t, nil, err
	}
	if err := decode(raw, &ev); err != nil {
		return t, nil, err
	}
	return t, ev, nil
}
func rerun(tx *sql.Tx, w, id, text string) (Result, error) {
	t, ev, err := frozen(tx, w, id)
	if err != nil {
		return Result{}, err
	}
	if text == "" {
		text = t.Rule
	}
	r, err := detect.Parse(text)
	if err != nil {
		return Result{}, err
	}
	return check(t, evaluate(r, ev))
}
func (s *Store) Run(ctx context.Context, w, id, text string) (Result, error) {
	var result Result
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if id == "" {
			if err := tx.QueryRow("SELECT id FROM tests WHERE w=? ORDER BY rowid DESC LIMIT 1", w).Scan(&id); err != nil {
				return err
			}
		}
		var err error
		result, err = rerun(tx, w, id, text)
		return err
	})
	return result, err
}
