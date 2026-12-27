package bundle

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

const serviceFilterA = `title: private-case-owner
id: private-application-rule
logsource:
    category: http_request
    product: bluesoc-service
detection:
    local:
        reader: app/1
    condition: local
`

func serviceFixture() Case {
	c := Case{A: serviceFilterA, B: strings.Replace(serviceFilterA, "    condition: local", "        auth: denied\n    condition: local", 1)}
	makeEvent := func(id, reader, route, req string, status int) model.Event {
		attrs := map[string]any{"reader": reader + "/1", "source_id": "private-" + reader, "service": "private-shop", "environment": "private-stage",
			"resource": "private-gateway-node", "route": route, "method": "POST", "status": status, "latency_ms": json.Number("2.5"),
			"token": "private-value", "cookie": "private-session", "headers": "private-secret", "source_ip": "private-address",
			"body": "private-body", "original": "private-extra", "command": "private-message"}
		if req != "" {
			attrs["request_id"] = req
		}
		return model.Event{Workspace: "svc-private-company", Source: serviceid.Source, Schema: 1, Product: serviceinput.Product,
			Host: "private-shop", Kind: "http_request", ID: id, TS: "2026-04-03T14:00:10.5Z", Locator: "private-file", Attrs: attrs}
	}
	id := strings.Repeat("f", 32)
	app := makeEvent("private-app-row", "app", "/private-login", id, 401)
	app.Attrs["auth"] = "denied"
	web := makeEvent("private-web-row", "nginx", "/private-login", id, 401)
	web.Attrs["decision"] = "PASSED"
	only := makeEvent("private-only", "nginx", "/private-orders", "", 200)
	other := makeEvent("private-other", "app", "/private-test", "", 200)
	other.Attrs["auth"] = "success"
	c.Events = []model.Event{web, other, app, only}
	c.Positive = []string{app.ID}
	c.Negative = []string{web.ID, only.ID, other.ID}
	return c
}

func TestServiceBundleOnlyApprovedFieldsAndEquivalentRequests(t *testing.T) {
	c := serviceFixture()
	for range 2 {
		data := exported(t, c)
		for _, needle := range []string{"private-", strings.Repeat("f", 32), "cookie", "headers", "token", "source_ip", "original", "body"} {
			if bytes.Contains(data, []byte(needle)) {
				t.Fatal("private content escaped")
			}
		}
		b, err := Open(data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, exported(t, b)) {
			t.Fatal("noncanonical portable service case")
		}
		requests := serviceinput.Correlate(b.Events)
		if len(requests) != 3 {
			t.Fatal(requests)
		}
		counts := map[string]int{}
		for _, p := range requests {
			counts[p.Confidence]++
			if p.LatencyMS != 2.5 || !p.Counted || p.Training {
				t.Fatal(p)
			}
			if p.Confidence == "paired" && (p.Auth != "denied" || p.Status != 401 || p.AppID != b.Positive[0] || !slices.Contains(b.Negative, p.ProxyID)) {
				t.Fatal("lost denial evidence")
			}
		}
		if counts["paired"] != 1 || counts["untrusted"] != 2 {
			t.Fatal(counts)
		}
		slices.Reverse(c.Events)
	}
	if b, err := encodeCase(c, 1); err == nil || b != nil {
		t.Fatal("legacy export accepted service rows")
	}
}

func TestServiceBundleRefusesIncompleteOrChangedScope(t *testing.T) {
	for name, edit := range map[string]func(*Case){
		"overbroad rule":  func(c *Case) { c.B = strings.Replace(c.B, "reader: app/1", "reader|contains: app", 1) },
		"route predicate": func(c *Case) { c.B = strings.Replace(c.B, "reader: app/1", "route: /private-login", 1) },
		"list":            func(c *Case) { c.B = strings.Replace(c.B, "auth: denied", "auth: [denied]", 1) },
		"extra outcome":   func(c *Case) { c.B = strings.Replace(c.B, "auth: denied", "auth: private-marker", 1) },
		"wrong product":   func(c *Case) { c.A = strings.Replace(c.A, serviceinput.Product, "windows", 1) },
		"different rules": func(c *Case) { c.A = strings.Replace(c.A, "private-application-rule", "other", 1) },
		"other stream": func(c *Case) {
			for i := range c.Events {
				c.Events[i].Source = "external"
			}
		},
		"different environment": func(c *Case) { c.Events[0].Attrs["environment"] = "different" },
		"unexpected product":    func(c *Case) { c.Events[0].Product = "windows" },
		"bad event":             func(c *Case) { c.Events[0].Kind = "other" },
		"deployed by gateway":   func(c *Case) { c.Events[0].Kind = "deploy" },
		"wrong reader":          func(c *Case) { c.Events[0].Attrs["reader"] = "app/1" },
		"auth at proxy":         func(c *Case) { c.Events[0].Attrs["auth"] = "success" },
		"bad decision":          func(c *Case) { c.Events[0].Attrs["decision"] = "private-decision" },
		"unapproved auth":       func(c *Case) { c.Events[1].Attrs["auth"] = "private-result" },
		"missing ID type":       func(c *Case) { c.Events[0].Attrs["request_id"] = nil },
		"bad request":           func(c *Case) { c.Events[0].Attrs["request_id"] = "private-id" },
		"bad route":             func(c *Case) { c.Events[0].Attrs["route"] = "/?sensitive=true" },
		"bad method":            func(c *Case) { c.Events[0].Attrs["method"] = "private-method" },
		"status numeric":        func(c *Case) { c.Events[0].Attrs["status"] = "401" },
		"outside status":        func(c *Case) { c.Events[0].Attrs["status"] = 1000 },
		"duration":              func(c *Case) { c.Events[0].Attrs["latency_ms"] = math.Inf(1) },
		"missing scope":         func(c *Case) { delete(c.Events[0].Attrs, "service") },
		"different bucket":      func(c *Case) { c.Events[0].TS = "2026-04-03T13:59:59Z" },
		"example mismatch":      func(c *Case) { c.Events[0].Attrs["source_id"] = "example-app" },
	} {
		t.Run(name, func(t *testing.T) {
			c := serviceFixture()
			edit(&c)
			if data, err := Export(c); err == nil || data != nil {
				t.Fatal("unexpectedly portable")
			}
		})
	}
}

func TestServiceBundleChecksCanonicalValuesAfterManifest(t *testing.T) {
	data := exported(t, serviceFixture())
	for field, value := range map[string]string{
		"method": "private-method", "cookie": "private-cookie", "source_id": "private-reader", "resource": "private-host",
		"route": "/private-route", "status": "401.0", "latency_ms": "2.500", "request_id": strings.Repeat("f", 32),
	} {
		var envelope envelope
		if err := json.Unmarshal(data, &envelope); err != nil {
			t.Fatal(err)
		}
		envelope.Case.Events[0].Attrs[field] = value
		m, err := seal(envelope.Case, currentVersion)
		if err != nil {
			t.Fatal(err)
		}
		envelope.Manifest = m
		raw, err := json.Marshal(envelope)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Open(raw); err == nil {
			t.Fatal("noncanonical field accepted", field)
		}
	}
}

func gatewayFixture() Case {
	c := serviceFixture()
	c.A = strings.Replace(c.A, "reader: app/1", "reader: nginx/1", 1)
	c.B = strings.Replace(c.A, "    condition: local",
		"        route: '/private-login'\n        http_status_class: '5xx'\n    condition: local", 1)
	for _, index := range []int{0, 2, 3} {
		c.Events[index].Attrs["status"] = 502
	}
	// Only the selected gateway response should match. The paired application
	// event and another route have the same status but are counterexamples.
	c.Positive = []string{c.Events[0].ID}
	c.Negative = []string{c.Events[1].ID, c.Events[2].ID, c.Events[3].ID}
	return c
}

func TestPortableGatewayRouteIsSharedAndCanonical(t *testing.T) {
	c := gatewayFixture()
	for range 2 {
		data := exported(t, c)
		if bytes.Contains(data, []byte("private-")) || bytes.Contains(data, []byte(strings.Repeat("f", 32))) {
			t.Fatal("private identity in portable gateway case")
		}
		b, err := Open(data)
		if err != nil || !bytes.Equal(data, exported(t, b)) {
			t.Fatal("gateway case was not canonical")
		}
		n := 0
		for _, e := range b.Events {
			route, _ := e.Attrs["route"].(string)
			if strings.HasPrefix(route, "/route-") && strings.Contains(b.B, "'"+route+"'") {
				n++
			}
		}
		if n != 2 || len(b.Positive) != 1 || len(b.Negative) != 3 || strings.Contains(b.A, "route:") {
			t.Fatal("expected only the selected pair to share the rule alias")
		}
		slices.Reverse(c.Events)
	}
	if raw, err := encodeCase(c, 1); err == nil || raw != nil {
		t.Fatal("legacy version accepted service evidence")
	}
}

func TestPortableGatewayPredicatesStayNarrow(t *testing.T) {
	for name, edit := range map[string]func(*Case){
		"mixed readers": func(c *Case) { c.A = serviceFilterA },
		"mixed candidates": func(c *Case) {
			auth := serviceFixture()
			c.B, c.Positive, c.Negative = auth.B, auth.Positive, auth.Negative
		},
		"qualified base": func(c *Case) { c.A = c.B },
		"broad candidate": func(c *Case) {
			c.B = c.A
			c.Positive = append(c.Positive, c.Negative[2])
			c.Negative = c.Negative[:2]
		},
		"missing class": func(c *Case) { c.B = strings.Replace(c.B, "        http_status_class: '5xx'\n", "", 1) },
		"missing route": func(c *Case) { c.B = strings.Replace(c.B, "        route: '/private-login'\n", "", 1) },
		"other class": func(c *Case) {
			c.B = strings.Replace(c.B, "5xx", "4xx", 1)
			c.Events[0].Attrs["status"], c.Events[2].Attrs["status"] = 403, 403
		},
		"list":        func(c *Case) { c.B = strings.Replace(c.B, "'5xx'", "['5xx']", 1) },
		"prefix":      func(c *Case) { c.B = strings.Replace(c.B, "route:", "route|startswith:", 1) },
		"extra field": func(c *Case) { c.B = strings.Replace(c.B, "        route:", "        method: POST\n        route:", 1) },
		"wrong route": func(c *Case) { c.B = strings.Replace(c.B, "/private-login", "/elsewhere", 1) },
		"incompatible aliases": func(c *Case) {
			c.Events[3].Attrs["route"] = "/PRIVATE-LOGIN"
			c.Positive = append(c.Positive, c.Negative[2])
			c.Negative = c.Negative[:2]
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := gatewayFixture()
			edit(&c)
			if raw, err := Export(c); err == nil || raw != nil {
				t.Fatal("unsupported gateway variant exported")
			}
		})
	}
}

func TestPortableGatewayRejectsUnredactedRouteAfterResealing(t *testing.T) {
	var packet envelope
	if err := json.Unmarshal(exported(t, gatewayFixture()), &packet); err != nil {
		t.Fatal(err)
	}
	alias := packet.Case.Events[0].Attrs["route"]
	packet.Case.B = strings.Replace(packet.Case.B, alias, "/private-route", 1)
	for _, e := range packet.Case.Events {
		if e.Attrs["route"] == alias {
			e.Attrs["route"] = "/private-route"
		}
	}
	var err error
	packet.Manifest, err = seal(packet.Case, currentVersion)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(packet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(data); err == nil {
		t.Fatal("noncanonical route survived the complete import check")
	}
}
