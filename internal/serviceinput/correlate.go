package serviceinput

import (
	"cmp"
	"slices"
	"time"

	"bluesoc/internal/model"
)

// Request retains both pieces of evidence when linking a proxy to an app.
// The proxy supplies the status, latency and decision the client experienced.
// Only an explicit application outcome can populate Auth.
type Request struct {
	Workspace   string  `json:"workspace"`
	Service     string  `json:"service"`
	Environment string  `json:"environment"`
	TS          string  `json:"ts"`
	RequestID   string  `json:"request_id,omitempty"`
	Method      string  `json:"method"`
	Route       string  `json:"route"`
	Status      int     `json:"status"`
	LatencyMS   float64 `json:"latency_ms"`
	Decision    string  `json:"decision,omitempty"`
	Auth        string  `json:"auth,omitempty"`
	Confidence  string  `json:"confidence"`
	Reason      string  `json:"reason,omitempty"`
	ProxyID     string  `json:"proxy_id,omitempty"`
	AppID       string  `json:"app_id,omitempty"`
	Counted     bool    `json:"counted"`
	Training    bool    `json:"training,omitempty"`
}

type stream struct {
	workspace, source, service, environment string
	training                                bool
}

type requestKey struct {
	stream
	id string
}

type projection struct {
	Request
	at time.Time
}

func project(e model.Event) (projection, bool) {
	if e.Kind != "http_request" || !inScope(e) {
		return projection{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, e.TS)
	status, ok := number(e.Attrs["status"])
	latency, valid := number(e.Attrs["latency_ms"])
	if err != nil || !ok || status < 100 || status > 599 || status != float64(int(status)) ||
		!valid || latency < 0 || latency > 86400000 {
		return projection{}, false
	}
	r := Request{
		Workspace: e.Workspace, Service: e.Host, Environment: attribute(e, "environment"),
		TS: e.TS, RequestID: attribute(e, "request_id"), Method: attribute(e, "method"),
		Route: attribute(e, "route"), Status: int(status), LatencyMS: latency,
	}
	source := attribute(e, "source_id")
	r.Training = source == "example-nginx" || source == "example-app"
	if !identifier.MatchString(r.RequestID) {
		r.RequestID = ""
	}
	switch attribute(e, "reader") {
	case "nginx/1":
		r.ProxyID, r.Decision = e.ID, attribute(e, "decision")
	case "app/1":
		r.AppID, r.Auth = e.ID, attribute(e, "auth")
	default:
		return projection{}, false
	}
	return projection{r, at}, r.Route != "" && r.Method != ""
}

type candidates struct {
	proxy, app   int
	nProxy, nApp int
}

const maxClockGap = 5 * time.Minute

// A record without a trusted ID can limit a count, never establish a link.
// Scope that uncertainty to the same target and clock range as a possible
// pair. Only targets with a missing ID need an index.
type requestTarget struct {
	stream
	method, route string
}

type proxyClocks struct {
	all, unkeyed []time.Time
}

func nearby(times []time.Time, at time.Time) bool {
	i, _ := slices.BinarySearchFunc(times, at.Add(-maxClockGap), time.Time.Compare)
	return i < len(times) && !times[i].After(at.Add(maxClockGap))
}

func disagreement(proxy, app projection) string {
	switch {
	case proxy.Method != app.Method || proxy.Route != app.Route:
		return "different_request"
	case proxy.at.Sub(app.at).Abs() > maxClockGap:
		return "clock_gap"
	case proxy.Decision == "REJECTED":
		return "gateway_rejected"
	}
	return ""
}

// Correlate links a unique trusted pair only within one workspace, stream,
// service and environment. Input order does not matter. Count only records
// with Counted set. Keep all other projections for explaining uncertainty.
func Correlate(events []model.Event) []Request {
	seen := make(map[requestKey]bool)
	groups := make(map[requestKey]candidates)
	uncertain := make(map[requestTarget]*proxyClocks)
	type observation struct {
		projection
		key requestKey
	}
	var rows []observation
	for _, e := range events {
		r, ok := project(e)
		if !ok {
			continue
		}
		scope := stream{r.Workspace, e.Source, r.Service, r.Environment, r.Training}
		event := requestKey{scope, e.ID}
		if seen[event] {
			continue
		}
		seen[event] = true
		key := requestKey{scope, r.RequestID}
		if r.RequestID == "" {
			target := requestTarget{scope, r.Method, r.Route}
			if uncertain[target] == nil {
				uncertain[target] = new(proxyClocks)
			}
		}
		bucket := groups[key]
		if r.ProxyID != "" {
			bucket.proxy = len(rows)
			bucket.nProxy++
		} else {
			bucket.app = len(rows)
			bucket.nApp++
		}
		groups[key] = bucket
		rows = append(rows, observation{r, key})
	}
	if len(uncertain) > 0 {
		for _, row := range rows {
			if row.ProxyID == "" {
				continue
			}
			if p := uncertain[requestTarget{row.key.stream, row.Method, row.Route}]; p != nil {
				p.all = append(p.all, row.at)
				if row.RequestID == "" {
					p.unkeyed = append(p.unkeyed, row.at)
				}
			}
		}
		for _, p := range uncertain {
			slices.SortFunc(p.all, time.Time.Compare)
			slices.SortFunc(p.unkeyed, time.Time.Compare)
		}
	}
	result := make([]projection, 0, len(rows))
	for _, row := range rows {
		k, r := row.key, row.projection
		bucket := groups[k]
		r.Counted = r.ProxyID != ""
		switch {
		case r.RequestID == "":
			r.Confidence = "untrusted"
			r.Reason = "no_trusted_id"
			p := uncertain[requestTarget{k.stream, r.Method, r.Route}]
			r.Counted = r.Counted || !nearby(p.all, r.at)
		case bucket.nApp > 1 || bucket.nProxy > 1:
			r.Confidence, r.Reason = "ambiguous", "reused_request_id"
		case bucket.nApp == 0:
			r.Confidence = "proxy_only"
		case bucket.nProxy == 0:
			p := uncertain[requestTarget{k.stream, r.Method, r.Route}]
			r.Confidence, r.Counted = "app_only", p == nil || !nearby(p.unkeyed, r.at)
			if !r.Counted {
				r.Reason = "possible_unkeyed_proxy"
			}
		default:
			proxy, app := rows[bucket.proxy].projection, rows[bucket.app].projection
			if reason := disagreement(proxy, app); reason != "" {
				r.Confidence, r.Reason = "ambiguous", reason
			} else if r.ProxyID == "" {
				continue
			} else {
				r.Confidence, r.AppID, r.Auth = "paired", app.AppID, app.Auth
			}
		}
		result = append(result, r)
	}
	slices.SortFunc(result, func(a, b projection) int {
		if n := a.at.Compare(b.at); n != 0 {
			return n
		}
		return cmp.Compare(cmp.Or(a.ProxyID, a.AppID), cmp.Or(b.ProxyID, b.AppID))
	})
	requests := make([]Request, len(result))
	for i := range result {
		requests[i] = result[i].Request
	}
	return requests
}
