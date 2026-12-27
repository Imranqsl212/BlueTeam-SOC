package serviceinput_test

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	fixtures "bluesoc/tests/serviceinput"
)

func observations(t testing.TB, input []fixtures.Sample) []model.Event {
	t.Helper()
	ret := make([]model.Event, 0, len(input))
	for _, row := range input {
		ret = append(ret, event(t, binding(row.Format), string(row.Row)))
	}
	return ret
}

func TestTrafficCountsSurviveBackfillAndReload(t *testing.T) {
	end := time.Date(2026, 3, 10, 11, 0, 0, 999000000, time.UTC)
	for _, tc := range []struct {
		input                    []fixtures.Sample
		requests, denied, orders int
	}{
		{fixtures.Scenario(end), 10, 6, 2},
		{fixtures.Control(end.Add(-time.Minute)), 20, 0, 4},
	} {
		events := observations(t, tc.input)
		got := serviceinput.Correlate(events)
		if len(got) != tc.requests {
			t.Fatalf("expected %d unique requests, got %d", tc.requests, len(got))
		}
		denied, orders := 0, 0
		for _, r := range got {
			if !r.Counted || r.Confidence != "paired" || r.ProxyID == "" || r.AppID == "" || r.ProxyID == r.AppID ||
				r.Decision != "PASSED" || r.LatencyMS != 21 || r.Workspace != "svc-demo" || r.Service != "shop" ||
				r.Environment != "production" || r.RequestID == "" {
				t.Fatalf("incomplete request: %+v", r)
			}
			switch {
			case r.Route == "/api/login" && r.Status == 401 && r.Auth == "denied":
				denied++
			case r.Route == "/api/login" && r.Status == 200 && r.Auth == "success":
			case r.Route == "/api/orders" && r.Status == 200 && r.Auth == "":
				orders++
			default:
				t.Fatalf("unexpected request: %+v", r)
			}
		}
		if denied != tc.denied || orders != tc.orders {
			t.Fatalf("got denied %d, orders %d", denied, orders)
		}
		slices.Reverse(events)
		// Mirror a store which decodes numbers to float64. Include an
		// identical retry of every observation in the reversed stream.
		b, err := json.Marshal(append(events, events...))
		if err != nil {
			t.Fatal(err)
		}
		var reloaded []model.Event
		if err := json.Unmarshal(b, &reloaded); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, serviceinput.Correlate(reloaded)) {
			t.Fatal("a retry, out-of-order arrival or reload changed the request count or its evidence")
		}
	}
}

func TestEvidenceScopeAndAmbiguity(t *testing.T) {
	proxy := event(t, binding("nginx"), rows(t, "nginx")[1])
	app := event(t, binding("app"), rows(t, "app")[1])
	if got := serviceinput.Correlate([]model.Event{proxy}); len(got) != 1 || got[0].Confidence != "proxy_only" ||
		got[0].Auth != "" || !got[0].Counted {
		t.Fatal("a proxy alone has no confirmed login outcome")
	}
	if got := serviceinput.Correlate([]model.Event{app}); len(got) != 1 || got[0].Confidence != "app_only" ||
		got[0].Decision != "" || !got[0].Counted {
		t.Fatal("an application alone has no gateway decision")
	}
	clone := func(e model.Event) model.Event {
		e.Attrs = maps.Clone(e.Attrs)
		return e
	}
	for _, change := range []func(*model.Event){
		func(e *model.Event) { e.Workspace = "svc-other" },
		func(e *model.Event) { e.Source = "different-stream" },
		func(e *model.Event) { e.Host, e.Attrs["service"] = "second", "second" },
		func(e *model.Event) { e.Attrs["environment"] = "staging" },
	} {
		other := clone(app)
		change(&other)
		got := serviceinput.Correlate([]model.Event{proxy, other})
		if len(got) != 2 || got[0].Confidence != "app_only" || got[1].Confidence != "proxy_only" ||
			!got[0].Counted || !got[1].Counted {
			t.Fatalf("scope crossed: %+v", got)
		}
	}
	for _, tc := range []struct {
		reason string
		change func(proxy, app *model.Event)
	}{
		{"different_request", func(_, e *model.Event) { e.Attrs["method"] = "GET" }},
		{"different_request", func(_, e *model.Event) { e.Attrs["route"] = "/api/orders" }},
		{"clock_gap", func(_, e *model.Event) { e.TS = "2026-03-10T11:06:10.000000001Z" }},
		{"gateway_rejected", func(e, _ *model.Event) { e.Attrs["decision"] = "REJECTED" }},
	} {
		a, b := clone(proxy), clone(app)
		tc.change(&a, &b)
		got := serviceinput.Correlate([]model.Event{a, b})
		if len(got) != 2 {
			t.Fatalf("ambiguous rows must remain accessible: %+v", got)
		}
		for _, r := range got {
			if r.Confidence != "ambiguous" || r.Reason != tc.reason || r.Counted != (r.ProxyID != "") ||
				r.ProxyID != "" && r.AppID != "" {
				t.Fatalf("uncertain link: %+v", r)
			}
		}
	}
	second := clone(app)
	second.ID += "-another"
	reused := serviceinput.Correlate([]model.Event{proxy, app, second})
	if len(reused) != 3 {
		t.Fatalf("reused ID obscured evidence: %+v", reused)
	}
	for _, r := range reused {
		if r.Confidence != "ambiguous" || r.Reason != "reused_request_id" || r.Counted != (r.ProxyID != "") {
			t.Fatalf("reused request IDs cannot confirm authentication: %+v", r)
		}
	}
}

func TestUntrustedRequestID(t *testing.T) {
	for _, tc := range []struct{ trustProxy, trustApp bool }{{true, false}, {false, false}, {false, true}} {
		p, a := binding("nginx"), binding("app")
		p.TrustedRequestID, a.TrustedRequestID = tc.trustProxy, tc.trustApp
		proxy := event(t, p, rows(t, "nginx")[1])
		app := event(t, a, rows(t, "app")[1])
		if (proxy.Attrs["request_id"] != nil) != tc.trustProxy || (app.Attrs["request_id"] != nil) != tc.trustApp {
			t.Fatal("trusted identity must depend on source settings")
		}
		got := serviceinput.Correlate([]model.Event{proxy, app})
		if len(got) != 2 || got[0].Counted || !got[1].Counted || got[1].Auth != "" ||
			got[0].Confidence == "paired" || got[1].Confidence == "paired" {
			t.Fatalf("incomplete bindings cannot assert a pair: %+v", got)
		}
	}
}

func TestUnkeyedCountOnlyAppliesToPossibleCounterparts(t *testing.T) {
	clock := time.Date(2026, 3, 10, 10, 30, 0, 0, time.UTC)
	for _, trust := range []struct{ proxy, app bool }{{true, false}, {false, false}, {false, true}} {
		p, a := binding("nginx"), binding("app")
		p.TrustedRequestID, a.TrustedRequestID = trust.proxy, trust.app
		app := event(t, a, rows(t, "app")[1])
		app.TS = clock.Format(time.RFC3339Nano)
		for _, tc := range []struct {
			delta    time.Duration
			method   string
			route    string
			training bool
			count    bool
		}{
			{0, "POST", "/api/login", false, false},
			{-5 * time.Minute, "POST", "/api/login", false, false},
			{5 * time.Minute, "POST", "/api/login", false, false},
			{-5*time.Minute - 1, "POST", "/api/login", false, true},
			{5*time.Minute + 1, "POST", "/api/login", false, true},
			{0, "GET", "/api/login", false, true},
			{0, "POST", "/api/orders", false, true},
			{0, "POST", "/api/login", true, true},
		} {
			proxy := event(t, p, rows(t, "nginx")[1])
			proxy.TS = clock.Add(tc.delta).Format(time.RFC3339Nano)
			proxy.Attrs["method"], proxy.Attrs["route"] = tc.method, tc.route
			if tc.training {
				proxy.Attrs["source_id"] = "example-nginx"
			}
			// Distant proxies arrive out of order, before and after the selected range.
			early, late := proxy, proxy
			early.ID, early.TS = "early", clock.Add(-time.Hour).Format(time.RFC3339Nano)
			late.ID, late.TS = "late", clock.Add(time.Hour).Format(time.RFC3339Nano)
			items := []model.Event{late, app, early, proxy}
			got := serviceinput.Correlate(items)
			slices.Reverse(items)
			if len(got) != 4 || !reflect.DeepEqual(got, serviceinput.Correlate(items)) {
				t.Fatal("an untrusted row was paired or depended on arrival order")
			}
			for _, r := range got {
				if r.AppID == app.ID {
					if r.Counted != tc.count || r.ProxyID != "" || r.Training ||
						(r.Reason == "possible_unkeyed_proxy") != (trust.app && !tc.count) {
						t.Fatalf("wrong count with trust=%v, case=%v: %+v", trust, tc, r)
					}
				} else if !r.Counted || r.Auth != "" {
					t.Fatal("a proxy lost its count or inherited untrusted authentication")
				}
			}
		}
	}
}

func TestExactFilters(t *testing.T) {
	proxy := event(t, binding("nginx"), rows(t, "nginx")[1])
	app := event(t, binding("app"), rows(t, "app")[1])
	process := event(t, binding("linux"), rows(t, "linux")[3])
	at, err := time.Parse(time.RFC3339Nano, proxy.TS)
	if err != nil {
		t.Fatal(err)
	}
	id := proxy.Attrs["request_id"].(string)
	match := serviceinput.Filter{
		Workspace: "svc-demo", Service: "shop", Environment: "production", Resource: "edge-one",
		SourceID: "nginx-one", Kind: "http_request", Route: "/api/login", Method: "POST",
		Status: 401, RequestID: id, Decision: "REJECTED_DRY_RUN", From: at, To: at,
	}
	if !serviceinput.Match(proxy, match) || serviceinput.Match(app, match) || !serviceinput.Match(app, serviceinput.Filter{Auth: "denied", RequestID: id}) ||
		!serviceinput.Match(process, serviceinput.Filter{Process: "worker"}) || serviceinput.Match(process, serviceinput.Filter{Process: "work"}) {
		t.Fatal("failed exact predicate or inclusive boundary")
	}
	for _, f := range []serviceinput.Filter{
		{Workspace: "svc-another"}, {Service: "second"}, {Environment: "staging"},
		{From: at.Add(time.Nanosecond)}, {To: at.Add(-time.Nanosecond)}, {Kind: "login"},
		{Method: "post"}, {Status: 200}, {Auth: "denied"}, {Route: "/api/log"}, {RequestID: id[:10]},
	} {
		if serviceinput.Match(proxy, f) {
			t.Fatalf("unexpected match for %+v", f)
		}
	}
	other := proxy
	other.Product = "unknown"
	if serviceinput.Match(other, serviceinput.Filter{}) || len(serviceinput.Correlate([]model.Event{other, process})) != 0 {
		t.Fatal("unrelated evidence entered service request views")
	}
}
