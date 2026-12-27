package servicesignals

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

const (
	Availability      = "availability_failed"
	AuthDenials       = "auth_denials"
	AdminChange       = "admin_change"
	APIErrors         = "api_errors"
	Stopped           = "service_stopped"
	FileReview        = "file_review"
	Unexpected        = "unexpected_process"
	Lost              = "visibility_lost"
	CloudChange       = "cloud_change"
	ContainerRestarts = "container_restarts"
)

// Minimums can suppress a small sample. Ratios, time windows, paired
// outcomes, the independent latency branch and recovery remain fixed.
type Minimums struct {
	Denied int `json:"min_denied"`
	Errors int `json:"min_errors"`
}

func StandardMinimums() Minimums { return Minimums{Denied: 4, Errors: 3} }

func (m Minimums) Valid() bool {
	base := StandardMinimums()
	return m.Denied >= base.Denied && m.Denied <= 20 && m.Errors >= base.Errors && m.Errors <= 20
}

type Scope struct {
	Minimums          Minimums
	Profile           string
	Workspace         string
	Service           string
	Environment       string
	ExpectedProcesses map[string][]string
}

// A negative observation can resolve a previous finding only when there
// is enough new evidence. In particular, missing logs never imply recovery.
type Finding struct {
	Rule, Subject, Route string
	Profile              string
	Minimum              int
	Severity, Confidence string
	Reason, Next         string
	Start, End           time.Time
	Count                int
	Active, Conclusive   bool
	Trigger              string
	Evidence             []string
	Comparison           *APIComparison
}

func attr(e model.Event, k string) string {
	v, _ := e.Attrs[k].(string)
	return v
}

func (s Scope) contains(e model.Event) bool {
	return e.Workspace == s.Workspace && e.Host == s.Service && e.Product == serviceinput.Product &&
		attr(e, "environment") == s.Environment && attr(e, "service") == s.Service && attr(e, "source_id") != ""
}

func record(rule, subject, severity, reason, next string, e model.Event, at time.Time) Finding {
	return Finding{Rule: rule, Subject: subject, Severity: severity, Confidence: "direct", Reason: reason, Next: next, Start: at, End: at,
		Count: 1, Active: true, Conclusive: true, Trigger: e.ID, Evidence: []string{e.ID}}
}

// Evaluate groups records within one explicitly selected service. Input
// time, not arrival order, decides the latest service or reader state.
func Evaluate(s Scope, events []model.Event) []Finding {
	type key struct{ rule, subject string }
	direct := map[key]Finding{}
	keep := func(f Finding) {
		k := key{f.Rule, f.Subject}
		previous, ok := direct[k]
		if !ok || f.End.After(previous.End) || f.End.Equal(previous.End) && f.Trigger > previous.Trigger {
			direct[k] = f
		}
	}
	var traffic, deployments []model.Event
	checks := map[string][]availabilityPoint{}
	files := map[string]filePoint{}
	restarts := map[string][]restart{}
	for _, e := range events {
		if !s.contains(e) {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil {
			continue
		}
		at := t.UTC()
		source := attr(e, "source_id")
		switch e.Kind {
		case "http_request":
			traffic = append(traffic, e)
		case "deploy":
			deployments = append(deployments, e)
		case "availability":
			if a, ok := serviceinput.ReadAvailability(e); ok {
				k := source + "/" + attr(e, "resource")
				checks[k] = append(checks[k], availabilityPoint{at, e.ID, a.Outcome == "up"})
			}
		case "file_check":
			if label, result, ok := serviceinput.ReadFileResult(e); ok {
				subject := source + "/" + label
				point := filePoint{at: at, id: e.ID, result: result}
				if previous, found := files[subject]; !found || point.after(previous) {
					files[subject] = point
				}
			}
		case "cloud_management":
			readOnly, known := e.Attrs["read_only"].(bool)
			resource, action := attr(e, "resource_ref"), attr(e, "action")
			if known && !readOnly && resource != "" && action != "" && attr(e, "outcome") == "unconfirmed" {
				f := record(CloudChange, source+"/"+resource+"/"+action, "medium",
					"The cloud audit log records a management request marked as a write for one resource. Its effect is unconfirmed.",
					"Check the recorded action, change ticket, identity and actual resource state with the cloud owner.", e, at)
				f.Confidence = "requested"
				keep(f)
			}
		case "container_restart":
			if ref := attr(e, "container_ref"); ref != "" && attr(e, "action") == "restart" {
				k := source + "/" + ref
				restarts[k] = append(restarts[k], restart{at, e.ID})
			}
		case "service_stop", "service_failed", "service_start":
			unit := attr(e, "unit")
			if unit == "" {
				continue
			}
			f := record(Stopped, source+"/"+unit, "medium", "The selected Linux unit reported a stop.", "Check the service owner, maintenance window and restart status.", e, at)
			if e.Kind == "service_failed" {
				f.Reason = "The selected Linux unit reported a failure."
			}
			if e.Kind == "service_start" {
				f.Active = false
				f.Reason = "The same unit reported a subsequent start. Application availability still needs an independent check."
			}
			keep(f)
		case "process_start", "process_observed":
			if p := attr(e, "process"); p != "" && len(s.ExpectedProcesses[source]) > 0 && !slices.Contains(s.ExpectedProcesses[source], p) {
				keep(record(Unexpected, source+"/"+p, "medium", "An observed process name falls outside the approved profile.", "Confirm the package and service owner on the authorized node.", e, at))
			}
		case "reader_status":
			if state := attr(e, "state"); state == "offline" || state == "restored" {
				f := record(Lost, source, "medium", "A configured reader stopped supplying evidence.", "Review the last successful check and the reader state before drawing conclusions about traffic.", e, at)
				if state == "restored" {
					f.Active = false
					f.Reason = "The same reader resumed. Check the gap for missing evidence."
				}
				keep(f)
			}
		}
		if outcome := attr(e, "auth"); (outcome == "admin_success" || outcome == "role_changed") && (e.Kind == "http_request" || e.Kind == "login") {
			f := record(AdminChange, source+"/"+outcome, "high", "The source explicitly recorded an administrative sign-in or a role change.", "Check the change record and confirm it with the service owner. A successful response alone cannot identify a sign-in.", e, at)
			f.Route = attr(e, "route")
			f.Subject += "/" + f.Route
			keep(f)
		}
	}
	for subject, point := range files {
		keep(point.finding(subject))
	}
	for key, series := range checks {
		if f, ok := lastCheck(key, series); ok {
			keep(f)
		}
	}
	for subject, events := range restarts {
		if f, ok := restartBurst(subject, events); ok {
			keep(f)
		}
	}
	grouped := map[string][]serviceinput.Request{}
	for _, r := range serviceinput.Correlate(traffic) {
		if r.Counted {
			grouped[r.Route] = append(grouped[r.Route], r)
		}
	}
	if !s.Minimums.Valid() {
		s.Minimums, s.Profile = StandardMinimums(), ""
	}
	for route, requests := range grouped {
		for _, f := range evaluateRoute(s, route, requests, deployments) {
			keep(f)
		}
	}
	out := make([]Finding, 0, len(direct))
	for _, f := range direct {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Finding) int { return cmp.Or(cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Subject, b.Subject)) })
	return out
}

type interval struct {
	count, denied, success, errors, paired int
	latency                                []float64
	ids                                    []string
	last, refusal, failure                 string
}

func (v *interval) add(r serviceinput.Request) {
	v.count++
	v.latency = append(v.latency, r.LatencyMS)
	if r.ProxyID != "" {
		v.ids = append(v.ids, r.ProxyID)
	}
	if r.AppID != "" {
		v.ids = append(v.ids, r.AppID)
	}
	v.last = cmp.Or(r.ProxyID, r.AppID)
	if r.Confidence == "paired" {
		v.paired++
	}
	if denial(r) {
		v.denied++
		v.refusal = r.AppID
	}
	if r.Status >= 500 {
		v.errors++
		v.failure = v.last
	}
	if r.Status >= 200 && r.Status < 300 {
		v.success++
	}
}

// Compare adjacent, equally long event-time intervals. Without a usable
// baseline the explanation states the observed level instead of claiming a rise.
func evaluateRoute(s Scope, route string, reqs []serviceinput.Request, deployments []model.Event) []Finding {
	if len(reqs) == 0 {
		return nil
	}
	end, _ := time.Parse(time.RFC3339Nano, reqs[len(reqs)-1].TS)
	start := end.Add(-time.Minute)
	prev := start.Add(-time.Minute)
	var a, b interval
	for _, r := range reqs {
		t, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || t.After(end) {
			continue
		}
		if t.After(start) {
			b.add(r)
		} else if t.After(prev) {
			a.add(r)
		}
	}
	if b.count == 0 {
		return nil
	}
	var deploymentID string
	var deploymentTime time.Time
	for _, e := range deployments {
		if t, err := time.Parse(time.RFC3339Nano, e.TS); err == nil && t.After(prev) && !t.After(end) && t.After(deploymentTime) {
			deploymentID = e.ID
			deploymentTime = t
		}
	}
	evidence := b.ids
	if deploymentID != "" {
		evidence = append(evidence, deploymentID)
	}
	base := Finding{Route: route, Subject: route, Start: start, End: end, Count: b.count, Evidence: evidence, Trigger: b.last}
	auth := base
	auth.Rule, auth.Severity, auth.Confidence = AuthDenials, "high", "paired"
	auth.Next = "Review the application outcomes and any recent change with the owner. The cause is unknown."
	hasBaseline := a.paired >= 5
	rose := !hasBaseline || 4*(b.denied*a.count-a.denied*b.count) >= b.count*a.count
	auth.Minimum, auth.Profile = s.Minimums.Denied, s.Profile
	auth.Active = b.count >= 5 && b.denied >= auth.Minimum && b.denied*2 >= b.count && rose
	auth.Conclusive = auth.Active || b.paired >= 5 && b.denied*2 < b.count
	auth.Reason = fmt.Sprintf("The application and proxy confirm %d refusals among %d requests to this route in 60 seconds.", b.denied, b.count)
	if hasBaseline {
		auth.Reason += fmt.Sprintf(" The preceding minute had %d of %d.", a.denied, a.count)
	} else {
		auth.Reason += " Too little paired history to establish a baseline."
	}
	if auth.Active {
		auth.Trigger = b.refusal
	}
	if deploymentID != "" {
		auth.Severity = "medium"
		auth.Reason += " A deployment was recorded nearby. Check for a change in normal behavior."
	}
	api := base
	api.Rule, api.Severity, api.Confidence = APIErrors, "medium", "observed"
	api.Minimum, api.Profile = s.Minimums.Errors, s.Profile
	comparison := compareAPI(end, a, b, api.Minimum)
	latency := comparison.Current.P95MS
	api.Active = b.count >= 5 && (comparison.ErrorsMet || comparison.LatencyMet)
	api.Conclusive = api.Active || b.count >= 5 && b.success*10 >= 9*b.count && latency < 1000
	if api.Active {
		api.Comparison = &comparison
		if comparison.Previous != nil {
			// The case sampler selects from the end, preserving priority
			// for the triggering minute and the nearby deployment.
			api.Evidence = slices.Concat(a.ids, api.Evidence)
		}
		if comparison.ErrorsMet {
			api.Trigger = b.failure
		}
	}
	api.Reason = fmt.Sprintf("Availability signal. %d of %d requests returned 5xx. The 95th percentile was %.1f ms over 60 seconds.", b.errors, b.count, latency)
	if comparison.Previous != nil {
		api.Reason += fmt.Sprintf(" The previous minute had %d of %d and %.1f ms.", a.errors, a.count, comparison.Previous.P95MS)
	} else {
		api.Reason += " Limited prior traffic."
	}
	if deploymentID != "" {
		api.Reason += " A recent deployment is a possible explanation."
	}
	api.Next = "Check upstream health and recent deployments. These measurements alone do not establish a security incident."
	return []Finding{auth, api}
}
