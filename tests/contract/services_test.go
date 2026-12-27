package contract_test

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/serviceexample"
	"bluesoc/internal/serviceinput"
	"go.yaml.in/yaml/v3"
)

// This document extends the local API without changing the frozen set of
// core operations. Resolve references locally, including the response
// schemas exercised below. Tests never fetch a schema or send live data.
type serviceDocument struct {
	OpenAPI    string                       `yaml:"openapi"`
	Paths      map[string]map[string]any    `yaml:"paths"`
	Components map[string]map[string]object `yaml:"components"`
}

func readServices(t *testing.T) serviceDocument {
	t.Helper()
	raw, err := os.ReadFile("../../docs/openapi-services.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var d serviceDocument
	if err = yaml.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	if d.OpenAPI != "3.1.0" || len(d.Paths) != 42 {
		t.Fatalf("unexpected version %q or route count %d", d.OpenAPI, len(d.Paths))
	}
	return d
}

func (d serviceDocument) resolve(t *testing.T, o object) object {
	t.Helper()
	if ref, ok := o["$ref"].(string); ok {
		parts := strings.Split(ref, "/")
		if len(parts) != 4 || parts[0] != "#" || parts[1] != "components" || d.Components[parts[2]][parts[3]] == nil {
			t.Fatalf("unresolved service reference %q", ref)
		}
		return d.Components[parts[2]][parts[3]]
	}
	return o
}

func TestServiceOpenAPIBoundaries(t *testing.T) {
	d := readServices(t)
	allowed := strings.Fields("read manage create analyst local-model manage-lite manage-nonlab acknowledge lab-manage lab-propose lab-approve lab-cancel")
	operations := map[string]bool{}
	for path, item := range d.Paths {
		if path != "/api/v1/services" && !strings.HasPrefix(path, "/api/v1/services/") {
			t.Errorf("unexpected route %s", path)
		}
		for method, val := range item {
			if method == "parameters" {
				continue
			}
			op := val.(object)
			id, ok := op["operationId"].(string)
			if !ok || id == "" || operations[id] || !slices.Contains(allowed, fmt.Sprint(op["x-access"])) {
				t.Errorf("invalid operation %s %s", method, path)
			}
			operations[id] = true
			params := map[string]string{}
			for _, p := range []any{item["parameters"], op["parameters"]} {
				if p == nil {
					continue
				}
				for _, v := range p.([]any) {
					def := d.resolve(t, v.(object))
					name, location := def["name"].(string), def["in"].(string)
					if params[name] != "" || (location != "query" && def["required"] != true) {
						t.Errorf("ambiguous %s in %s", name, id)
					}
					if location == "query" {
						for _, key := range []string{"secret", "token", "password", "authorization", "api_key", "cookie"} {
							if strings.Contains(strings.ToLower(name), key) {
								t.Errorf("unexpected URL field %s in %s", name, id)
							}
						}
					}
					params[name] = location
				}
			}
			if params["X-Workspace"] != "header" {
				t.Errorf("missing workspace header in %s", id)
			}
			for _, k := range []string{"service", "source", "caseID"} {
				if strings.Contains(path, "{"+k+"}") != (params[k] == "path") {
					t.Errorf("incorrect %s in %s", k, id)
				}
			}
			switch method {
			case "post":
				body := op["requestBody"].(object)
				schema := d.resolve(t, body["content"].(object)["application/json"].(object)["schema"].(object))
				variants := []any{schema}
				if v, ok := schema["oneOf"]; ok {
					variants = v.([]any)
				}
				for _, v := range variants {
					sc := d.resolve(t, v.(object))
					if body["required"] != true || sc["additionalProperties"] != false {
						t.Errorf("open input for %s", id)
					}
					fields, _ := sc["properties"].(object)
					for _, bad := range strings.Fields("path url port socket password token command config") {
						if fields[bad] != nil {
							t.Errorf("unexpected %s in %s", bad, id)
						}
					}
					if strings.HasSuffix(path, "/apply") || strings.HasSuffix(path, "/approve") || strings.HasSuffix(path, "/rollback") || strings.HasSuffix(path, "/cancel") {
						if fields["confirm"].(object)["const"] != true || !slices.Contains(sc["required"].([]any), any("confirm")) {
							t.Errorf("no explicit confirmation in %s", id)
						}
					}
				}
			case "get":
				if op["requestBody"] != nil {
					t.Errorf("GET body on %s", id)
				}
			default:
				t.Errorf("unexpected method %s", method)
			}
			for _, code := range []string{"200", "default"} {
				res := d.resolve(t, op["responses"].(object)[code].(object))
				sc := d.resolve(t, res["content"].(object)["application/json"].(object)["schema"].(object))
				if sc["type"] != "object" || sc["required"] == nil {
					t.Errorf("missing %s schema in %s", code, id)
				}
			}
		}
	}
	if len(operations) != 45 {
		t.Errorf("got %d service operations", len(operations))
	}
}

// Check nested required members against actual serialized JSON, independent
// of the app's Go DTOs. Domain behavior and access are exercised separately.
func (d serviceDocument) checkMembers(t *testing.T, path string, schema object, data any) {
	t.Helper()
	schema = d.resolve(t, schema)
	if items, ok := schema["items"].(object); ok {
		if data == nil {
			return
		}
		for i, x := range data.([]any) {
			d.checkMembers(t, fmt.Sprintf("%s[%d]", path, i), items, x)
		}
		return
	}
	keys, _ := schema["required"].([]any)
	if len(keys) == 0 {
		return
	}
	m, ok := data.(object)
	if !ok {
		t.Fatalf("%s: expected an object", path)
	}
	props := schema["properties"].(object)
	for _, raw := range keys {
		name := raw.(string)
		child, found := m[name]
		if !found {
			t.Errorf("missing required %s.%s", path, name)
			continue
		}
		d.checkMembers(t, path+"."+name, props[name].(object), child)
	}
	for name, field := range props {
		if value, ok := m[name]; ok && value != nil && !slices.Contains(keys, any(name)) {
			d.checkMembers(t, path+"."+name, field.(object), value)
		}
	}
}

func TestServiceOpenAPIEdgeImport(t *testing.T) {
	d := readServices(t)
	schemas := d.Components["schemas"]
	entry := schemas["EdgeSourceImport"]["properties"].(object)
	if !slices.Equal(entry["format"].(object)["enum"].([]any), []any{"cloudflare"}) ||
		!slices.Equal(entry["mode"].(object)["enum"].([]any), []any{"import"}) ||
		entry["trusted_request_id"].(object)["const"] != false {
		t.Fatal("provider input must be a prepared import without correlation")
	}
	by := schemas["EdgeSummary"]["properties"].(object)
	for _, key := range []string{"by_source", "by_action"} {
		valid := serviceinput.ValidEdgeSource
		if key == "by_action" {
			valid = serviceinput.ValidEdgeAction
		}
		codes := by[key].(object)["propertyNames"].(object)["enum"].([]any)
		seen := map[string]bool{}
		for _, raw := range codes {
			code := raw.(string)
			if !valid(code) || seen[code] {
				t.Fatal("unexpected provider code", key, code)
			}
			seen[code] = true
		}
		if key == "by_source" && !slices.Equal(codes, d.Components["parameters"]["EdgeSource"]["schema"].(object)["enum"].([]any)) {
			t.Fatal("provider filter and returned codes differ")
		}
	}
}

func TestServiceOpenAPISyntheticJourney(t *testing.T) {
	d := readServices(t)
	h := setup(t)
	const w = "svc-store"
	const root = "services/shop"
	workspace := app.Demo
	send := func(path string, body object) object {
		t.Helper()
		result := call[object](t, h, workspace, path, body, 200, "")
		verb := "get"
		if body != nil {
			verb = "post"
		}
		base, _, _ := strings.Cut(path, "?")
		parts := strings.Split(base, "/")
		if len(parts) > 1 && parts[1] != "workspaces" {
			parts[1] = "{service}"
		}
		if len(parts) > 3 {
			switch parts[2] {
			case "cases":
				parts[3] = "{caseID}"
			case "sources":
				parts[3] = "{source}"
			}
		}
		op := d.Paths["/api/v1/"+strings.Join(parts, "/")][verb].(object)
		response := d.resolve(t, op["responses"].(object)["200"].(object))
		d.checkMembers(t, verb+" "+path, response["content"].(object)["application/json"].(object)["schema"].(object), result)
		return result
	}
	if send("services/workspaces", object{"id": "store"})["workspace"] != w {
		t.Fatal("unexpected workspace")
	}
	workspace = w
	send("services", object{"id": "shop", "name": "Store", "environment": "production", "routes": []string{"/", "/api/login", "/api/orders"}})
	send("services", nil)
	send(root, nil)
	samples := serviceexample.Scenario(time.Now().UTC().Add(-time.Second))
	for _, format := range []string{"nginx", "app"} {
		send(root+"/sources", object{"format": format, "mode": "import", "id": format, "resource": "site", "trusted_request_id": true})
		var lines []string
		for _, sample := range samples {
			if sample.Format == format {
				lines = append(lines, string(sample.Row))
			}
		}
		sum := send(root+"/sources/"+format+"/import", object{"data": strings.Join(lines, "\n")})
		if sum["accepted"] != float64(len(lines)) || len(lines) == 0 {
			t.Fatal("incomplete import")
		}
	}
	for _, suffix := range []string{"?minutes=15", "/events?method=GET", "/changes", "/notifications", "/protection", "/report", "/storage"} {
		send(root+suffix, nil)
	}
	shift := send("services/workspaces/current/shift?minutes=60&environment=production", nil)
	if shift["workspace"] != w || len(shift["services"].([]any)) != 1 || shift["services"].([]any)[0].(object)["cases"].(object)["high"] != float64(1) {
		t.Fatal("incorrect service workload in the shift report")
	}
	cases := send(root+"/cases?scope=service", nil)["cases"].([]any)
	if len(cases) != 1 {
		t.Fatalf("case count %d", len(cases))
	}
	path := root + "/cases/" + cases[0].(object)["id"].(string)
	incident := send(path, nil)
	eventID := incident["case"].(object)["event_ids"].([]any)[0].(string)
	related := send(root+"/events?context="+eventID, nil)["related"].(object)
	linked := send(root+"/cases?event_id="+eventID, nil)
	if related["total"] != float64(1) || related["case_ids"].([]any)[0] != incident["id"] || linked["cases"].([]any)[0].(object)["id"] != incident["id"] {
		t.Fatal("event did not resolve to its current case")
	}
	tracePath := root + "/trace?id=" + url.QueryEscape(eventID)
	before := send(tracePath, nil)
	if len(before["reference"].(string)) != 20 || before["position"].(float64) < 1 ||
		before["stored_at"] == nil || before["projected_at"] == nil ||
		len(before["live"].(object))+len(before["replay"].(object)) != 0 ||
		before["cases"].([]any)[0].(object)["id"] != incident["id"] {
		t.Fatal("unexpected event trace before replay")
	}
	// Reuse a real cursor from the single-event SSE replay. Its receipt
	// cannot establish that the original live subscription saw the event.
	r := httptest.NewRequest("GET", "http://"+host+"/api/v1/live?service=shop&event="+url.QueryEscape(eventID), nil)
	r.Header.Set("X-Workspace", w)
	r.Header.Set("Origin", "http://"+host)
	stream := httptest.NewRecorder()
	h.ServeHTTP(stream, r)
	line, _, _ := strings.Cut(stream.Body.String(), "\n")
	cursor, ok := strings.CutPrefix(line, "id: ")
	if stream.Code != 200 || !ok || cursor == "" {
		t.Fatal("missing replay cursor")
	}
	confirmation := object{"cursors": []string{cursor}}
	if send(root+"/trace/read", confirmation)["confirmed"] != float64(0) {
		t.Fatal("replay cursor counted as a live frame")
	}
	confirmation["replay"] = true
	if send(root+"/trace/read", confirmation)["confirmed"] != float64(1) {
		t.Fatal("missing replay confirmation")
	}
	after := send(tracePath, nil)
	if after["reference"] != before["reference"] || after["position"] != before["position"] ||
		len(after["live"].(object)) != 0 || after["replay"].(object)["read_at"] == nil {
		t.Fatal("incorrect trace after replay confirmation")
	}
	send(path+"/analysis", nil)
	review := send(path+"/regression", nil)
	send(path+"/regression", object{"snapshot": review["snapshot"]})
	revision := send(root+"/rules", nil)["tuning"].(object)["revision"]
	for _, v := range []struct {
		kind string
		body object
	}{
		{"rules", object{"revision": revision, "min_denied": 6, "min_errors": 4}},
		{"routes", object{"add": []string{"/api/cart"}}},
		{"storage", object{"hours": 24}},
	} {
		kind := root + "/" + v.kind
		plan := send(kind+"/preview", v.body)
		v.body["preview_id"], v.body["confirm"] = plan["preview_id"], true
		send(kind+"/apply", v.body)
		call[object](t, h, w, kind+"/apply", v.body, 409, "")
	}
	// App-only observations can establish an API error level. Never
	// manufacture a prior minute or proxy measurements from an import.
	var rows []string
	for i := 0; i < 5; i++ {
		at := time.Now().UTC().Add(-time.Duration(7-i) * time.Second).Format(time.RFC3339Nano)
		rows = append(rows, fmt.Sprintf(`{"id":"bad-%d","ts":"%s","method":"GET","route":"/","status":502,"latency_ms":30}`, i, at))
	}
	send(root+"/sources/app/import", object{"data": strings.Join(rows, "\n")})
	var checked bool
	for _, raw := range send(root+"/cases?scope=service", nil)["cases"].([]any) {
		c := raw.(object)
		if c["rule"] != "api_errors" {
			continue
		}
		api := send(root+"/cases/"+c["id"].(string)+"/analysis", nil)["api"].(object)
		comparison := api["comparison"].(object)
		if api["partial"] != true || len(api["requests"].([]any)) != 5 || comparison["previous"] != nil || comparison["errors_met"] != true ||
			comparison["latency_met"] != false || comparison["current"].(object)["errors"] != float64(5) {
			t.Fatal("missing or overstated API evidence")
		}
		checked = true
	}
	if !checked {
		t.Fatal("missing API observation")
	}
	send(root+"/sources", object{"format": "cloudflare", "id": "cdn", "resource": "site", "mode": "import"})
	prepared := fmt.Sprintf(`{"kind":"edge_decision","id":"%s","ts":"%s","action":"block","edge_source":"waf","match_index":0}`,
		strings.Repeat("c", 64), time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano))
	if send(root+"/sources/cdn/import", object{"data": prepared})["accepted"] != float64(1) {
		t.Fatal("prepared decision was rejected")
	}
	if len(send(root+"/events?edge_source=waf&action=block", nil)["events"].([]any)) != 1 {
		t.Fatal("decision event was not returned")
	}
	for _, suffix := range []string{"", "/report"} {
		edge := send(root+suffix, nil)["edge"].(object)
		if edge["decisions"] != float64(1) || edge["by_source"].(object)["waf"] != float64(1) ||
			edge["by_action"].(object)["block"] != float64(1) {
			t.Fatal("decision totals", edge)
		}
	}
	send(root+"/sources/app/revoke", object{})
	if send("services", nil)["atomic_connect"] != true {
		t.Fatal("atomic registration was not advertised")
	}
	peer := object{"id": "outlet", "name": "Test outlet", "environment": "staging", "routes": []string{"/"}}
	group := object{"create": true, "service": peer, "sources": []object{
		{"id": "edge", "resource": "gateway", "format": "nginx", "mode": "import"},
		{"id": "api", "resource": "application", "format": "app", "mode": "import"},
	}}
	receipt := send("services/outlet/connect", group)
	sources := receipt["sources"].([]any)
	if len(sources) != 2 || sources[0].(object)["id"] != "edge" || sources[1].(object)["id"] != "api" ||
		receipt["id"] != "outlet" || receipt["environment"] != "staging" {
		t.Fatal("unexpected registration receipt")
	}
}
