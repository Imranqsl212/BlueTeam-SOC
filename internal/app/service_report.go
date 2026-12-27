package app

import (
	"context"
	"database/sql"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// These are independent projections. Extending a case, file binding, action
// plan or notification must never add its raw fields to a downloaded report.
type reportSource struct {
	Format  string `json:"format"`
	ID      string `json:"id"`
	Status  string `json:"status"`
	Last    string `json:"last_at"`
	Checked string `json:"checked_at"`
	Reason  string `json:"reason"`
	Lag     int64  `json:"lag_ms"`
	Mode    string `json:"mode"`
}

type reportIncident struct {
	ID          string   `json:"id"`
	Rule        string   `json:"rule"`
	Status      string   `json:"status"`
	Disposition string   `json:"disposition"`
	Severity    string   `json:"severity"`
	Confidence  string   `json:"confidence"`
	Route       string   `json:"route"`
	Started     string   `json:"started_at"`
	Updated     string   `json:"updated_at"`
	Reason      string   `json:"reason"`
	Next        string   `json:"next"`
	Owner       string   `json:"owner"`
	Evidence    []string `json:"evidence_ids"`
	Example     bool     `json:"example"`
	Version     int      `json:"version"`
}

type reportOperation struct {
	ID        string `json:"operation_id"`
	CaseID    string `json:"case_id"`
	Route     string `json:"route"`
	Profile   string `json:"profile"`
	Proposer  string `json:"proposer"`
	Created   string `json:"created_at"`
	Approver  string `json:"approver"`
	Approved  string `json:"approved_at"`
	Status    string `json:"status"`
	Started   string `json:"started_at"`
	Ended     string `json:"ended_at"`
	EndReason string `json:"end_reason"`
	Duration  int    `json:"duration_seconds"`
	Original  string `json:"original_version"`
	Active    string `json:"active_version"`
	Latest    string `json:"last_version"`
	Second    string `json:"second_version"`
}

type serviceReport struct {
	Edge          *serviceEdge                  `json:"edge,omitempty"`
	Availability  *serviceAvailability          `json:"availability,omitempty"`
	Workspace     string                        `json:"workspace"`
	Service       string                        `json:"service"`
	Environment   string                        `json:"environment"`
	Generated     string                        `json:"generated_at"`
	From          string                        `json:"from"`
	To            string                        `json:"to"`
	Traffic       servicesignals.Traffic        `json:"traffic"`
	OpenCases     int                           `json:"open_cases"`
	Sources       []reportSource                `json:"sources"`
	Incident      *reportIncident               `json:"incident,omitempty"`
	History       []actionEntry                 `json:"history"`
	Operation     *reportOperation              `json:"operation,omitempty"`
	Effect        serviceEffect                 `json:"effect"`
	DeliveryTotal int                           `json:"delivery_total"`
	Deliveries    []servicenotify.ReportReceipt `json:"deliveries"`
	Limitations   []string                      `json:"limitations"`
	Codes         []string                      `json:"limitation_codes"`
}

func (out *serviceReport) limit(code, text string) {
	out.Codes = append(out.Codes, code)
	out.Limitations = append(out.Limitations, text)
}

func (s *Store) serviceReport(ctx context.Context, tx *sql.Tx, w, sid string, q url.Values) (serviceReport, error) {
	var out serviceReport
	for key, values := range q {
		if len(values) != 1 || key != "case" && key != "minutes" {
			return out, errServiceQuery
		}
	}
	cid := q.Get("case")
	if q.Has("case") && !oneCase(cid) {
		return out, errServiceQuery
	}
	minutes, err := serviceMinutes(q)
	if err != nil {
		return out, err
	}
	at := time.Now().UTC()
	from := at.Add(-time.Duration(minutes) * time.Minute)
	item, err := s.serviceItem(ctx, tx, w, sid)
	if err != nil {
		return out, err
	}
	out = serviceReport{Workspace: w, Service: sid, Environment: item.Environment, Generated: serviceStamp(at), From: serviceStamp(from), To: serviceStamp(at.Add(-time.Nanosecond)),
		OpenCases: item.OpenCases, Sources: []reportSource{}, Effect: serviceEffect{Reason: "insufficient_data"}}
	out.limit("period", "Traffic covers the selected period. Reader health and open cases are current at generation time.")
	out.Edge, err = serviceEdgeWindow(ctx, tx, w, item, out.From, out.To)
	if err != nil {
		return out, err
	}
	if out.Edge != nil {
		out.limit("edge_import", "Edge counts describe retained imported decisions in the selected service interval. A request may have multiple decisions. Coverage and final delivery are unknown.")
	}
	if item.Availability != nil {
		out.Availability = item.Availability
		out.limit("local_check", "Readiness reflects the configured local application at the last check. Public availability and whole-host outages require independent observation.")
	}
	if cid != "" {
		issue, err := serviceIssue(ctx, tx, w, sid, cid)
		if err != nil {
			return out, err
		}
		if issue.Case == nil || issue.Case.ID != cid {
			return out, errServiceMode
		}
		c := issue.Case
		prefix := serviceid.Prefix(w, sid, item.Environment)
		for _, id := range c.EventIDs {
			if !serviceid.Belongs(id, prefix) {
				return out, errServiceMode
			}
		}
		out.Incident = &reportIncident{ID: cid, Rule: issue.Rule, Status: issue.Status, Disposition: c.Disposition, Severity: issue.Severity, Confidence: issue.Confidence,
			Route: issue.Route, Started: issue.Started, Updated: issue.Updated, Reason: issue.Reason, Next: issue.Next, Evidence: slices.Clone(c.EventIDs), Example: issue.Example, Version: c.Version}
		out.limit("case_scope", "Traffic covers the whole service. The timeline follows this case across the retained history.")
		if issue.Truncated {
			out.limit("evidence", "Only part of the matching evidence was available during assessment.")
		}
		if c.Owner != "" {
			out.Incident.Owner = "assigned"
			out.limit("identity", "The assignee and note text remain in the case. Open the case to review them.")
		}
	}
	reqs, cut, err := serviceWindow(ctx, tx, w, sid, from, at)
	if err != nil {
		return out, err
	}
	out.Traffic, _ = servicesignals.Summarize(reqs, from, at, "", 1)
	if cut {
		out.limit("sample", "The correlation window reached its limit of 12,000 HTTP records. Counts and pairings may be incomplete.")
	}
	if out.Traffic.TrainingRequests > 0 || out.Incident != nil && out.Incident.Example {
		out.limit("training", "Synthetic records are present. They cannot establish a live service incident.")
	}
	if out.Traffic.Ambiguous > 0 {
		out.limit("uncertain", "Some observations lack a unique trusted match. Exact request volume is uncertain.")
	}
	coverage := false
	hasLive := false
	for _, src := range item.Sources {
		if src.Mode == "live" && src.Format != "availability" {
			hasLive = hasLive || src.Format == "nginx" || src.Format == "app"
			coverage = coverage || src.Status != "healthy" && src.Status != "quiet"
		}
		out.Sources = append(out.Sources, reportSource{ID: src.ID, Format: src.Format, Mode: src.Mode, Status: src.Status, Reason: src.Reason, Last: src.Last, Checked: src.Checked, Lag: src.Lag})
	}
	if coverage || !hasLive {
		out.limit("coverage", "Live coverage is incomplete. A quiet chart cannot establish service availability.")
	}
	if err := out.timeline(ctx, tx, w, sid, cid, from, at); err != nil {
		return out, err
	}
	out.Deliveries, out.DeliveryTotal, err = servicenotify.Report(ctx, tx, w, sid, cid, from, at)
	if err != nil {
		return out, err
	}
	if out.DeliveryTotal > len(out.Deliveries) {
		out.limit("delivery_sample", "The report shows the latest 100 matching receipts. Use the delivery history for older entries.")
	}
	out.limit("history", "Timeline and deliveries are each drawn from up to 100 recent retained entries. Channel acceptance and human acknowledgement are separate.")
	a, err := readAction(tx, w, sid, cid, "")
	if err != nil || a == nil {
		return out, err
	}
	p := a.Proposal
	out.Operation = &reportOperation{ID: p.Operation, CaseID: p.CaseID, Route: p.Route, Profile: p.Profile, Proposer: p.Proposer, Created: p.Created, Approver: p.Approver,
		Approved: p.Approved, Status: p.Status, Started: p.Started, Ended: p.Ended, EndReason: p.EndReason, Duration: p.Duration, Original: p.PolicyVersion,
		Active: a.ActiveVersion, Latest: a.LastVersion, Second: a.SecondVersion}
	out.limit("effect", "The latest recorded operation has its own measurement interval. Generating this report does not probe the gateway.")
	out.Effect, err = s.reportedEffect(ctx, tx, w, a, at)
	if err != nil {
		return out, err
	}
	if !out.Effect.Comparable {
		out.limit("effect_pending", "There is no confirmed comparable pair of observation windows for this operation.")
	}
	return out, nil
}

func (out *serviceReport) timeline(ctx context.Context, tx *sql.Tx, w, sid, cid string, from, until time.Time) error {
	entries, err := actionHistory(tx, w, sid, cid)
	if err != nil {
		return err
	}
	if u := sessionFor(ctx); cid != "" && u.db != nil {
		value, err := team.History(ctx, u.db, u.actor, w, cid)
		if err != nil {
			return err
		}
		rows, ok := value.([]team.Change)
		if !ok {
			return errServiceMode
		}
		// Merge only decisions included in this case version. A concurrent
		// change may have committed after LiveReads returned its snapshot.
		for _, r := range rows {
			if r.Version > out.Incident.Version {
				continue
			}
			entries = append(entries, actionEntry{Actor: r.Actor, Action: "analyst_edit", At: r.At, CaseID: cid, Version: strconv.Itoa(r.Version),
				Reason: analystChange(r.Owner, r.Disposition, r.Note)})
		}
	}
	out.History = []actionEntry{}
	for _, entry := range entries {
		when, e := time.Parse(time.RFC3339Nano, entry.At)
		if e != nil {
			return errServiceMode
		}
		if cid == "" && (when.Before(from) || !when.Before(until)) {
			continue
		}
		entry.At = serviceStamp(when)
		out.History = append(out.History, entry)
	}
	slices.SortStableFunc(out.History, func(a, b actionEntry) int { return strings.Compare(b.At, a.At) })
	if len(out.History) > 100 {
		out.History = out.History[:100]
	}
	return nil
}

func analystChange(owner, disposition, note *string) string {
	var facts []string
	if owner != nil {
		facts = append(facts, "Assignment changed.")
	}
	if disposition != nil {
		facts = append(facts, "Disposition set to "+*disposition+".")
	}
	if note != nil {
		facts = append(facts, "Note added.")
	}
	return strings.Join(facts, " ")
}

func recordServiceEdit(ctx context.Context, tx *sql.Tx, w, cid string, version int, owner, disposition, note *string) error {
	if !serviceid.Workspace(w) {
		return nil
	}
	var source string
	if err := tx.QueryRowContext(ctx, "SELECT source FROM spaces WHERE w=?", w).Scan(&source); err != nil {
		return err
	}
	if source != serviceid.Source {
		return nil
	}
	var sid string
	if err := tx.QueryRowContext(ctx, "SELECT sid FROM service_cases WHERE w=? AND id=?", w, cid).Scan(&sid); err != nil {
		return err
	}
	actor, _ := serviceActor(ctx)
	return logGateway(tx, w, sid, cid, actor, "analyst_edit", "", strconv.Itoa(version), analystChange(owner, disposition, note))
}
