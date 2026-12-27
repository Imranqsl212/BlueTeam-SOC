package contract

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

const maxSurfaceContractBytes = 2 << 20

type surfaceRoute struct {
	Method string
	Marker string
}

var documentedSurface = map[string]surfaceRoute{
	"/health":                               {Method: "get", Marker: `r.URL.Path == "/health"`},
	"/api/v1/session":                       {Method: "get", Marker: `path == "session"`},
	"/api/v1/fleet":                         {Method: "get", Marker: `path == "fleet"`},
	"/api/v1/fleet/grants":                  {Method: "post", Marker: `case "fleet/grants":`},
	"/api/v1/fleet/update":                  {Method: "post", Marker: `case "fleet/update"`},
	"/api/v1/fleet/revoke":                  {Method: "post", Marker: `case "fleet/revoke"`},
	"/api/v1/fleet/version":                 {Method: "post", Marker: `case "fleet/version"`},
	"/api/v1/state":                         {Method: "get", Marker: `case "GET state"`},
	"/api/v1/events":                        {Method: "get", Marker: `case "GET events"`},
	"/api/v1/events/detail":                 {Method: "get", Marker: `case "GET events/detail"`},
	"/api/v1/ingestion/health":              {Method: "get", Marker: `path == "ingestion/health"`},
	"/api/v1/live":                          {Method: "get", Marker: `r.URL.Path == "/api/v1/live"`},
	"/api/v1/imports":                       {Method: "post", Marker: `case "POST imports"`},
	"/api/v1/cases/{id}/replay":             {Method: "get", Marker: `parts[2] == "replay"`},
	"/api/v1/rule-impact":                   {Method: "get post", Marker: `path == "rule-impact"`},
	"/api/v1/rule-impact/monitors":          {Method: "get", Marker: `path == "rule-impact/monitors"`},
	"/api/v1/rule-impact/{impact}":          {Method: "get", Marker: `impactByID(tx, w, parts[1])`},
	"/api/v1/rule-impact/{impact}/activate": {Method: "post", Marker: `parts[2] == "activate"`},
	"/api/v1/rule-impact/{impact}/submit":   {Method: "post", Marker: `parts[2] == "submit"`},
	"/api/v1/rule-impact/{impact}/reject":   {Method: "post", Marker: `parts[2] == "reject"`},
	"/api/v1/preview":                       {Method: "post", Marker: `case "POST preview"`},
	"/api/v1/tests":                         {Method: "post", Marker: `case "POST tests"`},
	"/api/v1/tests/{id}/run":                {Method: "post", Marker: `parts[0] == "tests"`},
	"/api/v1/bundles/preview":               {Method: "post", Marker: `"POST bundles/preview"`},
	"/api/v1/bundles/inspect":               {Method: "post", Marker: `"POST bundles/inspect"`},
	"/api/v1/bundles/open":                  {Method: "post", Marker: `"POST bundles/open"`},
	"/api/v1/questions":                     {Method: "post", Marker: `case "POST questions"`},
	"/api/v1/questions/model":               {Method: "post", Marker: `path == "questions/model"`},
}

var teamAdminSurface = map[string][]string{
	"/api/v1/team/reconcile": {`case "GET team/reconcile"`},
	"/api/v1/team/grants":    {`case "GET team/grants"`, `case "POST team/grants"`},
	"/api/v1/team/audit":     {`case "GET team/audit"`},
	"/api/v1/team/retention": {`case "POST team/retention"`},
}

func boundedContractFile(t *testing.T, relative string) []byte {
	t.Helper()
	data, err := os.ReadFile(repositoryFile(t, relative))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || len(data) > maxSurfaceContractBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		t.Fatalf("%s is not bounded UTF-8 contract input", relative)
	}
	return data
}

func extractSurfacePaths(raw []byte) (map[string]surfaceRoute, map[string]string, error) {
	if len(raw) == 0 || len(raw) > maxSurfaceContractBytes || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, nil, errors.New("OpenAPI input must be bounded UTF-8")
	}
	lines := strings.Split(string(raw), "\n")
	routes := map[string]surfaceRoute{}
	blocks := map[string]string{}
	inPaths := false
	current := ""
	start := 0
	finish := func(end int) {
		if current != "" {
			blocks[current] = strings.Join(lines[start:end], "\n")
		}
	}
	for index, line := range lines {
		if line == "paths:" {
			inPaths = true
			continue
		}
		if !inPaths {
			continue
		}
		if line != "" && line[0] != ' ' {
			finish(index)
			break
		}
		if strings.HasPrefix(line, "  /") && strings.HasSuffix(line, ":") {
			finish(index)
			current = strings.TrimSuffix(strings.TrimSpace(line), ":")
			if _, exists := routes[current]; exists {
				return nil, nil, fmt.Errorf("duplicate path %s", current)
			}
			routes[current] = surfaceRoute{}
			start = index
			continue
		}
		if current == "" || !strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "      ") || !strings.HasSuffix(line, ":") {
			continue
		}
		method := strings.TrimSuffix(strings.TrimSpace(line), ":")
		switch method {
		case "get", "post", "patch", "put", "delete":
			entry := routes[current]
			if entry.Method != "" {
				if current != "/api/v1/rule-impact" || entry.Method != "get" || method != "post" {
					return nil, nil, fmt.Errorf("path %s has unexpected methods", current)
				}
				entry.Method += " " + method
			} else {
				entry.Method = method
			}
			routes[current] = entry
		}
	}
	if inPaths && current != "" && blocks[current] == "" {
		finish(len(lines))
	}
	return routes, blocks, nil
}

func validateSurfaceContract(openAPI, apiSource, liveSource, adminSource []byte) error {
	routes, blocks, err := extractSurfacePaths(openAPI)
	if err != nil {
		return err
	}
	if len(routes) != len(documentedSurface) {
		return fmt.Errorf("documented path count is %d, want %d", len(routes), len(documentedSurface))
	}
	for path, expected := range documentedSurface {
		actual, ok := routes[path]
		if !ok {
			return fmt.Errorf("missing documented path %s", path)
		}
		if actual.Method != expected.Method {
			return fmt.Errorf("%s method is %q, want %q", path, actual.Method, expected.Method)
		}
		if !bytes.Contains(apiSource, []byte(expected.Marker)) {
			return fmt.Errorf("%s is not bound to handler marker %q", path, expected.Marker)
		}
		if strings.HasPrefix(path, "/api/v1/") && !strings.Contains(blocks[path], "$ref: '#/components/parameters/Workspace'") {
			return fmt.Errorf("%s does not require the workspace header", path)
		}
	}

	text := strings.ToLower(string(openAPI))
	for _, forbidden := range []string{"access_token", "api_key", "password", "client_secret"} {
		if strings.Contains(text, forbidden) {
			return fmt.Errorf("OpenAPI advertises credential-like URL input %q", forbidden)
		}
	}
	for _, fragment := range []string{"/api/v1/enroll", "/api/v1/enrollment", "operationid: enrol", "operationid: enroll"} {
		if strings.Contains(text, fragment) {
			return fmt.Errorf("OpenAPI claims unavailable enrollment surface %q", fragment)
		}
	}

	for _, path := range []string{"/api/v1/fleet", "/api/v1/fleet/revoke", "/api/v1/fleet/update"} {
		for _, name := range []string{"DeviceBadRequest", "DeviceUnavailable"} {
			if !strings.Contains(blocks[path], "#/components/responses/"+name+"'") {
				return fmt.Errorf("%s missing device outcome %s", path, name)
			}
		}
	}
	if !strings.Contains(text, "tags:\n          type: array\n          maxitems: 16\n          uniqueitems: true") {
		return errors.New("incorrect Fleet tag limit")
	}
	if !strings.Contains(text, "required: [origin, ca_pem, token, expires_at, expected_device_id]") {
		return errors.New("missing enrollment reference")
	}
	grant := blocks["/api/v1/fleet/grants"]
	for _, marker := range []string{"#/components/schemas/FleetGrantRequest'", "#/components/schemas/FleetGrant'", "#/components/responses/GrantUnavailable'"} {
		if !strings.Contains(grant, marker) {
			return fmt.Errorf("device grant contract missing %q", marker)
		}
	}
	live := blocks["/api/v1/live"]
	for _, marker := range []string{"text/event-stream:", "name: Last-Event-ID", "name: after", "name: event", "name: service", "in: query"} {
		if !strings.Contains(live, marker) {
			return fmt.Errorf("live contract is missing %q", marker)
		}
	}
	for _, marker := range []string{"Last-Event-ID", `Query().Get("after")`, "text/event-stream; charset=utf-8"} {
		if !bytes.Contains(liveSource, []byte(marker)) {
			return fmt.Errorf("live handler is missing %q", marker)
		}
	}

	for path, markers := range teamAdminSurface {
		for _, marker := range markers {
			if !bytes.Contains(adminSource, []byte(marker)) {
				return fmt.Errorf("Team handler inventory is missing %s marker %q", path, marker)
			}
		}
		if _, advertised := routes[path]; advertised {
			return fmt.Errorf("Team admin path %s is only partially documented by the core contract", path)
		}
	}
	return nil
}

func TestOpenAPIPublicSurfaceMatchesHandlers(t *testing.T) {
	openAPI := boundedContractFile(t, "docs/openapi.yaml")
	apiSource := bytes.Join([][]byte{boundedContractFile(t, "internal/app/api.go"), boundedContractFile(t, "internal/app/fleet.go"), boundedContractFile(t, "internal/app/impact.go")}, []byte("\n"))
	liveSource := boundedContractFile(t, "internal/app/live_http.go")
	adminSource := boundedContractFile(t, "internal/app/admin.go")
	if err := validateSurfaceContract(openAPI, apiSource, liveSource, adminSource); err != nil {
		t.Fatal(err)
	}

	routes, _, err := extractSurfacePaths(openAPI)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(routes))
	for path := range routes {
		got = append(got, path)
	}
	sort.Strings(got)
	if got[0] != "/api/v1/bundles/inspect" || got[len(got)-1] != "/health" {
		t.Fatalf("unexpected stable route bounds: %v", got)
	}
}

func TestOpenAPISurfaceValidatorRejectsDrift(t *testing.T) {
	openAPI := boundedContractFile(t, "docs/openapi.yaml")
	apiSource := bytes.Join([][]byte{boundedContractFile(t, "internal/app/api.go"), boundedContractFile(t, "internal/app/fleet.go"), boundedContractFile(t, "internal/app/impact.go")}, []byte("\n"))
	liveSource := boundedContractFile(t, "internal/app/live_http.go")
	adminSource := boundedContractFile(t, "internal/app/admin.go")

	requireFailure := func(name string, document, api, live, admin []byte) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			if err := validateSurfaceContract(document, api, live, admin); err == nil {
				t.Fatal("synthetic contract drift was accepted")
			}
		})
	}
	requireFailure("missing decision", openAPI, bytes.Replace(apiSource, []byte(`parts[2] == "activate"`), []byte(`parts[2] == "unknown"`), 1), liveSource, adminSource)
	requireFailure("extra method", bytes.Replace(openAPI, []byte("  /api/v1/rule-impact:\n"), []byte("  /api/v1/rule-impact:\n    put:\n"), 1), apiSource, liveSource, adminSource)
	requireFailure("missing route", bytes.Replace(openAPI, []byte("  /api/v1/events:\n"), nil, 1), apiSource, liveSource, adminSource)
	requireFailure("missing workspace", bytes.Replace(openAPI, []byte("        - $ref: '#/components/parameters/Workspace'"), []byte("        - $ref: '#/components/parameters/Other'"), 1), apiSource, liveSource, adminSource)
	requireFailure("wrong grant handler", openAPI, bytes.Replace(apiSource, []byte(`case "fleet/grants":`), []byte(`case "fleet/other":`), 1), liveSource, adminSource)
	requireFailure("inconsistent label limit", bytes.Replace(openAPI, []byte("maxItems: 16"), []byte("maxItems: 8"), 1), apiSource, liveSource, adminSource)
	requireFailure("unspecified registry outcome", bytes.Replace(openAPI, []byte("#/components/responses/DeviceUnavailable'"), []byte("#/components/responses/Unavailable'"), 1), apiSource, liveSource, adminSource)
	requireFailure("no enrollment reference", bytes.Replace(openAPI, []byte(", expected_device_id]"), []byte("]"), 1), apiSource, liveSource, adminSource)
	requireFailure("missing grant outcome", bytes.Replace(openAPI, []byte("#/components/responses/GrantUnavailable'"), []byte("#/components/responses/Unavailable'"), 1), apiSource, liveSource, adminSource)
	requireFailure("wrong SSE type", bytes.Replace(openAPI, []byte("text/event-stream:"), []byte("application/json:"), 1), apiSource, liveSource, adminSource)
	requireFailure("invented enrollment", append(openAPI, []byte("\n# operationId: enrollDevice\n")...), apiSource, liveSource, adminSource)
	requireFailure("missing handler", openAPI, bytes.Replace(apiSource, []byte(`case "GET events"`), []byte(`case "GET missing"`), 1), liveSource, adminSource)
}
