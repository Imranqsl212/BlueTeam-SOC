//go:build cgo

package servicenotify_test

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
	_ "github.com/mattn/go-sqlite3"
)

// Exercise the producer and queue as public packages. A disagreement here
// would roll back the case transaction, even with an empty recipient list.
func TestServiceFindingContract(t *testing.T) {
	slug := strings.Repeat("a", 40)
	scope := servicesignals.Scope{Workspace: "svc-" + slug, Service: slug, Environment: "production",
		ExpectedProcesses: map[string][]string{"node": {"server"}}}
	longRoute := "/v1/{id}/" + strings.Repeat("a", 96-len("/v1/{id}/"))
	var events []model.Event
	tick := time.Unix(1770000000, 0).UTC()
	add := func(kind, source string, a map[string]any) {
		a["service"], a["environment"], a["source_id"] = scope.Service, scope.Environment, source
		events = append(events, model.Event{Product: serviceinput.Product, ID: fmt.Sprint(len(events) + 1),
			Workspace: scope.Workspace, Host: scope.Service, Source: "services", Kind: kind, Attrs: a,
			TS: tick.Format(time.RFC3339)})
		tick = tick.Add(time.Second)
	}
	add("reader_status", "node", map[string]any{"state": "offline"})
	add("service_stop", "node", map[string]any{"unit": "server.service"})
	add("process_observed", "node", map[string]any{"process": "worker"})
	add("login", "app", map[string]any{"auth": "role_changed", "route": "/api/:region/users/{id}"})
	add("file_check", "node", map[string]any{"reader": "linux/1", "resource": "web", "file_label": "release", "integrity": "different"})
	add("cloud_management", "cloud", map[string]any{
		"action": "UpdateResource", "resource_ref": strings.Repeat("e", 32), "read_only": false, "outcome": "unconfirmed",
	})
	for range 3 {
		add("container_restart", "docker", map[string]any{"action": "restart", "container_ref": strings.Repeat("c", 32)})
	}
	for i := range 10 {
		for _, reader := range []string{"nginx", "app"} {
			a := map[string]any{"reader": reader + "/1", "request_id": fmt.Sprintf("%032x", i+1),
				"method": "POST", "latency_ms": 15, "route": "/", "status": 503}
			if i < 5 {
				a["route"], a["status"] = longRoute, 401
				if reader == "app" {
					a["auth"] = "denied"
				}
			}
			add("http_request", reader, a)
		}
	}
	add("availability", "probe", map[string]any{
		"reader": "availability/1", "resource": "app", "outcome": "http", "status": 503, "latency_ms": 7,
	})
	tick = tick.Add(29 * time.Second)
	add("availability", "probe", map[string]any{
		"reader": "availability/1", "resource": "app", "outcome": "timeout", "latency_ms": 2000,
	})
	expected := map[string]string{}
	for _, rule := range servicesignals.Catalog() {
		if rule.ID == "" || rule.Severity == "" || expected[rule.ID] != "" {
			t.Fatal("incomplete or duplicate rule in the service catalog")
		}
		expected[rule.ID] = rule.Severity
	}
	if len(expected) != 10 {
		t.Fatal("extend the delivery examples with every catalog change", len(expected))
	}
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", ":memory:")
	require(err)
	defer db.Close()
	tx, err := db.Begin()
	require(err)
	defer tx.Rollback()
	_, err = tx.Exec("CREATE TABLE services(w TEXT, sid TEXT, PRIMARY KEY(w,sid))")
	require(err)
	_, err = tx.Exec("INSERT INTO services VALUES(?,?)", scope.Workspace, scope.Service)
	require(err)
	require(servicenotify.Install(tx))
	targets := []servicenotify.Target{
		{Workspace: scope.Workspace, Service: slug, ID: slug, Channel: "webhook", Port: 1024},
		{Workspace: scope.Workspace, Service: slug, ID: "urgent", Channel: "webhook", Port: 65535},
	}
	require(servicenotify.Configure(tx, targets, scope.Workspace, slug, slug, "medium", true))
	require(servicenotify.Configure(tx, targets, scope.Workspace, slug, "urgent", "high", true))
	for i, f := range servicesignals.Evaluate(scope, events) {
		if !f.Active {
			continue
		}
		if expected[f.Rule] != f.Severity || f.Severity == "" {
			t.Fatalf("unexpected %s finding at severity %s", f.Rule, f.Severity)
		}
		delete(expected, f.Rule)
		m := servicenotify.Message{Rule: f.Rule, Severity: f.Severity, Route: f.Route, Kind: "incident",
			CaseID: fmt.Sprintf("case-%024x", i+1), Key: fmt.Sprintf("%064x", i+1)}
		require(servicenotify.Enqueue(tx, nil, scope.Workspace, slug, m))
		require(servicenotify.Enqueue(tx, targets, scope.Workspace, slug, m))
		if f.Rule == servicesignals.FileReview {
			invalid := m
			invalid.Route = "/template"
			if err := servicenotify.Enqueue(tx, targets, scope.Workspace, slug, invalid); !errors.Is(err, servicenotify.ErrInvalid) {
				t.Fatal("a file review cannot carry a route", err)
			}
			m.Kind, m.Severity = "recovery", "low"
			require(servicenotify.Enqueue(tx, targets, scope.Workspace, slug, m))
		}
		if f.Rule == servicesignals.Availability {
			if m.Route != "" || m.Severity != "medium" {
				t.Fatal("local readiness checks must not provide a request route", m)
			}
			invalid := m
			invalid.Route = "/healthz"
			if err := servicenotify.Enqueue(tx, targets, scope.Workspace, slug, invalid); !errors.Is(err, servicenotify.ErrInvalid) {
				t.Fatal("local readiness path reached the outbox", err)
			}
			tick = tick.Add(29 * time.Second)
			add("availability", "probe", map[string]any{
				"reader": "availability/1", "resource": "app", "outcome": "up", "status": 204, "latency_ms": 5,
			})
			last := events[len(events)-1:]
			result := servicesignals.Evaluate(scope, last)
			if len(result) != 1 || !result[0].Conclusive || result[0].Active || result[0].Rule != f.Rule ||
				result[0].Subject != f.Subject || result[0].Trigger != last[0].ID {
				t.Fatal("expected one matching success before queuing a recovery", result)
			}
			m.Kind, m.Severity = "recovery", "low"
			require(servicenotify.Enqueue(tx, targets, scope.Workspace, slug, m))
		}
		if f.Rule == servicesignals.AuthDenials {
			if m.Route != longRoute {
				t.Fatal("route template changed")
			}
			m.Route += "x"
			if err := servicenotify.Enqueue(tx, targets, scope.Workspace, slug, m); !errors.Is(err, servicenotify.ErrInvalid) {
				t.Fatal("accepted an overlong route", err)
			}
		}
	}
	if len(expected) != 0 {
		t.Fatal("missing findings", expected)
	}
	s, err := servicenotify.Status(tx, targets, scope.Workspace, slug)
	require(err)
	if s.Pending != 14 || len(s.Deliveries) != s.Pending || s.Dropped+s.Failed != 0 {
		t.Fatal("expected ten notices, two urgent copies and two recoveries", s)
	}
	for _, d := range s.Deliveries {
		if d.Status != "queued" || d.Receiver == "urgent" && d.Severity != "high" {
			t.Fatal(d)
		}
	}
	require(tx.Commit())
}
