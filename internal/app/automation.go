package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"bluesoc/internal/model"
)

const (
	triageCaseLimit  = 10
	triageEventLimit = 2000
)

type automationState struct {
	Mode string       `json:"mode"`
	Last *triageBatch `json:"last"`
}
type triageBatch struct {
	At        string         `json:"at"`
	Changed   int            `json:"changed"`
	Processed int            `json:"processed"`
	Truncated int            `json:"truncated"`
	Failed    int            `json:"failed"`
	Stale     int            `json:"stale"`
	Results   []triageResult `json:"results"`
}
type triageResult struct {
	CaseID      string       `json:"case_id"`
	Version     int          `json:"version"`
	Evidence    []string     `json:"evidence"`
	Claim       string       `json:"claim"`
	Uncertainty string       `json:"uncertainty"`
	Next        string       `json:"next"`
	Draft       *triageDraft `json:"draft"`
}
type triageDraft struct {
	Condition string     `json:"condition"`
	Action    string     `json:"action"`
	Plan      []playNode `json:"plan"`
}
type storedTriage struct {
	triageBatch
	Snapshots []string `json:"snapshots"`
}

var badMode = errors.New("choose copilot, investigate or supervised and an optional review flag")

func modeFor(tx *sql.Tx, w string) (string, error) {
	var raw, mode string
	err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@mode' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
	if err == sql.ErrNoRows {
		return "copilot", nil
	}
	if err != nil {
		return "", err
	}
	if json.Unmarshal([]byte(raw), &mode) != nil || (mode != "investigate" && mode != "supervised") {
		return "", badMode
	}
	return mode, nil
}

// Require one explicit mode. Duplicate or case-aliased keys could otherwise
// turn a request to disable automatic reviews into an opt-in.
func readMode(r *http.Request) (string, bool, error) {
	limited := &io.LimitedReader{R: r.Body, N: 1025}
	d := json.NewDecoder(limited)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return "", false, badMode
	}
	var mode *string
	var review *bool
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return "", false, badMode
		}
		switch key {
		case "mode":
			if mode != nil || d.Decode(&mode) != nil || mode == nil {
				return "", false, badMode
			}
		case "review":
			if review != nil || d.Decode(&review) != nil || review == nil {
				return "", false, badMode
			}
		default:
			return "", false, badMode
		}
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF || limited.N == 0 || mode == nil {
		return "", false, badMode
	}
	run := review != nil && *review
	if *mode == "investigate" || *mode == "supervised" || (*mode == "copilot" && !run) {
		return *mode, run, nil
	}
	return "", false, badMode
}

func automation(tx *sql.Tx, w string, r *http.Request) (any, error) {
	if r.Method == http.MethodGet {
		mode, err := modeFor(tx, w)
		if err != nil {
			return nil, err
		}
		return currentTriage(r.Context(), tx, w, mode)
	}
	mode, review, err := readMode(r)
	if err != nil {
		return nil, err
	}
	previous, err := modeFor(tx, w)
	if err != nil || previous != mode || mode == "copilot" {
		if _, err = tx.Exec("DELETE FROM history WHERE w=? AND case_id IN ('@mode','@triage')", w); err != nil {
			return nil, err
		}
		if mode == "copilot" {
			return automationState{Mode: mode}, nil
		}
		if _, err = tx.Exec("INSERT INTO history VALUES(?,'@mode',?,?)", w, now(), encode(mode)); err != nil {
			return nil, err
		}
	}
	if !review {
		return currentTriage(r.Context(), tx, w, mode)
	}

	// Malformed records still count toward the review budget and fail closed.
	const current = ` FROM incidents WHERE w=? AND CASE WHEN json_valid(data) THEN json_extract(data,'$.superseded') END IS NOT 1`
	var total int
	if err = tx.QueryRow("SELECT count(*)"+current, w).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := tx.Query("SELECT id,version"+current+`
	ORDER BY CASE WHEN json_valid(data) THEN json_extract(data,'$.start') END DESC,id LIMIT ?`, w, triageCaseLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []model.Case
	for rows.Next() {
		var c model.Case
		if err = rows.Scan(&c.ID, &c.Version); err != nil {
			return nil, err
		}
		refs = append(refs, c)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return saveTriage(r.Context(), tx, w, mode, total, refs)
}

// The savepoint covers only the derived batch. A failed journal write must
// preserve the previous review and allow normal correlation to commit.
func runAutomation(tx *sql.Tx, w string, changed []model.Case) error {
	if len(changed) == 0 {
		return nil
	}
	mode, err := modeFor(tx, w)
	if err != nil {
		log.Print("Local review skipped because the workspace mode could not be read")
		return nil
	}
	if mode == "copilot" {
		return nil
	}
	if _, err = tx.Exec("SAVEPOINT local_triage"); err != nil {
		log.Print("Could not start local review")
		return nil
	}
	// Correlation supplies changed cases in ascending event time.
	selected := changed[max(0, len(changed)-triageCaseLimit):]
	if _, err = saveTriage(context.Background(), tx, w, mode, len(changed), selected); err == nil {
		err = automaticReports(tx, w, selected)
	}
	if err != nil {
		log.Print("Local review could not save the latest batch")
		if _, err = tx.Exec("ROLLBACK TO local_triage"); err != nil {
			return err
		}
	}
	_, err = tx.Exec("RELEASE local_triage")
	return err
}

func saveTriage(ctx context.Context, tx *sql.Tx, w, mode string, total int, refs []model.Case) (automationState, error) {
	b := storedTriage{triageBatch: triageBatch{At: now(), Changed: total, Truncated: total - len(refs), Results: []triageResult{}}}
	remaining := triageEventLimit
	for _, ref := range refs {
		item, snapshot, err := reviewCase(ctx, tx, w, mode, ref.ID, ref.Version, &remaining)
		switch err {
		case nil:
			b.Results = append(b.Results, item)
			b.Snapshots = append(b.Snapshots, snapshot)
			b.Processed++
		case overTriageLimit:
			b.Truncated++
		default:
			b.Failed++
		}
	}
	if _, err := tx.Exec("DELETE FROM history WHERE w=? AND case_id='@triage'", w); err != nil {
		return automationState{}, err
	}
	_, err := tx.Exec("INSERT INTO history VALUES(?,'@triage',?,?)", w, b.At, encode(b))
	return automationState{Mode: mode, Last: &b.triageBatch}, err
}

var overTriageLimit = errors.New("case exceeds remaining review budget")

// Load evidence only after checking workspace, version and remaining budget.
// A partial case cannot support a finding.
func reviewCase(ctx context.Context, tx *sql.Tx, w, mode, id string, version int, remaining *int) (triageResult, string, error) {
	var raw string
	var c model.Case
	var item triageResult
	if sessionFor(ctx).db != nil {
		// In Team only the shared store knows the current revision.
		// currentTriage verifies the revision and fingerprint before reuse.
		current, err := scopedCase(ctx, tx, w, id)
		if err != nil {
			return item, "", err
		}
		if current.ID != id || current.Workspace != w {
			return item, "", missingProof
		}
		c, raw = current, encode(current)
	} else {
		if err := tx.QueryRow("SELECT data FROM incidents WHERE w=? AND id=? AND version=?", w, id, version).Scan(&raw); err != nil {
			return item, "", err
		}
		if decode(raw, &c) != nil || c.ID != id || c.Version != version || c.Workspace != w {
			return item, "", missingProof
		}
	}
	if len(c.EventIDs) > *remaining {
		return item, "", overTriageLimit
	}
	*remaining -= len(c.EventIDs)
	ev, err := evidence(tx, c)
	if err != nil {
		return item, "", err
	}
	b, err := briefFor(c, ev)
	if err != nil {
		return item, "", err
	}
	focus := b.Findings[0]
	item = triageResult{CaseID: c.ID, Version: c.Version, Evidence: focus.Evidence, Claim: focus.Claim, Uncertainty: b.Findings[len(b.Findings)-1].Claim, Next: b.Next}
	if mode == "supervised" {
		d := &triageDraft{Condition: "alert", Action: "process_review"}
		if b.Linked {
			d.Condition, d.Action = "linked", "network_review"
		}
		d.Plan = []playNode{"trigger", playNode("condition:" + d.Condition), "enrichment:focus", playNode("draft:" + d.Action), "approval", "simulation"}
		if _, err = compilePlaybook(d.Plan, d.Condition, d.Action, b); err != nil {
			return item, "", err
		}
		item.Draft = d
	}
	return item, hash(raw + b.Snapshot), nil
}

func currentTriage(ctx context.Context, tx *sql.Tx, w, mode string) (automationState, error) {
	state := automationState{Mode: mode}
	if mode == "copilot" {
		return state, nil
	}
	var raw string
	err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@triage' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
	if err == sql.ErrNoRows {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	var stored storedTriage
	if json.Unmarshal([]byte(raw), &stored) != nil || len(stored.Results) > triageCaseLimit || len(stored.Results) != len(stored.Snapshots) || stored.Processed != len(stored.Results) {
		return state, errors.New("invalid review batch, review current cases again")
	}
	b := stored.triageBatch
	b.Results = []triageResult{}
	b.Stale = 0
	remaining := triageEventLimit
	for i, ref := range stored.Results {
		item, snapshot, err := reviewCase(ctx, tx, w, mode, ref.CaseID, ref.Version, &remaining)
		if err != nil || snapshot != stored.Snapshots[i] || encode(item) != encode(ref) {
			b.Stale++
			continue
		}
		b.Results = append(b.Results, item)
	}
	state.Last = &b
	return state, nil
}
