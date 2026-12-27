package bundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

var (
	requestLabel = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errHTTPCase  = errors.New("expected one reviewed service HTTP case with supported application and gateway observations")
	errHTTPRule  = errors.New("portable service rules require app/1 with optional authentication outcome or nginx/1 narrowed to one route and 5xx responses")
)

func outcome(s string) bool {
	switch s {
	case "success", "denied", "admin_success", "role_changed":
		return true
	}
	return false
}

// This allowlist is intentionally independent of the local detector grammar.
// Rebuild either an application filter or the exact gateway regression pair.
// Never copy rule metadata, private routes or arbitrary predicate values.
func (a aliases) portableHTTPRule(r *detect.Rule, candidate bool) (*detect.Rule, string, error) {
	if len(r.Techniques) != 0 {
		return nil, "", errHTTPRule
	}
	tr := r.Eval(model.Event{Kind: "http_request", Product: serviceinput.Product})
	var reader, auth, route, class string
	for _, p := range tr.Predicates {
		if p.Op != "equals" || p.MatchedIndex != nil {
			return nil, "", errHTTPRule
		}
		switch p.Field {
		case "reader":
			reader = p.Expected
		case "auth":
			auth = p.Expected
		case "route":
			route = p.Expected
		case "http_status_class":
			class = p.Expected
		default:
			return nil, "", errHTTPRule
		}
	}
	if reader == "nginx/1" {
		text := `title: Portable gateway filter
id: portable-service-gateway
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        reader: nginx/1
`
		if candidate {
			if len(tr.Predicates) != 3 || !serviceinput.ValidRoute(route) || class != "5xx" {
				return nil, "", errHTTPRule
			}
			// serviceRow uses this same case-local route mapping.
			text += "        route: '/" + a.name("route", route) + "'\n        http_status_class: '5xx'\n"
		} else if len(tr.Predicates) != 1 {
			return nil, "", errHTTPRule
		}
		return r, text + "    condition: selection\n", nil
	}
	if reader != "app/1" || route != "" || class != "" || auth != "" && !outcome(auth) {
		return nil, "", errHTTPRule
	}
	text := `title: Portable application filter
id: portable-service-auth
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        reader: app/1
`
	if auth != "" {
		text += "        auth: " + auth + "\n"
	}
	return r, text + "    condition: selection\n", nil
}

func (a aliases) requestID(raw string) string {
	if raw == "" {
		return ""
	}
	if a["request"] == nil {
		a["request"] = map[string]string{}
	}
	if a["request"][raw] == "" {
		a["request"][raw] = fmt.Sprintf("%032x", len(a["request"])+1)
	}
	return a["request"][raw]
}

func decimal(anyValue any) (float64, bool) {
	var n float64
	switch v := anyValue.(type) {
	case int:
		n = float64(v)
	case float64:
		n = v
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		n = f
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

func (a aliases) serviceRow(e model.Event, id, environment string) (row, error) {
	attr := func(k string) string { v, _ := e.Attrs[k].(string); return v }
	if e.Product != serviceinput.Product || e.Source != serviceid.Source && e.Source != source || e.Host != attr("service") ||
		e.User != "" || e.Proc != "" || e.Parent != "" || !serviceid.Valid(environment) || environment != attr("environment") ||
		!serviceid.Valid(attr("source_id")) || attr("resource") == "" {
		return row{}, errHTTPCase
	}
	reader, input := attr("reader"), attr("source_id")
	if reader != "app/1" && reader != "nginx/1" {
		return row{}, errHTTPCase
	}
	alias := input
	switch input {
	case "example-app", "example-nginx":
		if reader != strings.TrimPrefix(input, "example-")+"/1" {
			return row{}, errHTTPCase
		}
	default:
		alias = a.name("input", input)
	}
	clean := row{ID: id, TS: e.TS, Kind: e.Kind, Product: serviceinput.Product, Attrs: map[string]string{
		"service": "host-1", "environment": "environment-1", "reader": reader,
		"source_id": alias, "resource": a.name("resource", attr("resource")),
	}}
	if e.Kind == "deploy" && reader == "app/1" {
		return clean, nil
	}
	if e.Kind != "http_request" || !serviceinput.ValidRoute(attr("route")) {
		return row{}, errHTTPCase
	}
	switch method := attr("method"); method {
	case "GET", "POST", "PUT", "PATCH", "OPTIONS", "DELETE", "HEAD", "TRACE", "CONNECT":
		clean.Attrs["method"] = method
	default:
		return row{}, errHTTPCase
	}
	clean.Attrs["route"] = "/" + a.name("route", attr("route"))
	status, ok := decimal(e.Attrs["status"])
	ms, numeric := decimal(e.Attrs["latency_ms"])
	if !ok || status < 100 || status > 599 || status != math.Trunc(status) || !numeric || ms < 0 || ms > 86400000 {
		return row{}, errHTTPCase
	}
	// Wire attributes are canonical strings in all v2 cases. On read the
	// two numeric service fields recover their precise JSON number types.
	clean.Attrs["status"] = strconv.Itoa(int(status))
	clean.Attrs["latency_ms"] = strconv.FormatFloat(ms, 'f', -1, 64)
	if _, present := e.Attrs["request_id"]; present {
		if !requestLabel.MatchString(attr("request_id")) {
			return row{}, errHTTPCase
		}
		clean.Attrs["request_id"] = a.requestID(attr("request_id"))
	}
	if _, present := e.Attrs["auth"]; present {
		if reader != "app/1" || !outcome(attr("auth")) {
			return row{}, errHTTPCase
		}
		clean.Attrs["auth"] = attr("auth")
	}
	if _, present := e.Attrs["decision"]; present {
		if reader != "nginx/1" {
			return row{}, errHTTPCase
		}
		switch decision := attr("decision"); decision {
		case "PASSED", "DELAYED", "REJECTED", "DELAYED_DRY_RUN", "REJECTED_DRY_RUN":
			clean.Attrs["decision"] = decision
		default:
			return row{}, errHTTPCase
		}
	}
	return clean, nil
}

// Preserve all pairings, ambiguous projections and the counted denominator.
// The two observations of a trusted request receive the same new request ID.
func (a aliases) preservesHTTP(original, clean []model.Event, ids map[string]string) bool {
	before := serviceinput.Correlate(original)
	after := serviceinput.Correlate(clean)
	return len(before) > 0 && slices.EqualFunc(before, after, func(x, y serviceinput.Request) bool {
		x.Workspace, x.Service, x.Environment = "portable", "host-1", "environment-1"
		x.RequestID = a["request"][x.RequestID]
		x.Route = "/" + a["route"][x.Route]
		x.ProxyID, x.AppID = ids[x.ProxyID], ids[x.AppID]
		return x == y
	})
}
