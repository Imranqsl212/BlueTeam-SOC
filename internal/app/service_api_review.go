package app

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
)

// The timestamps, status and latency describe the counted side of a
// retained observation. Paired records keep both IDs but have only one dot.
type apiObservation struct {
	TS        string  `json:"ts"`
	Status    int     `json:"status"`
	LatencyMS float64 `json:"latency_ms"`
	ProxyID   string  `json:"proxy_id,omitempty"`
	AppID     string  `json:"app_id,omitempty"`
}

type apiDeployment struct {
	TS      string `json:"ts"`
	EventID string `json:"event_id"`
}

type apiReview struct {
	Route       string                        `json:"route"`
	Partial     bool                          `json:"partial"`
	Requests    []apiObservation              `json:"requests"`
	Deployments []apiDeployment               `json:"deployments"`
	Comparison  *servicesignals.APIComparison `json:"comparison,omitempty"`
}

// Open, update and resolve share a case ID. The last positive assessment
// owns the evidence still cited by the case even after a late correction
// or recovery. Never infer baseline values by parsing a human explanation.
func recordedComparison(ctx context.Context, tx *sql.Tx, c *model.Case) (*servicesignals.APIComparison, bool, error) {
	var data string
	err := tx.QueryRowContext(ctx, `SELECT details FROM service_history
        WHERE w=? AND sid=? AND case_id=? AND actor='service-rules'
        AND action IN ('opened','updated') ORDER BY seq DESC LIMIT 1`,
		c.Workspace, c.Host, c.ID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return decodeAssessment(data, c)
}

// Keep one digest of the assessment and its retained references. This is
// an integrity check for a local copy, not an operator signature. Case
// assignment, notes and disposition are independent of the assessment.
func apiAssessmentDigest(c *model.Case, v *servicesignals.APIComparison, minimum int, sampled bool) string {
	trigger := c.Alerts[0]
	return hash(encode([]any{"api-assessment/1", c.Workspace, c.Host, c.ID, trigger.RuleID,
		trigger.RuleDigest, trigger.EventID, trigger.Reason, c.EventIDs, minimum, sampled, v}))
}

func decodeAssessment(data string, c *model.Case) (*servicesignals.APIComparison, bool, error) {
	var record struct {
		Digest     string                        `json:"api_digest"`
		Comparison *servicesignals.APIComparison `json:"api"`
		Trigger    string                        `json:"event_id"`
		Reason     string                        `json:"reason"`
		Minimum    int                           `json:"minimum"`
		Count      int                           `json:"count"`
		Sampled    bool                          `json:"sampled"`
	}
	if decode(data, &record) != nil || len(c.Alerts) != 1 || c.Alerts[0].RuleID != servicesignals.APIErrors {
		return nil, false, errServiceMode
	}
	v := record.Comparison
	if v == nil && record.Digest == "" {
		// Older cases can show the retained points, without a comparison.
		return nil, true, nil
	}
	trigger := c.Alerts[0]
	if v == nil || !v.Valid(record.Minimum, signalRows) || record.Trigger != trigger.EventID ||
		record.Digest != apiAssessmentDigest(c, v, record.Minimum, record.Sampled) ||
		record.Reason != trigger.Reason || record.Count != v.Current.Requests {
		return nil, false, errServiceMode
	}
	return v, record.Sampled, nil
}

func matchesMinute(requests []serviceinput.Request, route string, end time.Time, expected servicesignals.APIMinute) bool {
	// Summarize uses [from, until). Detection uses (start, end].
	until := end.Add(time.Nanosecond)
	m, _ := servicesignals.Summarize(requests, until.Add(-time.Minute), until, route, 1)
	return m.Requests == expected.Requests && m.Errors == expected.Errors && m.P95 == expected.P95MS
}

// The caller has already verified every event against the case, actor,
// workspace and service. Do not expand the sample with a newer live query.
func reviewAPI(ctx context.Context, tx *sql.Tx, issue serviceIncident, events []model.Event, requests []serviceinput.Request) (*apiReview, error) {
	recorded, partial, err := recordedComparison(ctx, tx, issue.Case)
	if err != nil {
		return nil, err
	}
	out := &apiReview{Route: issue.Route, Partial: partial, Comparison: recorded, Requests: []apiObservation{}, Deployments: []apiDeployment{}}
	for _, r := range requests {
		if r.Route != issue.Route {
			continue
		}
		if r.Confidence != "paired" {
			out.Partial = true
		}
		if r.Counted {
			out.Requests = append(out.Requests, apiObservation{TS: r.TS, Status: r.Status, LatencyMS: r.LatencyMS, ProxyID: r.ProxyID, AppID: r.AppID})
		}
	}
	for _, e := range events {
		if e.Kind == "deploy" {
			out.Deployments = append(out.Deployments, apiDeployment{TS: e.TS, EventID: e.ID})
		}
	}
	if recorded != nil && !out.Partial {
		end := recorded.End
		if !matchesMinute(requests, issue.Route, end, recorded.Current) ||
			recorded.Previous != nil && !matchesMinute(requests, issue.Route, end.Add(-time.Minute), *recorded.Previous) {
			// The bounded case sample can omit ambiguous or late counterparts.
			out.Partial = true
		}
	}
	return out, nil
}

// Keep complete pairs at a sample boundary. Replaying just the app half
// would present an internal latency as the time observed by the gateway.
// Only the overflow path needs the additional correlation pass.
func retainedFinding(f servicesignals.Finding, events []model.Event) (map[string]bool, bool) {
	linked := map[string]string{}
	if len(f.Evidence) > signalEvidence && (f.Rule == servicesignals.APIErrors || f.Rule == servicesignals.AuthDenials) {
		for _, r := range serviceinput.Correlate(events) {
			if r.Route == f.Route && r.Confidence == "paired" {
				linked[r.ProxyID], linked[r.AppID] = r.AppID, r.ProxyID
			}
		}
	}
	selected := map[string]bool{f.Trigger: true}
	if pair := linked[f.Trigger]; pair != "" {
		selected[pair] = true
	}
	clipped := false
	for i := len(f.Evidence) - 1; i >= 0; i-- {
		id := f.Evidence[i]
		if selected[id] {
			continue
		}
		pair := linked[id]
		if len(selected) >= signalEvidence || pair != "" && len(selected)+2 > signalEvidence {
			clipped = true
			continue
		}
		selected[id] = true
		if pair != "" {
			selected[pair] = true
		}
	}
	return selected, clipped
}
