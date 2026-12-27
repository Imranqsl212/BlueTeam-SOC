package app

import (
	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
)

// Each test compares the proposed rule to its own frozen revision. Keep
// these explanations separate from the selected history and its volumes.
type impactTest struct {
	Result
	CaseID      string              `json:"case_id"`
	Route       string              `json:"route,omitempty"`
	Status      string              `json:"status"`
	Required    int                 `json:"required"`
	Excluded    int                 `json:"excluded"`
	Snapshot    string              `json:"snapshot"`
	BaseDigest  string              `json:"base_digest"`
	Limitations []string            `json:"limitations"`
	Changes     []ruleimpact.Change `json:"changes"`
}

func frozenImpact(t Test, ev []model.Event, service string, r ruleimpact.Report, remaining *int) impactTest {
	result := impactTest{
		Result: Result{
			ID: t.ID, Pass: r.Status == ruleimpact.Pass, Matches: []string{},
			Missed: []string{}, Unexpected: []string{},
		},
		CaseID: t.CaseID, Status: r.Status, Required: len(t.Positive), Excluded: len(t.Negative),
		Snapshot: r.Snapshot, BaseDigest: r.BaseDigest, Limitations: r.Limitations,
		Changes: []ruleimpact.Change{},
	}
	if service != "" {
		result.Route = requiredRoute(ev, t.Positive)
	}
	if len(r.Missed)+len(r.Unexpected) == 0 {
		return result
	}
	violations := make(map[string]bool, len(r.Missed)+len(r.Unexpected))
	for _, id := range r.Missed {
		violations[id] = true
	}
	for _, id := range r.Unexpected {
		violations[id] = false
	}
	for _, change := range r.Changes {
		missed, ok := violations[change.ID]
		if !ok {
			continue
		}
		// Share one budget across the whole inventory. Keep each ID and
		// its explanation together, even on an incomplete comparison.
		cost := len(encode(change.ID)) + len(encode(change)) + 2
		if cost > *remaining {
			*remaining = -1
			result.Status, result.Pass = ruleimpact.InsufficientData, false
			result.Limitations = append(result.Limitations, "test_detail_limit")
			break
		}
		*remaining -= cost
		if missed {
			result.Missed = append(result.Missed, change.ID)
		} else {
			result.Unexpected = append(result.Unexpected, change.ID)
		}
		result.Changes = append(result.Changes, change)
	}
	return result
}

// A single route label is accurate only for a homogeneous set of required
// service observations. Never use an arbitrary request path as a fallback.
func requiredRoute(events []model.Event, positive []string) string {
	ids := make(map[string]bool, len(positive))
	for _, id := range positive {
		ids[id] = true
	}
	var route string
	for _, e := range events {
		if !ids[e.ID] {
			continue
		}
		v, _ := e.Attrs["route"].(string)
		if v == "" || route != "" && v != route {
			return ""
		}
		route = v
		delete(ids, e.ID)
	}
	if len(ids) > 0 {
		return ""
	}
	return route
}
