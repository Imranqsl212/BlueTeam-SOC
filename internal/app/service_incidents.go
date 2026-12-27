package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// The service record adds an operational assessment. The case and its
// evidence remain ordinary Blue SOC objects. Notes, assignment and closure
// belong to the analyst and are never inferred from a traffic change.
type serviceIncident struct {
	ID         string      `json:"id"`
	Service    string      `json:"service"`
	Rule       string      `json:"rule"`
	Profile    string      `json:"rule_profile,omitempty"`
	Minimum    int         `json:"minimum,omitempty"`
	Subject    string      `json:"subject"`
	Route      string      `json:"route"`
	Severity   string      `json:"severity"`
	Confidence string      `json:"confidence"`
	Status     string      `json:"status"`
	Reason     string      `json:"reason"`
	Next       string      `json:"next"`
	Count      int         `json:"count"`
	Started    string      `json:"started_at"`
	Updated    string      `json:"updated_at"`
	EvidenceAt string      `json:"evidence_at"`
	Truncated  bool        `json:"truncated"`
	Example    bool        `json:"example"`
	Case       *model.Case `json:"case,omitempty"`
}

func serviceStamp(t time.Time) string { return t.UTC().Format(eventTimeLayout) }

const (
	signalRows     = 8192
	signalEvidence = 256
)

func (s *Store) reconcileServices(ctx context.Context, tx *sql.Tx, w string, changed map[string][]model.Event) error {
	for sid, incoming := range changed {
		item, _, err := serviceByID(tx, w, sid)
		if err != nil {
			return err
		}
		profile, err := readServiceProfile(tx, w, sid)
		if err != nil {
			return err
		}
		scope := servicesignals.Scope{Workspace: w, Service: sid, Environment: item.Environment, ExpectedProcesses: map[string][]string{}}
		for _, b := range s.services.Inputs {
			if b.Workspace == w && b.Service == sid && b.Environment == item.Environment && len(b.ExpectedProcesses) > 0 {
				scope.ExpectedProcesses[b.Source] = b.ExpectedProcesses
			}
		}
		// Health transitions already have one authoritative reader and a
		// journal position. A large HTTP window must never evict evidence
		// of an outage or hide the subsequent recovery.
		for _, e := range incoming {
			if e.Kind == "file_check" {
				if err := s.reconcileFileCheck(ctx, tx, scope, e); err != nil {
					return err
				}
				continue
			}
			if e.Kind == "availability" {
				if err := s.reconcileCheck(ctx, tx, scope, e); err != nil {
					return err
				}
				continue
			}
			if e.Kind != "reader_status" {
				continue
			}
			receipt, err := time.Parse(time.RFC3339Nano, e.Ingested)
			markers := []model.Event{e}
			findings := servicesignals.Evaluate(scope, markers)
			if err != nil || len(findings) != 1 || findings[0].Rule != servicesignals.Lost {
				return errServiceMode
			}
			if err := s.saveServiceFinding(ctx, tx, w, sid, findings[0], markers, false, false, receipt); err != nil {
				return err
			}
		}
		// File imports and journal catch-up can include widely separated
		// timestamps. Evaluate each bounded interval, including late rows,
		// without letting a far-future record mask an earlier incident.
		type window struct {
			example              bool
			start, last, receipt time.Time
			routes               map[string]bool
		}
		var windows []window
		for _, example := range []bool{false, true} {
			var batch []model.Event
			for _, e := range incoming {
				if trainingEvent(e) == example && e.Kind != "heartbeat" && e.Kind != "reader_status" &&
					e.Kind != "availability" && e.Kind != "file_check" && e.Kind != "edge_decision" {
					batch = append(batch, e)
				}
			}
			slices.SortFunc(batch, func(a, b model.Event) int {
				x, _ := time.Parse(time.RFC3339Nano, a.TS)
				y, _ := time.Parse(time.RFC3339Nano, b.TS)
				return cmp.Or(x.Compare(y), cmp.Compare(a.ID, b.ID))
			})
			for _, e := range batch {
				at, _ := time.Parse(time.RFC3339Nano, e.TS)
				if len(windows) == 0 || windows[len(windows)-1].example != example || at.Sub(windows[len(windows)-1].start) >= time.Minute {
					windows = append(windows, window{example: example, start: at, routes: map[string]bool{}})
				}
				part := &windows[len(windows)-1]
				part.last = at
				if t, _ := time.Parse(time.RFC3339Nano, e.Ingested); t.After(part.receipt) {
					part.receipt = t
				}
				if e.Kind == "http_request" || e.Kind == "deploy" {
					route, _ := e.Attrs["route"].(string)
					part.routes[route] = true
				}
			}
		}
		for _, part := range windows {
			// Imported edge decisions are independent annotations. Do not
			// let them consume the bounded HTTP and host evidence window.
			ev, err := readServiceSample(ctx, tx, w, sid, func(input sourceDefinition) bool {
				return input.Format != "cloudflare" && reservedExample(input.ID) == part.example
			}, signalRows+1, " AND i.ts>=? AND i.ts<=?",
				serviceStamp(part.start.Add(-2*time.Minute)), serviceStamp(part.last.Add(2*time.Minute)))
			if err != nil {
				return err
			}
			truncated := len(ev) > signalRows
			if truncated {
				ev = ev[:signalRows]
			}
			slices.Reverse(ev)
			activeScope := scope
			if !part.example {
				activeScope.Minimums = profile.Minimums
				if profile.Changed != "" {
					activeScope.Profile = profile.Revision
				}
			}
			for _, f := range servicesignals.Evaluate(activeScope, ev) {
				if f.Rule == servicesignals.Lost || f.Rule == servicesignals.Availability || f.Rule == servicesignals.FileReview {
					continue
				}
				if f.Rule == servicesignals.AuthDenials || f.Rule == servicesignals.APIErrors {
					if !part.routes[f.Route] && !part.routes[""] {
						continue
					}
				}
				if !f.Active && (!f.Conclusive || truncated) {
					continue
				}
				if part.example {
					f.Subject = "training/" + f.Subject
					f.Reason = "Training records. " + f.Reason
				}
				if err := s.saveServiceFinding(ctx, tx, w, sid, f, ev, truncated, part.example, part.receipt); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Assess each completion against the preceding observation of that same
// registered application. This also preserves a brief outage followed by a
// recovery within a single PostgreSQL catch-up page.
func (s *Store) reconcileCheck(ctx context.Context, tx *sql.Tx, scope servicesignals.Scope, e model.Event) error {
	w, sid := scope.Workspace, scope.Service
	iid, _ := e.Attrs["source_id"].(string)
	src, err := readSource(tx, w, sid, iid)
	if err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339Nano, e.TS)
	receipt, re := time.Parse(time.RFC3339Nano, e.Ingested)
	if err != nil || re != nil || src.Readiness == nil {
		return errServiceMode
	}
	start := max(src.Readiness.Resumed, serviceStamp(at.Add(-90*time.Second)))
	points, err := readRowsContext[model.Event](ctx, tx, serviceSelect+`
        AND i.iid=? AND i.ts>=? AND i.ts<=? AND json_extract(e.data,'$.kind')='availability'
        ORDER BY i.ts DESC,i.id DESC LIMIT 2`, w, sid, iid, start, serviceStamp(at))
	if err != nil {
		return err
	}
	slices.Reverse(points)
	for _, f := range servicesignals.Evaluate(scope, points) {
		if f.Rule == servicesignals.Availability && f.Trigger == e.ID {
			return s.saveServiceFinding(ctx, tx, w, sid, f, points, false, false, receipt)
		}
	}
	return nil
}

func (s *Store) saveServiceFinding(ctx context.Context, tx *sql.Tx, w, sid string, f servicesignals.Finding, ev []model.Event, truncated, example bool, receipt time.Time) error {
	var old serviceIncident
	var raw string
	err := tx.QueryRow(`SELECT info FROM service_cases WHERE w=? AND sid=? AND rule=? AND route=?
        AND json_extract(info,'$.subject')=? ORDER BY rowid DESC LIMIT 1`, w, sid, f.Rule, f.Route, f.Subject).Scan(&raw)
	if err == nil {
		if err = decode(raw, &old); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	present := old.ID != ""
	if present && serviceStamp(f.End) < old.EvidenceAt {
		return nil
	}
	// A new profile takes effect on subsequent observations. A late
	// counterpart at an old cutoff cannot retroactively relabel a case
	// assessed under a different profile.
	if present && old.Profile != f.Profile && serviceStamp(f.End) == old.EvidenceAt {
		return nil
	}
	active := present && old.Status == "open"
	if active && f.Active && f.Rule == servicesignals.Availability {
		// Preserve the opening pair. More failed attempts remain visible
		// in monitor statistics and logs without creating new decisions.
		return nil
	}
	if !active && !f.Active {
		return nil
	}
	// A simultaneous conflicting file sample outranks a match, even
	// when the two samples were committed in separate journal pages.
	if !active && present && serviceStamp(f.End) == old.EvidenceAt && f.Rule != servicesignals.FileReview {
		return nil
	}
	fresh := !active
	issue := serviceIncident{Profile: f.Profile, Minimum: f.Minimum, Example: example, Service: sid, Rule: f.Rule, Subject: f.Subject, Route: f.Route, Severity: f.Severity,
		Confidence: f.Confidence, Status: "open", Reason: f.Reason, Next: f.Next, Count: f.Count,
		Started: serviceStamp(f.End), EvidenceAt: serviceStamp(f.End), Truncated: truncated}
	var c model.Case
	if fresh {
		issue.ID = "case-" + hash(encode([]string{w, sid, f.Rule, f.Subject, issue.EvidenceAt, f.Trigger}))[:24]
		c = model.Case{ID: issue.ID, Workspace: w, Source: serviceid.Source, Host: sid, Version: 1, Disposition: "open", Notes: []string{}}
	} else {
		issue.ID, issue.Started = old.ID, old.Started
		if f.Rule == servicesignals.FileReview {
			issue.Count = old.Count
			if f.Active {
				issue.Count++
			}
		}
		c, err = caseByID(tx, w, issue.ID)
		if err != nil {
			return err
		}
	}

	// Retain both halves of linked requests, any explicit deployment and
	// a bounded sample of the surrounding timeline. The trigger is mandatory.
	selected, clipped := retainedFinding(f, ev)
	issue.Truncated = issue.Truncated || clipped
	if !clipped && (f.Rule == servicesignals.AuthDenials || f.Rule == servicesignals.APIErrors) {
		for i := len(ev) - 1; i >= 0 && len(selected) < signalEvidence; i-- {
			e := ev[i]
			at, _ := time.Parse(time.RFC3339Nano, e.TS)
			if at.After(f.Start) && !at.After(f.End) && (e.Kind == "http_request" || e.Kind == "deploy") {
				selected[e.ID] = true
			}
		}
	}
	ids := make([]string, 0, len(selected))
	var first, last, stamp string
	for _, e := range ev {
		if !selected[e.ID] {
			continue
		}
		if first == "" {
			first = e.TS
		}
		if e.ID == f.Trigger {
			stamp = e.Ingested
		}
		last = e.TS
		ids = append(ids, e.ID)
	}
	if len(ids) == 0 || stamp == "" {
		return errServiceMode
	}
	// A late counterpart can confirm or correct an earlier trigger.
	// Record the decision time independently of evidence occurrence time.
	if triggerAt, _ := time.Parse(time.RFC3339Nano, stamp); triggerAt.After(receipt) {
		receipt = triggerAt
	}
	issue.Updated = serviceStamp(receipt)
	if truncated {
		issue.Confidence = "limited"
		issue.Reason += " The evaluation window reached its record limit."
	}
	action := "updated"
	switch {
	case fresh:
		action = "opened"
	case !f.Active:
		if issue.EvidenceAt == old.EvidenceAt {
			action = "corrected"
			issue.Status = "superseded"
			issue.Reason += " Late evidence changed the original assessment."
			c.Superseded = true
		} else {
			action = "recovered"
			issue.Status = "recovered"
		}
		// Preserve original evidence, decisions and trigger. Recovery is an
		// observation distinct from the analyst's disposition.
		issue.Severity = "low"
		issue.Next = "Review the new observations before closing the case."
	}
	previous := c.EventIDs
	if f.Active {
		weight := 60
		if issue.Severity == "medium" {
			weight = 35
		}
		rule, ok := servicesignals.Definition(f.Rule)
		if !ok {
			return errServiceMode
		}
		digest := hash(encode(rule))
		if f.Profile != "" {
			digest = hash(encode([]any{rule, f.Profile, f.Minimum}))
		}
		a := model.Alert{ID: "alert-" + hash(encode([]string{issue.ID, f.Trigger}))[:24], EventID: f.Trigger,
			RuleID: f.Rule, Revision: rule.Revision, RuleDigest: digest, Confidence: issue.Confidence,
			Weight: weight, Reason: issue.Reason, Recommended: issue.Next, EvidenceIDs: ids}
		if !fresh && c.Start == first && c.End == last && slices.Equal(c.EventIDs, ids) && encode(c.Alerts) == encode([]model.Alert{a}) {
			if f.Rule != servicesignals.APIErrors {
				return nil
			}
			// A rounded p95 in a reason can stay unchanged while the
			// precise aggregate outside the retained sample changes.
			previous, sampled, err := recordedComparison(ctx, tx, &c)
			if err != nil {
				return err
			}
			if previous != nil && sampled == issue.Truncated && encode(previous) == encode(f.Comparison) {
				return nil
			}
		}
		c.Start, c.End, c.EventIDs, c.Alerts = first, last, ids, []model.Alert{a}
	} else {
		for i := range c.Alerts {
			c.Alerts[i].Weight = 0
			c.Alerts[i].Recommended = issue.Next
		}
	}
	if !fresh {
		c.Version++
	}
	if _, err = tx.Exec(`INSERT INTO incidents(w,id,version,data) VALUES(?,?,?,?)
        ON CONFLICT(w,id) DO UPDATE SET version=excluded.version,data=excluded.data`, w, c.ID, c.Version, encode(c)); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO service_cases(w,sid,id,rule,route,info) VALUES(?,?,?,?,?,?)
        ON CONFLICT(w,id) DO UPDATE SET info=excluded.info`, w, sid, issue.ID, issue.Rule, issue.Route, encode(issue)); err != nil {
		return err
	}
	if err = updateServiceLinks(tx, w, issue.ID, previous, c.EventIDs); err != nil {
		return err
	}
	// Persist earlier references as well as the current case. A later
	// correction must never make a prior decision's evidence disposable.
	if _, err = tx.Exec(`INSERT INTO service_evidence(w,sid,id)
        SELECT ?1,?2,value FROM json_each(?3) WHERE true ON CONFLICT(w,id) DO NOTHING`,
		w, sid, encode(slices.Concat(previous, ids))); err != nil {
		return err
	}
	details := obj{"reason": issue.Reason, "count": issue.Count, "severity": issue.Severity, "event_id": f.Trigger, "rule_profile": f.Profile, "minimum": f.Minimum}
	if f.Active && f.Rule == servicesignals.APIErrors {
		if f.Comparison == nil || !f.Comparison.Valid(f.Minimum, signalRows) {
			return errServiceMode
		}
		details["api_digest"] = apiAssessmentDigest(&c, f.Comparison, f.Minimum, issue.Truncated)
		details["api"] = f.Comparison
		details["sampled"] = issue.Truncated
	}
	if _, err = tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
        VALUES(?,?,?,?,'service-rules',?,?)`, w, sid, issue.ID, issue.Updated, action, encode(details)); err != nil {
		return err
	}
	if fresh || action == "recovered" {
		kind := "incident"
		if !fresh {
			kind = "recovery"
		}
		key := hash(encode([]string{issue.ID, kind}))
		return servicenotify.Enqueue(tx, s.services.Receivers, w, sid, servicenotify.Message{
			Key: key, CaseID: issue.ID, Kind: kind, Rule: issue.Rule, Route: issue.Route, Severity: issue.Severity,
		})
	}
	return nil
}

func serviceIssues(ctx context.Context, tx *sql.Tx, w, sid, id string, limit int) ([]serviceIncident, error) {
	query := `SELECT info FROM service_cases WHERE w=? AND sid=?`
	args := []any{w, sid}
	if id != "" {
		query += " AND id=?"
		args = append(args, id)
	}
	issues, err := readRowsContext[serviceIncident](ctx, tx, query+` ORDER BY json_extract(info,'$.evidence_at') DESC,id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	cs := make([]model.Case, len(issues))
	for i, row := range issues {
		cs[i], err = caseByID(tx, w, row.ID)
		if err != nil {
			return nil, err
		}
		if cs[i].Host != sid || row.Service != sid {
			return nil, errServiceMode
		}
	}
	if u := sessionFor(ctx); u.db != nil && len(cs) > 0 {
		cs, err = team.LiveReads(ctx, u.db, u.actor, cs)
		if err != nil {
			return nil, err
		}
	}
	for i := range cs {
		issues[i].Case = &cs[i]
		if cs[i].Disposition == "closed" || cs[i].Disposition == "benign" {
			issues[i].Status = "closed"
		}
	}
	return issues, nil
}

func serviceIssue(ctx context.Context, tx *sql.Tx, w, sid, id string) (serviceIncident, error) {
	if id == "" {
		return serviceIncident{}, sql.ErrNoRows
	}
	result, err := serviceIssues(ctx, tx, w, sid, id, 1)
	if err != nil {
		return serviceIncident{}, err
	}
	if len(result) != 1 {
		return serviceIncident{}, sql.ErrNoRows
	}
	return result[0], nil
}
