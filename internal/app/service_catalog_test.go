package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
)

const serviceTestSpace = "svc-lab"

type serviceTest struct {
	t *testing.T
	s *Store
	h http.Handler
}

func serviceFixture(t *testing.T) *serviceTest {
	t.Helper()
	s := automationStore(t)
	return &serviceTest{t, s, s.Handler("127.0.0.1", http.NotFoundHandler())}
}

func (f *serviceTest) call(w, path string, in any, want int, result any) string {
	f.t.Helper()
	method := "POST"
	if in == nil {
		method = "GET"
	}
	out := inferenceRequest(f.t.Context(), f.h, w, method, path, "", in)
	if out.Code != want {
		f.t.Fatalf("%s %s %s status %d, want %d: %s", w, method, path, out.Code, want, out.Body.String())
	}
	if result != nil && json.Unmarshal(out.Body.Bytes(), result) != nil {
		f.t.Fatalf("unexpected %s response", path)
	}
	return out.Body.String()
}

func shopDefinition() serviceDefinition {
	return serviceDefinition{ID: "shop", Name: "River shop", Environment: "production", Owner: "retail", Domain: "shop.test", Routes: []string{"/", "/api/login", "/api/orders"}}
}

func (f *serviceTest) setup(w string, formats ...string) {
	f.t.Helper()
	f.call(Demo, "services/workspaces", obj{"id": strings.TrimPrefix(w, "svc-")}, 200, nil)
	f.call(w, "services", shopDefinition(), 200, nil)
	for _, format := range formats {
		def := sourceDefinition{ID: format, Format: format, Mode: "import", Resource: "test-app", TrustedRequestID: format == "nginx" || format == "app"}
		f.call(w, "services/shop/sources", def, 200, nil)
	}
}

func TestServiceCatalogIsolationAndExplicitReaderConsent(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	cfg := serviceConfig{Workspaces: []string{w, "svc-internal"}, Inputs: []fileBinding{
		{Workspace: w, Service: "shop", Environment: "production", Source: "request", Resource: "proxy", Format: "nginx", Path: filepath.Join(t.TempDir(), "private.jsonl")},
	}}
	config := filepath.Join(t.TempDir(), "private.json")
	if err := os.WriteFile(config, []byte(encode(cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.s.ConfigureServices(t.Context(), config, "lite", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	var catalog struct {
		Enabled    bool
		Workspaces []string
		Services   []serviceItem
		Connectors []map[string]any
	}
	raw := f.call(w, "services", nil, 200, &catalog)
	if !catalog.Enabled || !slices.Contains(catalog.Workspaces, w) || len(catalog.Services) != 0 || len(catalog.Connectors) != 1 || strings.Contains(raw, "private.jsonl") {
		t.Fatal("connector metadata or initial registration")
	}
	f.call(w, "services", shopDefinition(), 200, nil)
	f.call(w, "services", shopDefinition(), 400, nil)
	f.call(Demo, "services", shopDefinition(), 404, nil)
	live := sourceDefinition{ID: "request", Mode: "live", Resource: "web", Format: "nginx", TrustedRequestID: true}
	f.call(w, "services/shop/sources", live, 400, nil)
	live.Resource = "proxy"
	f.call(w, "services/shop/sources", live, 200, nil)
	f.call(w, "services/shop/sources", live, 400, nil)
	f.call("svc-internal", "services/shop/sources/request/pause", obj{}, 404, nil)
	f.call("svc-internal", "services", nil, 200, &catalog)
	if len(catalog.Services) != 0 || len(catalog.Connectors) != 0 {
		t.Fatal("cross-workspace service data")
	}
	f.call(w, "services/shop/sources/request/revoke", obj{"confirm": false}, 400, nil)
	for _, test := range []struct{ action, status string }{{"pause", "paused"}, {"resume", "waiting"}, {"revoke", "revoked"}} {
		var answer serviceSource
		f.call(w, "services/shop/sources/request/"+test.action, obj{}, 200, &answer)
		if answer.Status != test.status || !answer.TrustedRequestID {
			t.Fatalf("%#v", answer)
		}
	}
	f.call(w, "services/shop/sources/request/resume", obj{}, 400, nil)
	f.call(w, "services/shop/sources", live, 400, nil)
	f.call(w, "services", nil, 200, &catalog)
	if len(catalog.Services) != 1 || len(catalog.Services[0].Sources) != 1 || catalog.Services[0].Sources[0].Status != "revoked" {
		t.Fatal("did not retain revoked source")
	}
	if err := f.s.ConfigureServices(t.Context(), "", "team", false, nil); err == nil {
		t.Fatal("unguarded profile switch")
	}
}

func TestServiceCatalogSeparateFromExistingEvidence(t *testing.T) {
	f := serviceFixture(t)
	f.call(Demo, "services/workspaces", obj{"id": "bad name"}, 400, nil)
	f.setup(serviceTestSpace, "nginx", "app")
	f.call(Demo, "services/workspaces", obj{"id": "lab"}, 400, nil)
	f.call(serviceTestSpace, "services/shop/sources", obj{"id": "linux", "format": "linux", "mode": "live", "resource": "app", "path": "file"}, 400, nil)
	for _, route := range []string{"/bad?query", "https://example.test", "/..", "//a"} {
		svc := shopDefinition()
		svc.ID = "other"
		svc.Routes = []string{route}
		f.call(serviceTestSpace, "services", svc, 400, nil)
	}
	var state struct {
		Count  int
		Source string
	}
	f.call(serviceTestSpace, "state", nil, 200, &state)
	if state.Count != 0 || state.Source != "service-journal" {
		t.Fatal("unexpected seed")
	}
	f.call(Demo, "state", nil, 200, &state)
	if state.Count != 8 {
		t.Fatalf("demo changed: %d", state.Count)
	}
}

func TestServiceConfiguredInputsNeedExplicitAdmin(t *testing.T) {
	f := serviceFixture(t)
	f.setup(serviceTestSpace)
	f.setup("svc-elsewhere")
	token := hash(uid())
	file := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(file, []byte(encode([]obj{{"id": "viewer", "role": "viewer", "token_sha256": hash(token), "workspaces": []string{serviceTestSpace}}})), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := access.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	h := p.Wrap(f.h)
	read := inferenceRequest(t.Context(), h, serviceTestSpace, "GET", "services", token, nil)
	if read.Code != 200 || strings.Contains(read.Body.String(), "elsewhere") || !strings.Contains(read.Body.String(), "River shop") {
		t.Fatal("catalog scope")
	}
	for _, test := range []struct{ w, path, method string }{{serviceTestSpace, "services/shop/sources", "POST"}, {serviceTestSpace, "services/workspaces", "POST"}, {"svc-elsewhere", "services", "GET"}} {
		if got := inferenceRequest(t.Context(), h, test.w, test.method, test.path, token, obj{}).Code; got != 403 {
			t.Fatalf("status %d", got)
		}
	}
}

func TestServiceMonitoringDistinguishesQuietReaders(t *testing.T) {
	const w = serviceTestSpace
	s := &Store{services: serviceConfig{Inputs: []fileBinding{{Workspace: w, Service: "shop", Environment: "production", Source: "web", Resource: "app", Format: "nginx"}}}}
	at := time.Date(2026, 2, 1, 1, 0, 0, 0, time.UTC)
	source := serviceSource{sourceDefinition{ID: "web", Format: "nginx", Mode: "live", Resource: "app"}, sourceStats{Status: "healthy", Last: at.Add(-time.Minute).Format(time.RFC3339), Checked: at.Format(time.RFC3339)}}
	if got := s.describeSource(w, shopDefinition(), source, at); got.Status != "quiet" {
		t.Fatal(got)
	}
	if got := s.describeSource(w, shopDefinition(), source, at.Add(time.Minute)); got.Status != "offline" {
		t.Fatal(got)
	}
	source.Lag = 70000
	source.Last = at.Format(time.RFC3339)
	if got := s.describeSource(w, shopDefinition(), source, at); got.Status != "delayed" {
		t.Fatal(got)
	}
	if got := s.describeSource("svc-another", shopDefinition(), source, at); got.Status != "offline" {
		t.Fatal(got)
	}
}
func TestServiceOperatorConfigHasNoImplicitLab(t *testing.T) {
	const w = serviceTestSpace
	cfg := serviceConfig{Workspaces: []string{w}, Inputs: []fileBinding{{Workspace: w, Service: "shop", Source: "web", Environment: "test", Resource: "proxy", Format: "nginx", Path: filepath.Join(t.TempDir(), "web.jsonl")}}}
	if cfg.validate(true) == nil || cfg.validate(false) != nil {
		t.Fatal("gateway must be explicit")
	}
	cfg.Lab = &serviceLab{Workspace: w, Socket: filepath.Join(t.TempDir(), "control.sock"), ShopPort: 18001, SecondPort: 18002}
	if cfg.validate(false) == nil || cfg.validate(true) != nil || cfg.Lab.Seconds != 600 {
		t.Fatal("private lab default")
	}
	cfg.Lab.Approvers = []string{"duty"}
	cfg.Lab.Proposers = []string{"duty"}
	if cfg.validate(true) == nil {
		t.Fatal("Team requires two actors")
	}
	cfg.Lab = nil
	b := cfg.Inputs[0]
	b.Service = "another"
	cfg.Inputs = append(cfg.Inputs, b)
	if cfg.validate(false) == nil {
		t.Fatal("one source path per approved service")
	}
}

func TestServiceCatalogRejectsTeamDowngrade(t *testing.T) {
	f := serviceFixture(t)
	f.setup(serviceTestSpace)
	if _, err := f.s.DB.Exec("UPDATE service_spaces SET profile='team' WHERE w=?", serviceTestSpace); err != nil {
		t.Fatal(err)
	}
	if f.s.ConfigureServices(t.Context(), "", "lite", false, nil) != errServiceMode {
		t.Fatal("expected paired profile check")
	}
}
