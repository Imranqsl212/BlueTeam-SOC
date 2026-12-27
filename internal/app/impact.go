package app

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/team"
)

const (
	impactKeep          = 16
	impactTTL           = 30 * time.Minute
	impactTests         = 128
	impactEvidenceBytes = 32 << 20
	impactTestDetails   = 4 << 20
)

var (
	impactBusy    = errors.New("another rule comparison is running")
	impactBlocked = errors.New("review required examples, exclusions and coverage before activation")
	impactStale   = errors.New("the rule, expectations, evidence or access changed; check impact again")
)

type impactRequest struct {
	CaseID   string   `json:"case_id"`
	Scope    string   `json:"scope"`
	TestID   string   `json:"test_id,omitempty"`
	Rule     string   `json:"rule"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Positive []string `json:"positive,omitempty"`
	Negative []string `json:"negative,omitempty"`
}

type impactSummary struct {
	ID           string `json:"id"`
	Workspace    string `json:"workspace"`
	CaseID       string `json:"case_id"`
	Service      string `json:"service,omitempty"`
	Environment  string `json:"environment,omitempty"`
	Training     bool   `json:"training,omitempty"`
	Scope        string `json:"scope"`
	Author       string `json:"author"`
	Role         string `json:"role"`
	Checked      string `json:"checked_at"`
	Expires      string `json:"expires_at"`
	Status       string `json:"status"`
	Action       string `json:"action"`
	Stage        string `json:"stage"`
	Coverage     string `json:"coverage,omitempty"`
	NeedsRecheck bool   `json:"needs_recheck,omitempty"`
	Reviewer     string `json:"reviewer,omitempty"`
	Decided      string `json:"decided_at,omitempty"`
	Through      int64  `json:"through,omitempty"`
	Destination  string `json:"destination,omitempty"`
}

type impactCheck struct {
	impactSummary
	Input        impactRequest     `json:"input"`
	RuleID       string            `json:"rule_id"`
	Active       string            `json:"active_rule"`
	Version      string            `json:"active_version"`
	HighWater    int64             `json:"high_water"`
	CaseVersion  int               `json:"case_version"`
	TestDigest   string            `json:"expectations_digest"`
	Positive     []string          `json:"positive"`
	Negative     []string          `json:"negative"`
	RequiredHere bool              `json:"required_here"`
	Tests        []impactTest      `json:"tests"`
	Report       ruleimpact.Report `json:"report"`
	Token        string            `json:"confirmation"`
}

// Keep authorization epochs server-side. No credentials, original rows,
// request bodies or client-supplied query fragments enter the report.
type impactRecord struct {
	Check   impactCheck `json:"check"`
	Epoch   string      `json:"epoch"`
	Binding string      `json:"binding"`
}

type impactPlan struct {
	record      impactRecord
	evidence    []model.Event
	tests       []Test
	limitations []string
	ceiling     int64
	source      string
}

func (p *impactPlan) limit(code string) {
	if !slices.Contains(p.limitations, code) {
		p.limitations = append(p.limitations, code)
	}
}

func (s *Store) impactAPI(r *http.Request, w, path string) (any, error) {
	actor, role := serviceActor(r.Context())
	if role == "viewer" || r.URL.RawQuery != "" {
		return nil, team.ErrDenied
	}
	parts := strings.Split(path, "/")
	if len(parts) == 1 && r.Method == http.MethodPost {
		if role == "approver" {
			return nil, team.ErrDenied
		}
		if !s.impactSlot.TryLock() {
			return nil, impactBusy
		}
		defer s.impactSlot.Unlock()
		r.Body = http.MaxBytesReader(nil, r.Body, 256<<10)
		var in impactRequest
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.CaseID == "" || len(in.CaseID) > 128 || (in.Scope != "case" && in.Scope != "test" && in.Scope != "history") ||
			(in.Scope == "test") != (in.TestID != "") || len(in.TestID) > 64 || len(in.Positive)+len(in.Negative) > maxRows {
			return nil, team.ErrInvalid
		}
		return s.compareImpact(r, w, actor, role, in)
	}
	if path == "rule-impact/monitors" && r.Method == http.MethodGet {
		var list []filterSummary
		err := s.transaction(r.Context(), func(tx *sql.Tx) error { var err error; list, err = filterSummaries(tx, w); return err })
		return list, err
	}
	if len(parts) > 1 && (len(parts[1]) != 24 || strings.Trim(parts[1], "0123456789abcdef") != "") {
		return nil, sql.ErrNoRows
	}
	if r.Method == http.MethodGet && len(parts) <= 2 {
		var result any
		err := s.transaction(r.Context(), func(tx *sql.Tx) error {
			if len(parts) == 1 {
				list, err := impactIndex(tx, w)
				if err != nil {
					return err
				}
				for i := range list {
					list[i].NeedsRecheck = list[i].outdatedCoverage()
				}
				result = list
				return nil
			}
			rec, err := impactByID(tx, w, parts[1])
			if err != nil {
				return err
			}
			// Project the current review eligibility without rewriting the
			// original verdict, approval history, or stored confirmation.
			rec.Check.NeedsRecheck = rec.Check.outdatedCoverage()
			if rec.Check.NeedsRecheck {
				rec.Check.Token = ""
			}
			result = rec.Check
			return nil
		})
		return result, err
	}
	if r.Method == http.MethodPost && len(parts) == 3 && (parts[2] == "activate" || parts[2] == "submit" || parts[2] == "reject") {
		return s.decideImpact(r, w, actor, role, parts[1], parts[2])
	}
	return nil, sql.ErrNoRows
}

func (s *Store) compareImpact(r *http.Request, w, actor, role string, in impactRequest) (impactCheck, error) {
	ctx := r.Context()
	plan := impactPlan{}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		return s.prepareImpact(ctx, tx, w, actor, role, in, &plan, true)
	})
	if err != nil {
		return impactCheck{}, err
	}
	c := &plan.record.Check
	if s.teamDB != nil && c.Service != "" && role == "analyst" && !c.Training {
		epoch, e := s.reviewImpact(ctx, *c, "", "", nil)
		if errors.Is(e, team.ErrDenied) || errors.Is(e, team.ErrStale) {
			c.Action = "inspect"
		} else if e != nil {
			return impactCheck{}, e
		} else {
			plan.record.Epoch = epoch
		}
	}
	checkInput := ruleimpact.Input{Workspace: w, Source: plan.source, Base: c.Active, Candidate: in.Rule, From: in.From, To: in.To, Positive: c.Positive, Negative: c.Negative, Limitations: plan.limitations}
	if in.Scope == "history" {
		c.Report, err = s.impactHistory(ctx, *c, checkInput, plan.ceiling)
	} else {
		checkInput.Events = plan.evidence
		c.Report, err = ruleimpact.Compare(ctx, checkInput)
		if err == nil {
			impactRange(&c.Report, plan.evidence)
		}
	}
	if err != nil {
		return impactCheck{}, err
	}
	// Each saved example is also rerun on its original, immutable evidence.
	// Selecting a narrow window can never remove a different regression gate.
	c.Tests = []impactTest{}
	remaining := impactTestDetails
	for _, t := range plan.tests {
		if err = ctx.Err(); err != nil {
			return impactCheck{}, err
		}
		var ev []model.Event
		var current Test
		err = s.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			current, ev, e = frozen(tx, w, t.ID)
			return e
		})
		if err != nil {
			return impactCheck{}, err
		}
		if encode(t) != encode(current) || hash(encode(ev)) != t.Snapshot {
			return impactCheck{}, impactStale
		}
		report, e := ruleimpact.Compare(ctx, ruleimpact.Input{Workspace: w, Base: t.Rule, Candidate: in.Rule, Positive: t.Positive, Negative: t.Negative, Events: ev})
		if e != nil {
			return impactCheck{}, e
		}
		if report.Status == ruleimpact.InsufficientData {
			markImpactUnknown(&c.Report, "saved_test_incomplete")
		}
		if report.Status == ruleimpact.Regression && c.Report.Status == ruleimpact.Pass {
			c.Report.Status = ruleimpact.Regression
		}
		item := frozenImpact(t, ev, c.Service, report, &remaining)
		if remaining < 0 {
			markImpactUnknown(&c.Report, "test_detail_limit")
		}
		c.Tests = append(c.Tests, item)
	}
	if ctx.Err() != nil {
		return impactCheck{}, ctx.Err()
	}
	if _, err = s.authorize(ctx, w); err != nil {
		return impactCheck{}, err
	}
	c.ID = uid()
	at := time.Now().UTC()
	c.Checked = at.Format(time.RFC3339Nano)
	c.Expires = at.Add(impactTTL).Format(time.RFC3339Nano)
	c.Stage = "checked"
	c.Coverage = ruleimpact.CoverageVersion
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var latest impactPlan
		if err := s.prepareImpact(ctx, tx, w, actor, role, in, &latest, false); err != nil {
			return err
		}
		if latest.record.Binding != plan.record.Binding {
			markImpactUnknown(&c.Report, "scope_changed")
		}
		c.Status = c.Report.Status
		needsCreator := c.Action == "copy" || c.Action == "stream"
		if c.Status != ruleimpact.Pass || !c.RequiredHere || c.Report.BaseDigest == c.Report.CandidateDigest || needsCreator && !access.MayCreate(ctx) {
			c.Action = "inspect"
		}
		if c.Action != "inspect" {
			c.Token = hash(encode([]any{c.ID, c.Input, c.Report.Snapshot, c.Status, c.Expires, plan.record.Binding, plan.record.Epoch}))
		}
		if err := saveImpact(tx, plan.record); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return writeAudit(tx, r, w, "rule-impact/check/"+c.ID)
	})
	return *c, err
}

func markImpactUnknown(report *ruleimpact.Report, code string) {
	report.Status = ruleimpact.InsufficientData
	if !slices.Contains(report.Limitations, code) {
		report.Limitations = append(report.Limitations, code)
	}
}

func impactRange(report *ruleimpact.Report, events []model.Event) {
	if len(events) == 0 {
		return
	}
	if report.From == "" {
		report.From = events[0].TS
	}
	if report.To == "" {
		report.To = events[len(events)-1].TS
	}
}

// The existing scoped history and backup/retention mechanisms own these
// entries. A small separate index keeps list reads independent of report size.
func impactIndex(tx *sql.Tx, w string) ([]impactSummary, error) {
	list := []impactSummary{}
	var raw string
	err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@impact-index'", w).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		var n int
		return list, tx.QueryRow("SELECT 1 FROM spaces WHERE w=?", w).Scan(&n)
	}
	if err != nil {
		return nil, err
	}
	if decode(raw, &list) != nil || len(list) > impactKeep {
		return nil, impactStale
	}
	return list, nil
}

func impactByID(tx *sql.Tx, w, id string) (impactRecord, error) {
	var raw string
	var rec impactRecord
	if err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id=?", w, "@impact:"+id).Scan(&raw); err != nil {
		return rec, err
	}
	if decode(raw, &rec) != nil || rec.Check.Workspace != w || rec.Check.ID != id {
		return rec, impactStale
	}
	return rec, nil
}

func saveImpact(tx *sql.Tx, rec impactRecord) error {
	c := rec.Check
	list, err := impactIndex(tx, c.Workspace)
	if err != nil {
		return err
	}
	existing := slices.IndexFunc(list, func(row impactSummary) bool { return row.ID == c.ID })
	if existing >= 0 {
		list[existing] = c.impactSummary
	} else {
		// A draft is superseded even if its replacement fails. Keep its
		// evidence and outcome, but remove it from the approval queue in
		// the same transaction that publishes the replacement check.
		for i, old := range list {
			if old.CaseID != c.CaseID || old.Author != c.Author ||
				old.Stage != "pending" && (old.Stage != "checked" || old.Action == "inspect") {
				continue
			}
			prior, e := impactByID(tx, c.Workspace, old.ID)
			if e != nil {
				return e
			}
			list[i].Stage = "superseded"
			prior.Check.Stage = "superseded"
			prior.Check.Token = ""
			if _, e = tx.Exec("UPDATE history SET data=? WHERE w=? AND case_id=?", encode(prior), c.Workspace, "@impact:"+old.ID); e != nil {
				return e
			}
		}
		if len(list) >= impactKeep {
			idx := len(list) - 1
			for idx >= 0 && list[idx].Stage == "pending" && !expiredImpact(list[idx]) {
				idx--
			}
			if idx < 0 {
				return errors.New("resolve outstanding reviews before saving another comparison")
			}
			if _, err = tx.Exec("DELETE FROM history WHERE w=? AND case_id=?", c.Workspace, "@impact:"+list[idx].ID); err != nil {
				return err
			}
			list = slices.Delete(list, idx, idx+1)
		}
		list = append([]impactSummary{c.impactSummary}, list...)
	}
	if _, err = tx.Exec("DELETE FROM history WHERE w=? AND case_id IN ('@impact-index',?)", c.Workspace, "@impact:"+c.ID); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO history VALUES(?,'@impact-index',?,?),(?,?,?,?)", c.Workspace, now(), encode(list), c.Workspace, "@impact:"+c.ID, c.Checked, encode(rec))
	return err
}

func (c impactSummary) outdatedCoverage() bool {
	return (c.Stage == "pending" || c.Stage == "checked") && c.Action != "inspect" &&
		c.Status == ruleimpact.Pass && c.Coverage != ruleimpact.CoverageVersion
}

func expiredImpact(c impactSummary) bool {
	till, err := time.Parse(time.RFC3339Nano, c.Expires)
	return err != nil || !time.Now().Before(till)
}
