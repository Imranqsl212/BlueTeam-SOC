package servicesignals

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

var origin = time.Date(2026, 1, 3, 11, 55, 0, 0, time.UTC)
var scope = Scope{Workspace: "svc-test", Service: "alpha", Environment: "test", ExpectedProcesses: map[string][]string{"node": {"server"}}}

func fact(second int, kind, source string, attrs map[string]any) model.Event {
	attrs["service"] = scope.Service
	attrs["source_id"] = source
	attrs["environment"] = scope.Environment
	return model.Event{Workspace: scope.Workspace, Host: scope.Service, Source: "services", Kind: kind, Product: serviceinput.Product,
		ID: fmt.Sprintf("%s-%03d", source, second), TS: origin.Add(time.Duration(second) * time.Second).Format(time.RFC3339Nano), Attrs: attrs}
}

func httpHalf(second int, source, outcome string, status, latency int) model.Event {
	a := map[string]any{"method": "POST", "route": "/api/login", "request_id": fmt.Sprintf("%032x", second),
		"reader": source + "/1", "status": status, "latency_ms": latency}
	if source == "app" && outcome != "" {
		a["auth"] = outcome
	}
	return fact(second, "http_request", source, a)
}

func TestDirectFactsLateStartAndScope(t *testing.T) {
	lost := fact(1, "reader_status", "app", map[string]any{"state": "offline"})
	stop := fact(2, "service_stop", "node", map[string]any{"unit": "server.service"})
	started := fact(3, "service_start", "node", map[string]any{"unit": "server.service"})
	ok := fact(4, "reader_status", "app", map[string]any{"state": "restored"})
	clean := []model.Event{
		fact(5, "process_observed", "node", map[string]any{"process": "server"}),
		fact(6, "process_observed", "other", map[string]any{"process": "worker"}),
		fact(7, "login", "app", map[string]any{"auth": "success"}),
	}
	for _, k := range []string{"workspace", "service", "environment", "timestamp"} {
		outside := fact(8, "login", "app", map[string]any{"auth": "role_changed"})
		switch k {
		case "workspace":
			outside.Workspace = "svc-next"
		case "service":
			outside.Host = "beta"
		case "environment":
			outside.Attrs[k] = "production"
		case "timestamp":
			outside.TS = "unknown"
		}
		clean = append(clean, outside)
	}
	if len(Evaluate(scope, clean)) != 0 {
		t.Fatal("inferred a signal from a permitted or unrelated event")
	}
	for _, e := range []model.Event{lost, stop} {
		result := Evaluate(scope, []model.Event{e})
		if len(result) != 1 || !result[0].Active || result[0].Severity != "medium" || result[0].Trigger != e.ID {
			t.Fatal(result)
		}
	}
	events := append(clean, started, ok, lost, stop, fact(9, "login", "app", map[string]any{"auth": "role_changed"}),
		fact(10, "process_start", "node", map[string]any{"process": "worker"}), httpHalf(11, "app", "admin_success", 200, 8))
	a := Evaluate(scope, events)
	slices.Reverse(events)
	if !reflect.DeepEqual(a, Evaluate(scope, events)) {
		t.Fatal("changed with input order")
	}
	got := map[string]int{}
	for _, f := range a {
		if f.Active {
			got[f.Rule]++
		} else if (f.Rule == Lost || f.Rule == Stopped) && (!f.Conclusive || f.Trigger != started.ID && f.Trigger != ok.ID) {
			t.Fatal(f)
		}
	}
	if !reflect.DeepEqual(got, map[string]int{Unexpected: 1, AdminChange: 2}) {
		t.Fatal(a)
	}
}

func TestRefusalsRequirePairedOutcomes(t *testing.T) {
	var proxy, both []model.Event
	for i := 1; i <= 8; i++ {
		status, auth := 401, "denied"
		if i > 4 {
			status, auth = 200, "success"
		}
		p, a := httpHalf(i, "nginx", "", status, 5), httpHalf(i, "app", auth, status, 6)
		proxy = append(proxy, p)
		both = append(both, p, a)
	}
	for _, e := range [][]model.Event{proxy, both[:8]} {
		for _, f := range Evaluate(scope, e) {
			if f.Active {
				t.Fatal("insufficient pairs", f)
			}
		}
	}
	a := Evaluate(scope, both)
	if len(a) != 2 || a[0].Active || a[1].Rule != AuthDenials || !a[1].Active || a[1].Count != 8 || a[1].Severity != "high" || len(a[1].Evidence) != 16 {
		t.Fatal(a)
	}
	deployment := fact(4, "deploy", "app", map[string]any{})
	a = Evaluate(scope, append(both, deployment))
	if a[1].Severity != "medium" || !strings.Contains(a[1].Reason, "deployment") || !slices.Contains(a[1].Evidence, deployment.ID) {
		t.Fatal(a)
	}
	// Same sustained ratio in the next minute does not prove recovery.
	for i := 61; i <= 68; i++ {
		status, auth := 401, "denied"
		if i > 64 {
			status, auth = 200, "success"
		}
		both = append(both, httpHalf(i, "nginx", "", status, 6), httpHalf(i, "app", auth, status, 6))
	}
	f := Evaluate(scope, both)[1]
	if f.Active || f.Conclusive {
		t.Fatal(f)
	}
}

func TestAvailabilityAndBucketEdges(t *testing.T) {
	var e []model.Event
	for i := 1; i <= 10; i++ {
		e = append(e, httpHalf(i, "nginx", "", 200, 150), httpHalf(i+60, "nginx", "", 200, 1000))
	}
	f := Evaluate(scope, e)[0]
	if f.Rule != APIErrors || !f.Active || !strings.Contains(f.Reason, "1000.0 ms") {
		t.Fatal(f)
	}
	for i := 1; i < 20; i += 2 {
		e[i].Attrs["latency_ms"] = 125
		if i >= 15 {
			e[i].Attrs["status"] = 502
		}
	}
	f = Evaluate(scope, e)[0]
	if !f.Active || f.Severity != "medium" || !strings.Contains(f.Reason, "3 of 10") {
		t.Fatal(f)
	}
	e[1].Attrs["decision"] = "REJECTED_DRY_RUN"
	e[3].Attrs["decision"] = "REJECTED"
	reqs := serviceinput.Correlate(e)
	traffic, buckets := Summarize(reqs, origin, origin.Add(70*time.Second), "/api/login", 2)
	if traffic.Limited != 1 || traffic.Predicted != 1 || traffic.Requests != 19 || traffic.Errors != 2 || buckets[1].Requests != 9 || buckets[0].Limited != 0 || traffic.P95 != 150 {
		t.Fatal(traffic, buckets)
	}
	empty, none := Summarize(reqs, origin, origin, "", 0)
	if len(none) != 0 || empty.Requests != 0 {
		t.Fatal(empty, none)
	}
}
