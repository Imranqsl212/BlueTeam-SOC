package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type openAPIDocument struct {
	OpenAPI  string                    `yaml:"openapi"`
	Info     map[string]any            `yaml:"info"`
	Paths    map[string]map[string]any `yaml:"paths"`
	Servers  []any                     `yaml:"servers"`
	Parts    map[string]map[string]any `yaml:"components"`
	Security []map[string][]string     `yaml:"security"`
}

func repositoryFile(t *testing.T, relative string) string {
	t.Helper()
	_, current, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate OpenAPI contract test")
	}
	return filepath.Join(filepath.Dir(current), "..", "..", filepath.FromSlash(relative))
}

func readOpenAPI(t *testing.T) ([]byte, openAPIDocument) {
	t.Helper()
	raw, err := os.ReadFile(repositoryFile(t, "docs/openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var document openAPIDocument
	if err := yaml.Unmarshal(raw, &document); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	return raw, document
}

func object(t *testing.T, value any, label string) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s is %T, want object", label, value)
	}
	return result
}

func list(t *testing.T, value any, label string) []any {
	t.Helper()
	result, ok := value.([]any)
	if !ok {
		t.Fatalf("%s is %T, want array", label, value)
	}
	return result
}

func TestOpenAPICoversImplementedCoreRoutes(t *testing.T) {
	_, document := readOpenAPI(t)
	if document.OpenAPI != "3.1.0" {
		t.Fatalf("OpenAPI version = %q", document.OpenAPI)
	}
	if document.Info["version"] != "1.0.0" {
		t.Fatalf("API version = %v", document.Info["version"])
	}
	if len(document.Servers) != 0 {
		t.Fatal("local API contract must not claim a public server URL")
	}

	expected := map[string]string{
		"/health":                               "get",
		"/api/v1/session":                       "get",
		"/api/v1/fleet":                         "get",
		"/api/v1/fleet/grants":                  "post",
		"/api/v1/fleet/update":                  "post",
		"/api/v1/fleet/revoke":                  "post",
		"/api/v1/fleet/version":                 "post",
		"/api/v1/state":                         "get",
		"/api/v1/events":                        "get",
		"/api/v1/events/detail":                 "get",
		"/api/v1/ingestion/health":              "get",
		"/api/v1/live":                          "get",
		"/api/v1/imports":                       "post",
		"/api/v1/cases/{id}/replay":             "get",
		"/api/v1/rule-impact":                   "get post",
		"/api/v1/rule-impact/monitors":          "get",
		"/api/v1/rule-impact/{impact}":          "get",
		"/api/v1/rule-impact/{impact}/activate": "post",
		"/api/v1/rule-impact/{impact}/submit":   "post",
		"/api/v1/rule-impact/{impact}/reject":   "post",
		"/api/v1/preview":                       "post",
		"/api/v1/tests":                         "post",
		"/api/v1/tests/{id}/run":                "post",
		"/api/v1/bundles/preview":               "post",
		"/api/v1/bundles/inspect":               "post",
		"/api/v1/bundles/open":                  "post",
		"/api/v1/questions":                     "post",
		"/api/v1/questions/model":               "post",
	}
	if len(document.Paths) != len(expected) {
		got := make([]string, 0, len(document.Paths))
		for path := range document.Paths {
			got = append(got, path)
		}
		sort.Strings(got)
		t.Fatalf("documented paths = %v", got)
	}
	for path, method := range expected {
		item, ok := document.Paths[path]
		if !ok {
			t.Errorf("missing %s", path)
			continue
		}
		methods := strings.Fields(method)
		if len(item) != len(methods) {
			t.Errorf("%s methods = %v, want only %s", path, item, method)
		}
		for _, want := range methods {
			if item[want] == nil {
				t.Errorf("%s is missing %s", path, want)
			}
		}
	}
}

func TestOpenAPISecurityAndErrorsFailClosed(t *testing.T) {
	raw, document := readOpenAPI(t)
	text := string(raw)
	developerHome := "/" + "Users" + "/"
	for _, forbidden := range []string{"OWNER/REPOSITORY", developerHome, "file://"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("OpenAPI contains forbidden publication marker %q", forbidden)
		}
	}
	if strings.Contains(strings.ToLower(text), "access_token") {
		t.Fatal("OpenAPI must not advertise an access token in a URL")
	}

	parameters := document.Parts["parameters"]
	workspace := object(t, parameters["Workspace"], "components.parameters.Workspace")
	if workspace["name"] != "X-Workspace" || workspace["in"] != "header" || workspace["required"] != true {
		t.Fatalf("workspace parameter = %#v", workspace)
	}
	securitySchemes := document.Parts["securitySchemes"]
	bearer := object(t, securitySchemes["bearerAuth"], "components.securitySchemes.bearerAuth")
	if bearer["type"] != "http" || bearer["scheme"] != "bearer" {
		t.Fatalf("bearer scheme = %#v", bearer)
	}

	operationIDs := map[string]string{}
	requiredErrors := []string{"400", "401", "403", "404", "408", "409", "503"}
	for path, item := range document.Paths {
		for method, rawOperation := range item {
			operation := object(t, rawOperation, method+" "+path)
			operationID, ok := operation["operationId"].(string)
			if !ok || operationID == "" {
				t.Errorf("%s %s has no operationId", method, path)
			} else if first := operationIDs[operationID]; first != "" {
				t.Errorf("operationId %q reused by %s and %s %s", operationID, first, method, path)
			} else {
				operationIDs[operationID] = method + " " + path
			}

			if strings.HasPrefix(path, "/api/v1/") && !hasWorkspaceReference(t, operation["parameters"], path) {
				t.Errorf("%s %s does not require X-Workspace", method, path)
			}
			if method == "post" || method == "patch" || method == "put" || method == "delete" {
				responses := object(t, operation["responses"], "responses for "+method+" "+path)
				for _, code := range requiredErrors {
					if responses[code] == nil {
						t.Errorf("%s %s does not document %s", method, path, code)
					}
				}
			}
			assertNoCredentialQuery(t, operation["parameters"], parameters, method+" "+path)
		}
	}
}

func hasWorkspaceReference(t *testing.T, value any, label string) bool {
	t.Helper()
	for _, raw := range list(t, value, "parameters for "+label) {
		parameter := object(t, raw, "parameter for "+label)
		if parameter["$ref"] == "#/components/parameters/Workspace" {
			return true
		}
	}
	return false
}

func assertNoCredentialQuery(t *testing.T, value any, components map[string]any, label string) {
	t.Helper()
	if value == nil {
		return
	}
	for _, raw := range list(t, value, "parameters for "+label) {
		parameter := object(t, raw, "parameter for "+label)
		if reference, _ := parameter["$ref"].(string); reference != "" {
			const prefix = "#/components/parameters/"
			if strings.HasPrefix(reference, prefix) {
				parameter = object(t, components[strings.TrimPrefix(reference, prefix)], reference)
			}
		}
		if parameter["in"] != "query" {
			continue
		}
		name, _ := parameter["name"].(string)
		lower := strings.ToLower(name)
		for _, forbidden := range []string{"token", "secret", "password", "api_key", "authorization"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("%s exposes credential-like query parameter %q", label, name)
			}
		}
	}
}

func TestOpenAPIRoutesRemainBoundToHandlers(t *testing.T) {
	_, document := readOpenAPI(t)
	raw, err := os.ReadFile(repositoryFile(t, "internal/app/api.go"))
	if err != nil {
		t.Fatal(err)
	}
	fleetSource, err := os.ReadFile(repositoryFile(t, "internal/app/fleet.go"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw) + "\n" + string(fleetSource) + "\n" + string(boundedContractFile(t, "internal/app/impact.go"))
	markers := map[string]string{
		"/api/v1/session":                       `path == "session"`,
		"/api/v1/fleet":                         `path == "fleet"`,
		"/api/v1/fleet/grants":                  `case "fleet/grants"`,
		"/api/v1/fleet/update":                  `case "fleet/update"`,
		"/api/v1/fleet/revoke":                  `case "fleet/revoke"`,
		"/api/v1/fleet/version":                 `case "fleet/version"`,
		"/health":                               `r.URL.Path == "/health"`,
		"/api/v1/state":                         `case "GET state"`,
		"/api/v1/events":                        `case "GET events"`,
		"/api/v1/events/detail":                 `case "GET events/detail"`,
		"/api/v1/ingestion/health":              `path == "ingestion/health"`,
		"/api/v1/live":                          `r.URL.Path == "/api/v1/live"`,
		"/api/v1/imports":                       `case "POST imports"`,
		"/api/v1/cases/{id}/replay":             `parts[2] == "replay"`,
		"/api/v1/rule-impact":                   `path == "rule-impact"`,
		"/api/v1/rule-impact/monitors":          `path == "rule-impact/monitors"`,
		"/api/v1/rule-impact/{impact}":          `impactByID(tx, w, parts[1])`,
		"/api/v1/rule-impact/{impact}/activate": `parts[2] == "activate"`,
		"/api/v1/rule-impact/{impact}/submit":   `parts[2] == "submit"`,
		"/api/v1/rule-impact/{impact}/reject":   `parts[2] == "reject"`,
		"/api/v1/preview":                       `case "POST preview"`,
		"/api/v1/tests":                         `case "POST tests"`,
		"/api/v1/tests/{id}/run":                `parts[0] == "tests"`,
		"/api/v1/bundles/preview":               `"POST bundles/preview"`,
		"/api/v1/bundles/inspect":               `"POST bundles/inspect"`,
		"/api/v1/bundles/open":                  `"POST bundles/open"`,
		"/api/v1/questions":                     `case "POST questions"`,
		"/api/v1/questions/model":               `path == "questions/model"`,
	}
	for path := range document.Paths {
		marker := markers[path]
		if marker == "" || !strings.Contains(source, marker) {
			t.Errorf("%s has no matching implemented handler marker %q", path, marker)
		}
	}
}
