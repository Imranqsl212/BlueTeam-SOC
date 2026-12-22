package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

// The Lite assistant has no tool, model or transport interface. Its only
// mutable resource is the local simulation journal in the caller's transaction.
type assistRequest struct {
	Op        string     `json:"op"`
	CaseID    string     `json:"case_id"`
	Version   int        `json:"version"`
	Snapshot  string     `json:"snapshot"`
	ID        string     `json:"id"`
	Target    string     `json:"target"`
	Condition string     `json:"condition"`
	Action    string     `json:"action"`
	Revision  string     `json:"revision"`
	Plan      []playNode `json:"plan,omitempty"`
}

type localFinding struct {
	Kind     string   `json:"kind"`
	Claim    string   `json:"claim"`
	Evidence []string `json:"evidence"`
	Counter  []string `json:"counter"`
	Start    string   `json:"start"`
	End      string   `json:"end"`
	Query    string   `json:"query"`
	Review   string   `json:"review"`
}

type localBrief struct {
	Snapshot string          `json:"snapshot"`
	Findings []localFinding  `json:"findings"`
	Next     string          `json:"next"`
	Linked   bool            `json:"linked"`
	Run      *localRun       `json:"run"`
	Checks   map[string]bool `json:"checks"`
}

type localAudit struct {
	At     string `json:"at"`
	Step   string `json:"step"`
	Result string `json:"result"`
}

type localRun struct {
	ID        string         `json:"id"`
	Workspace string         `json:"workspace"`
	CaseID    string         `json:"case_id"`
	Version   int            `json:"version"`
	Snapshot  string         `json:"snapshot"`
	Revision  string         `json:"revision"`
	Target    string         `json:"target"`
	Condition string         `json:"condition"`
	Action    string         `json:"action"`
	Draft     string         `json:"draft"`
	Expires   time.Time      `json:"expires"`
	Status    string         `json:"status"`
	Findings  []localFinding `json:"findings"`
	Audit     []localAudit   `json:"audit"`
	Plan      []playNode     `json:"plan,omitempty"`
	Attached  []string       `json:"attached,omitempty"`
}

var missingProof = errors.New("case evidence is unavailable or out of scope")
var runKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{12,64}$`)

func briefFor(c model.Case, events []model.Event) (localBrief, error) {
	result := localBrief{}
	if c.Superseded {
		return result, supersededCase
	}
	if len(events) == 0 || len(c.Alerts) == 0 || len(events) != len(c.EventIDs) {
		return result, missingProof
	}
	start, err1 := time.Parse(time.RFC3339Nano, c.Start)
	end, err2 := time.Parse(time.RFC3339Nano, c.End)
	size := end.Sub(start)
	if err1 != nil || err2 != nil || (size != time.Minute && size != 5*time.Minute) || !start.Equal(start.Truncate(size)) {
		return result, missingProof
	}
	index := make(map[string]model.Event, len(events))
	for _, e := range events {
		at, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || at.Before(start) || !at.Before(end) || e.ID == "" || e.Workspace != c.Workspace || e.Host != c.Host || e.User != c.User || e.Source != c.Source || index[e.ID].ID != "" {
			return result, missingProof
		}
		index[e.ID] = e
	}
	for _, id := range c.EventIDs {
		if index[id].ID == "" {
			return result, missingProof
		}
	}
	result.Snapshot = hash(encode(events))
	view := investigate.Snapshot(events, c.Alerts, "")
	type links struct{ parent, file, dns string }
	chains := map[string]*links{}
	for _, alert := range c.Alerts {
		if index[alert.EventID].Kind != "process_start" {
			return result, missingProof
		}
		chains[alert.EventID] = &links{}
	}
	nodes := map[string]string{}
	for _, n := range view.Nodes {
		nodes[n.ID] = n.EventID
	}
	// Use the investigator's evidence-backed joins, never raw PID, name or IP.
	for _, edge := range view.Edges {
		from, to := nodes[edge.From], nodes[edge.To]
		if l := chains[to]; l != nil {
			l.parent = from
		}
		if l := chains[from]; l != nil {
			switch index[to].Kind {
			case "file_create":
				if l.file == "" {
					l.file = to
				}
			case "dns_query":
				if l.dns == "" {
					l.dns = to
				}
			}
		}
	}
	focus, best := "", -1
	for _, alert := range c.Alerts {
		l := chains[alert.EventID]
		score := 0
		if l.parent != "" {
			score++
		}
		if l.file != "" {
			score += 2
		}
		if l.dns != "" {
			score += 2
		}
		if score > best {
			focus, best = alert.EventID, score
		}
	}
	l := chains[focus]
	ids := []string{focus}
	claim := "The active rule matched a process start."
	if l.parent != "" {
		ids = []string{l.parent, focus}
		claim = "The matched process names a parent instance recorded earlier on this host."
	}
	if l.file != "" {
		ids = append(ids, l.file)
		claim += " A file creation records the same process instance."
	}
	if l.dns != "" {
		ids = append(ids, l.dns)
		claim += " A DNS query records that instance."
	}
	result.Linked = l.file != "" && l.dns != ""
	counter := []string{}
	image, _ := index[focus].Attrs["Image"].(string)
	for _, alert := range c.Alerts {
		other := index[alert.EventID]
		name, _ := other.Attrs["Image"].(string)
		if image != "" && name == image && l.parent != "" && chains[other.ID].parent != "" && chains[other.ID].parent != l.parent {
			counter = append(counter, other.ID)
			if len(counter) == 3 {
				break
			}
		}
	}
	add := func(kind, text string, refs, opposing []string) {
		times := make([]time.Time, 0, len(refs))
		for _, id := range refs {
			t, _ := time.Parse(time.RFC3339Nano, index[id].TS)
			times = append(times, t)
		}
		slices.SortFunc(times, time.Time.Compare)
		result.Findings = append(result.Findings, localFinding{
			Kind: kind, Claim: text, Evidence: refs, Counter: opposing,
			Start: times[0].UTC().Format(time.RFC3339Nano), End: times[len(times)-1].UTC().Format(time.RFC3339Nano),
			Query: "/api/v1/cases/" + c.ID + "/replay", Review: "unreviewed",
		})
	}
	add("Correlation", claim, ids, []string{})
	if len(counter) > 0 {
		add("Alternative", "The same image also matched under another parent instance. Routine use remains plausible. The image alone cannot establish malicious intent.", counter, []string{focus})
	}
	unknown := "A process match alone cannot establish compromise or file transfer."
	result.Next = "Check the initiating user's authorization and compare the parent process with the approved job schedule."
	if l.dns != "" {
		unknown = "A DNS query alone establishes neither a completed connection nor a transfer of file contents. Compromise remains unconfirmed."
		result.Next = "Check authorized network or proxy logs for a completed connection and evidence of transferred content during this interval."
	}
	add("Uncertainty", unknown, ids, counter)
	result.Checks = map[string]bool{
		"alert": true, "multiple": len(c.Alerts) > 1, "linked": result.Linked,
		"parent": l.parent != "", "file": l.file != "", "dns": l.dns != "", "contrast": len(counter) > 0,
	}
	return result, nil
}

// Each node has a single implicit edge to the next entry. This deliberately
// small graph grammar has no branches, back edges, free text or external tools.
type playNode string

type simulationPlan struct {
	draft    string
	attached []string
	checks   int
}

func compilePlaybook(nodes []playNode, condition, action string, b localBrief) (simulationPlan, error) {
	var plan simulationPlan
	if nodes == nil {
		// Earlier Lite clients send one condition and a draft action.
		nodes = []playNode{"trigger", playNode("condition:" + condition), "enrichment:focus", playNode("draft:" + action), "approval", "simulation"}
	}
	n := len(nodes)
	if n < 6 || n > 8 || nodes[0] != "trigger" || nodes[1] != playNode("condition:"+condition) ||
		nodes[n-3] != playNode("draft:"+action) || nodes[n-2] != "approval" || nodes[n-1] != "simulation" {
		return plan, errors.New("expected a trigger, one to three conditions, enrichment, draft, approval and simulation in order")
	}
	seen := map[string]bool{}
	for _, node := range nodes[1 : n-4] {
		check, ok := strings.CutPrefix(string(node), "condition:")
		passed, known := b.Checks[check]
		if !ok || !known || seen[check] {
			return plan, errors.New("use distinct supported evidence conditions")
		}
		if !passed {
			return plan, errors.New("a playbook condition is not met by this case")
		}
		seen[check] = true
	}
	plan.checks = len(seen)
	if len(b.Findings) == 0 || len(b.Findings[0].Evidence) == 0 {
		return plan, missingProof
	}
	plan.attached = slices.Clone(b.Findings[0].Evidence)
	switch nodes[n-4] {
	case "enrichment:focus":
	case "enrichment:context":
		if !b.Checks["contrast"] {
			return plan, errors.New("no contrasting launch is available")
		}
		for _, finding := range b.Findings {
			if finding.Kind == "Alternative" {
				plan.attached = append(plan.attached, finding.Evidence...)
			}
		}
	default:
		return plan, errors.New("unknown local evidence scope")
	}
	switch {
	case action == "network_review" && b.Linked:
		plan.draft = b.Next
	case action == "process_review":
		plan.draft = "Review the cited process start and verify the initiating user's authorization."
	case action == "launch_review" && nodes[n-4] == "enrichment:context":
		plan.draft = "Compare the cited launches with the approved job schedule and verify both parent processes."
	default:
		return plan, errors.New("unsupported ticket type or insufficient evidence for this draft")
	}
	return plan, nil
}

func (run *localRun) record(at time.Time, step, text string) {
	run.Audit = append(run.Audit, localAudit{at.UTC().Format(time.RFC3339Nano), step, text})
}

// The immutable proposal includes the actual evidence, impact and expiry.
// Mutable journal state must never change the approval's scope.
func (run localRun) fingerprint() string {
	run.Status, run.Revision, run.Audit = "", "", nil
	return hash(encode(run))
}

func (run *localRun) transition(op string, at time.Time) error {
	if run.Status == "simulated" && op == "simulate" {
		return nil
	}
	if run.Status != "pending" && run.Status != "approved" {
		return errors.New("this simulation has ended")
	}
	if !at.Before(run.Expires) {
		run.Status = "expired"
		run.record(at, "expiry", "Approval window closed. No ticket was sent.")
		return nil
	}
	switch op {
	case "approve":
		if run.Status != "pending" {
			return errors.New("approval already used")
		}
		run.Status = "approved"
		run.record(at, "approval", "Local operator approved this exact simulation revision.")
	case "reject":
		if run.Status != "pending" {
			return errors.New("cancel to revoke an existing approval")
		}
		run.Status = "rejected"
		run.record(at, "rejection", "Local operator rejected the draft.")
	case "cancel":
		run.Status = "cancelled"
		run.record(at, "cancellation", "Local operator cancelled this run and revoked any approval.")
	case "simulate":
		if run.Status != "approved" {
			return errors.New("human approval required before simulation")
		}
		run.Status = "simulated"
		run.record(at, "simulation", "Recorded one simulated ticket. No external service or endpoint was contacted.")
	case "inspect":
	default:
		return errors.New("unsupported simulation operation")
	}
	return nil
}

func assist(tx *sql.Tx, w string, r *http.Request) (any, error) {
	return assistAt(tx, w, r, time.Now().UTC())
}

func assistAt(tx *sql.Tx, w string, r *http.Request, at time.Time) (any, error) {
	var req assistRequest
	data, err := io.ReadAll(io.LimitReader(r.Body, 8193))
	if err != nil || len(data) > 8192 {
		return nil, errors.New("invalid assistance request size")
	}
	if err := parseAssist(data, &req); err != nil {
		return nil, err
	}
	// Record the committed outcome, including a retry after a lost response.
	// Keep request text and target data out of the shared audit journal.
	record := func(op, id string) error {
		action := "POST assist/" + op
		if id != "" {
			action += " " + hash(id)[:16]
		}
		return writeAudit(tx, r, w, action)
	}
	c, err := scopedCase(r.Context(), tx, w, req.CaseID)
	if err != nil {
		return nil, err
	}
	if c.Workspace != w || c.ID != req.CaseID || c.Version != req.Version {
		return nil, stale
	}
	if len(c.EventIDs) > 2000 {
		return nil, errors.New("local review is limited to 2000 case events")
	}
	events, err := evidence(tx, c)
	if err != nil {
		return nil, err
	}
	brief, err := briefFor(c, events)
	if err != nil {
		return nil, err
	}

	var stored string
	err = tx.QueryRow(`SELECT data FROM assistance WHERE w=? AND json_extract(data,'$.case_id')=? ORDER BY rowid DESC LIMIT 1`, w, c.ID).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var run localRun
	if stored != "" {
		if err = decode(stored, &run); err != nil {
			return nil, err
		}
		if run.CaseID != c.ID || run.Workspace != w || run.Revision != run.fingerprint() {
			return nil, missingProof
		}
		if run.Version != c.Version || run.Snapshot != brief.Snapshot {
			if run.Status == "pending" || run.Status == "approved" {
				run.Status = "revoked"
				run.record(at, "revocation", "Case revision or evidence changed.")
				if _, err = tx.Exec("UPDATE assistance SET data=? WHERE w=? AND id=?", encode(run), w, run.ID); err != nil {
					return nil, err
				}
			}
			run = localRun{}
		} else if !reflect.DeepEqual(run.Findings, brief.Findings) || run.Target != c.Host {
			return nil, missingProof
		} else {
			plan, err := compilePlaybook(run.Plan, run.Condition, run.Action, brief)
			if err != nil || plan.draft != run.Draft || (run.Plan != nil && !slices.Equal(plan.attached, run.Attached)) {
				return nil, missingProof
			}
		}
	}
	previous := run.Status
	if req.Op == "inspect" {
		if run.ID == "" {
			return brief, record("inspect", "")
		}
		if run.Status == "pending" || run.Status == "approved" {
			_ = run.transition("inspect", at)
		}
	} else {
		if req.Snapshot != brief.Snapshot || req.Target != c.Host || !runKey.MatchString(req.ID) {
			return nil, stale
		}
		if req.Op == "prepare" && req.ID != run.ID {
			if run.Status == "pending" || run.Status == "approved" {
				return nil, errors.New("finish the current simulation first")
			}
			plan, err := compilePlaybook(req.Plan, req.Condition, req.Action, brief)
			if err != nil {
				return nil, err
			}
			run = localRun{ID: req.ID, Workspace: w, CaseID: c.ID, Version: c.Version, Snapshot: brief.Snapshot, Target: c.Host,
				Plan: req.Plan, Attached: plan.attached, Condition: req.Condition, Action: req.Action, Draft: plan.draft, Findings: brief.Findings, Status: "pending", Expires: at.Add(5 * time.Minute)}
			run.Revision = run.fingerprint()
			run.record(at, "trigger", fmt.Sprintf("%d active alerts in this case.", len(c.Alerts)))
			run.record(at, "condition", fmt.Sprintf("All %d selected checks passed.", plan.checks))
			run.record(at, "enrichment", fmt.Sprintf("Attached %d citations from %d case events.", len(plan.attached), len(events)))
			run.record(at, "draft", "Prepared one local ticket draft for operator review.")
			if _, err = tx.Exec("INSERT INTO assistance(w,id,data) VALUES(?,?,?)", w, run.ID, encode(run)); err != nil {
				return nil, err
			}
			stored = encode(run)
		} else {
			if req.ID != run.ID || req.Condition != run.Condition || req.Action != run.Action || !reflect.DeepEqual(req.Plan, run.Plan) {
				return nil, stale
			}
			if req.Op != "prepare" {
				if req.Revision != run.Revision {
					return nil, stale
				}
				if err = run.transition(req.Op, at); err != nil {
					return nil, err
				}
			}
		}
	}
	if next := encode(run); next != stored {
		if _, err = tx.Exec("UPDATE assistance SET data=? WHERE w=? AND id=?", next, w, run.ID); err != nil {
			return nil, err
		}
	}
	op, id := req.Op, req.ID
	switch {
	case op == "simulate" && previous == "simulated":
		op = "replay"
	case run.Status == "expired" && previous != "expired":
		op, id = "expiry", run.ID
	}
	if err := record(op, id); err != nil {
		return nil, err
	}
	brief.Run = &run
	return brief, nil
}

// Reject unknown, duplicate and case-aliased fields before binding actions.
func parseAssist(data []byte, req *assistRequest) error {
	invalid := errors.New("invalid local review request")
	d := json.NewDecoder(strings.NewReader(string(data)))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return invalid
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		k, ok := tok.(string)
		if err != nil || !ok || seen[k] {
			return invalid
		}
		seen[k] = true
		var v json.RawMessage
		if d.Decode(&v) != nil || string(v) == "null" {
			return invalid
		}
	}
	if json.Unmarshal(data, req) != nil {
		return invalid
	}
	keys := []string{"op", "case_id", "version"}
	switch req.Op {
	case "inspect":
	case "prepare", "approve", "cancel", "reject", "simulate":
		keys = append(keys, "id", "snapshot", "target", "condition", "action")
		if seen["plan"] {
			keys = append(keys, "plan")
		}
		if req.Op != "prepare" {
			keys = append(keys, "revision")
		}
	default:
		return invalid
	}
	if len(seen) != len(keys) {
		return invalid
	}
	for _, k := range keys {
		if !seen[k] {
			return invalid
		}
	}
	return nil
}
