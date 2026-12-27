package app

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

const serviceAPIRuleA = `title: Gateway responses
id: 19bd6caa-9c55-48b6-9485-e5f929a18912
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        reader: nginx/1
    condition: selection
`

func gatewayCase(c model.Case) bool {
	return c.Source == serviceid.Source && len(c.Alerts) > 0 && c.Alerts[0].RuleID == servicesignals.APIErrors
}

func serviceAPIFilter(route string) string {
	return strings.Replace(serviceAPIRuleA, "    condition: selection",
		"        route: '"+strings.ReplaceAll(route, "'", "''")+"'\n        http_status_class: 5xx\n    condition: selection", 1)
}

// For a spike the trigger marks the end of the window. It may be a
// successful response. Use gateway statuses from unambiguous pairs only.
func gatewayRegression(issue serviceIncident, rows []model.Event) (regressionGuide, Test, error) {
	denied := func() (regressionGuide, Test, error) {
		return regressionGuide{Reason: "Review a complete set of linked gateway and application records with both 5xx and 2xx responses on this route."}, Test{}, nil
	}
	c := issue.Case
	if !gatewayCase(*c) || issue.Confidence == "limited" {
		return denied()
	}
	positive := map[string]bool{}
	control := false
	for _, pair := range serviceinput.Correlate(rows) {
		if pair.Route != issue.Route || pair.Training != issue.Example {
			continue
		}
		if pair.Confidence != "paired" || !pair.Counted || pair.ProxyID == "" || pair.AppID == "" {
			return denied()
		}
		if pair.Status >= 500 {
			positive[pair.ProxyID] = true
		}
		control = control || pair.Status/100 == 2
	}
	if !control || len(positive) == 0 {
		return denied()
	}
	test := Test{CaseID: c.ID, Rule: serviceAPIFilter(issue.Route), Snapshot: hash(encode(rows))}
	for i, e := range rows {
		if e.Workspace != c.Workspace || e.Host != issue.Service || e.ID != c.EventIDs[i] || trainingEvent(e) != issue.Example {
			return regressionGuide{}, Test{}, errServiceMode
		}
		if positive[e.ID] {
			test.Positive = append(test.Positive, e.ID)
		} else {
			test.Negative = append(test.Negative, e.ID)
		}
	}
	return regressionGuide{
		Available: true, Rule: test.Rule, Wrong: strings.Replace(test.Rule, "http_status_class: 5xx", "http_status_class: 4xx", 1),
		Snapshot: test.Snapshot, Positive: len(test.Positive), Negative: len(test.Negative),
	}, test, nil
}

type regressionGuide struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
	Rule      string `json:"rule"`
	Wrong     string `json:"wrong_rule"`
	Snapshot  string `json:"snapshot"`
	Positive  int    `json:"positive"`
	Negative  int    `json:"negative"`
}

// Build the oracle from a unique pair and the independently recorded status,
// rather than running the candidate rule to generate its own expectations.
// A regression tests the application predicate, not a temporal rate threshold.
func prepareServiceTest(tx *sql.Tx, issue serviceIncident) (regressionGuide, Test, error) {
	unavailable := func(message string) (regressionGuide, Test, error) {
		return regressionGuide{Reason: message}, Test{}, nil
	}
	c := issue.Case
	if issue.Rule == servicesignals.APIErrors && (c == nil || issue.Truncated || c.Superseded) {
		return unavailable("Review a complete set of linked gateway and application records with both 5xx and 2xx responses on this route.")
	}
	if c == nil || issue.Truncated || c.Superseded || (issue.Rule != servicesignals.APIErrors && (issue.Rule != servicesignals.AuthDenials || issue.Confidence != "paired")) {
		return unavailable("Choose an intact case with paired sign-in refusals.")
	}
	rows, err := evidence(tx, *c)
	if err != nil {
		return regressionGuide{}, Test{}, err
	}
	if len(rows) == 0 || len(rows) != len(c.EventIDs) {
		return regressionGuide{}, Test{}, errServiceMode
	}
	if issue.Rule == servicesignals.APIErrors {
		return gatewayRegression(issue, rows)
	}
	positive := make(map[string]bool)
	for _, pair := range serviceinput.Correlate(rows) {
		if pair.Confidence == "paired" && pair.Route == issue.Route && pair.Auth == "denied" &&
			(pair.Status == 401 || pair.Status == 403) && pair.Counted && pair.Training == issue.Example {
			positive[pair.AppID] = true
		}
	}
	frozen := Test{CaseID: c.ID, Rule: serviceRuleB, Snapshot: hash(encode(rows))}
	legitimate := false
	for i, e := range rows {
		if e.Workspace != c.Workspace || e.Host != issue.Service || e.ID != c.EventIDs[i] || trainingEvent(e) != issue.Example {
			return regressionGuide{}, Test{}, errServiceMode
		}
		if positive[e.ID] {
			frozen.Positive = append(frozen.Positive, e.ID)
		} else {
			if e.Kind == "http_request" && e.Attrs["reader"] == "app/1" {
				if e.Attrs["auth"] == "denied" {
					return unavailable("Review unpaired or unrelated denials before freezing an application filter.")
				}
				if e.Attrs["auth"] == "success" && e.Attrs["route"] == issue.Route {
					legitimate = true
				}
			}
			frozen.Negative = append(frozen.Negative, e.ID)
		}
	}
	if len(frozen.Positive) == 0 || !legitimate || len(c.Alerts) == 0 || !slices.Contains(frozen.Positive, c.Alerts[0].EventID) {
		return unavailable("A confirmed refusal and an explicit successful sign-in on the same route are required.")
	}
	return regressionGuide{
		Available: true, Rule: frozen.Rule, Wrong: strings.Replace(frozen.Rule, "auth: denied", "auth: no_match", 1),
		Snapshot: frozen.Snapshot, Positive: len(frozen.Positive), Negative: len(frozen.Negative),
	}, frozen, nil
}

func serviceRegression(tx *sql.Tx, r *http.Request, w, sid, id string) (any, error) {
	actor, role := serviceActor(r.Context())
	if role != "local" && role != "analyst" && !(role == "admin" && sessionFor(r.Context()).db == nil) {
		return nil, team.ErrDenied
	}
	if !oneCase(id) || r.URL.RawQuery != "" {
		return nil, sql.ErrNoRows
	}
	issue, err := serviceIssue(r.Context(), tx, w, sid, id)
	if err != nil {
		return nil, err
	}
	guide, draft, err := prepareServiceTest(tx, issue)
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet {
		return guide, nil
	}
	var snapshot string
	if err := adminBody(r, map[string]any{"snapshot": &snapshot}); err != nil || len(snapshot) != 64 {
		return nil, team.ErrInvalid
	}
	if !guide.Available || snapshot != guide.Snapshot {
		return nil, stale
	}
	saved, err := saveTest(tx, w, draft)
	if err != nil {
		return nil, err
	}
	check, err := rerun(tx, w, saved.ID, "")
	if err != nil {
		return nil, err
	}
	if !check.Pass {
		return nil, errServiceMode
	}
	if err = writeAudit(tx, r, w, "services/regression/"+sid+"/"+saved.ID); err != nil {
		return nil, err
	}
	// A retried save reuses both the test and its associated timeline entry.
	if _, err = tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
      SELECT ?,?,?,?,?,'test_saved',? WHERE NOT EXISTS(
        SELECT 1 FROM service_history WHERE w=? AND sid=? AND case_id=? AND action='test_saved' AND json_extract(details,'$.test')=?)`,
		w, sid, id, now(), actor, encode(obj{"test": saved.ID, "reason": "The reviewed request evidence was saved as a passing regression test."}),
		w, sid, id, saved.ID); err != nil {
		return nil, err
	}
	return obj{"test": saved, "passed": true}, nil
}
