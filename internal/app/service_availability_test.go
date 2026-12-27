package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
)

const (
	readinessID  = "svc-lab/shop/production"
	localSources = "services/shop/sources"
	monitorPath  = localSources + "/readiness"
)

func readinessBinding(port int) fileBinding {
	return fileBinding{Workspace: serviceTestSpace, Service: "shop", Environment: "production", Source: "readiness",
		Format: "availability", Resource: "app", LocalCheck: &localCheckConfig{Port: port}}
}

func monitorConsent() obj {
	return obj{"id": "readiness", "mode": "live", "format": "availability", "resource": "app",
		"trusted_request_id": false, "confirm_local_check": true}
}

func configuredReadiness(t *testing.T, b fileBinding) *serviceTest {
	t.Helper()
	f := serviceFixture(t)
	projectionCheck(t, f.s.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "lite", false, nil))
	f.call(serviceTestSpace, "services", shopDefinition(), 200, nil)
	return f
}

func (f *serviceTest) readiness(status, reason string) serviceAvailability {
	f.t.Helper()
	var detail serviceDetail
	f.call(serviceTestSpace, "services/shop", nil, 200, &detail)
	a := detail.Service.Availability
	if a == nil || a.Status != status || a.Reason != reason || a.Interval != 30 || a.Source != "readiness" {
		f.t.Fatalf("expected %s/%s, got %+v", status, reason, a)
	}
	if detail.Traffic.Requests != 0 || detail.Service.Status == "healthy" || detail.Service.Last != "" {
		f.t.Fatal("an application check must not count as traffic or establish log coverage")
	}
	return *a
}

func localApp(t *testing.T, handler http.HandlerFunc) fileBinding {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return readinessBinding(srv.Listener.Addr().(*net.TCPAddr).Port)
}

func TestServiceLocalCheckConfiguration(t *testing.T) {
	for _, modify := range []func(b *fileBinding){
		func(b *fileBinding) { b.LocalCheck = nil },
		func(b *fileBinding) { b.LocalCheck.Port = 1023 },
		func(b *fileBinding) { b.LocalCheck.Port = 65536 },
		func(b *fileBinding) { b.Format = "nginx" },
		func(b *fileBinding) { b.Fleet = &serviceFleetBinding{} },
		func(b *fileBinding) { b.ExpectedProcesses = []string{"example"} },
		func(b *fileBinding) { b.Path = filepath.Join(t.TempDir(), "other.jsonl") },
	} {
		b := readinessBinding(38100)
		modify(&b)
		cfg := serviceConfig{Workspaces: []string{serviceTestSpace}, Inputs: []fileBinding{b}}
		if cfg.validate(false) == nil {
			t.Fatal("accepted an ambiguous monitor configuration", b)
		}
	}
	good := readinessBinding(38100)
	cfg := serviceConfig{Workspaces: []string{serviceTestSpace}, Inputs: []fileBinding{good}}
	projectionCheck(t, cfg.validate(false))
	cfg.Receivers = []serviceReceiver{{Workspace: serviceTestSpace, Service: "shop", ID: "duty", Channel: "webhook", Port: 38100}}
	if cfg.validate(false) == nil {
		t.Fatal("overlap with receiver")
	}
	cfg.Receivers = nil
	alt := readinessBinding(38101)
	alt.Source = "other"
	cfg.Inputs = append(cfg.Inputs, alt)
	if cfg.validate(false) == nil {
		t.Fatal("two monitors for one service")
	}
	cfg.Inputs[1].Service = "another"
	cfg.Inputs[1].LocalCheck.Port = 38100
	if cfg.validate(false) == nil {
		t.Fatal("overlapping checks")
	}
	cfg.Inputs[1].LocalCheck.Port = 38101
	for i := 2; i < 16; i++ {
		b := readinessBinding(38100 + i)
		b.Service = "site" + strconv.Itoa(i)
		cfg.Inputs = append(cfg.Inputs, b)
	}
	projectionCheck(t, cfg.validate(false))
	extra := readinessBinding(38116)
	extra.Service = "extra"
	cfg.Inputs = append(cfg.Inputs, extra)
	if cfg.validate(false) == nil {
		t.Fatal("unbounded monitor pool")
	}
}

func TestServiceLocalCheckRejectsAmbiguousConsentAndSettings(t *testing.T) {
	b := readinessBinding(49135)
	f := configuredReadiness(t, b)
	raw := encode(serviceConfig{Workspaces: []string{serviceTestSpace}, Inputs: []fileBinding{b}})
	for _, bad := range []string{`"port":49136,"port":49135`, `"PoRt":49135`, `"address":"other","port":49135`, `"port":49136,"\u0070ort":49135`} {
		path := filepath.Join(t.TempDir(), "config.json")
		projectionCheck(t, os.WriteFile(path, []byte(strings.Replace(raw, `"port":49135`, bad, 1)), 0600))
		if err := f.s.ConfigureServices(t.Context(), path, "lite", false, nil); !errors.Is(err, errServiceConfig) {
			t.Fatal("ambiguous settings", bad, err)
		}
	}
	consent := encode(monitorConsent())
	for _, bad := range []string{`"confirm_local_check":false,"confirm_local_check":true`, `"confirm_local_check":null`, `"Confirm_Local_Check":true`} {
		payload := strings.Replace(consent, `"confirm_local_check":true`, bad, 1)
		if !json.Valid([]byte(payload)) || payload == consent {
			t.Fatal("invalid test vector")
		}
		request := &http.Request{Body: io.NopCloser(strings.NewReader(payload))}
		var target bool
		var id, format, mode, resource string
		var trusted bool
		if adminBody(request, map[string]any{"confirm_local_check": &target, "trusted_request_id": &trusted, "id": &id, "mode": &mode, "format": &format, "resource": &resource}) == nil {
			t.Fatal("ambiguous consent")
		}
	}
}

func TestServiceAvailabilityConsentAndResponseMinimization(t *testing.T) {
	var count atomic.Int32
	b := localApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/healthz" || r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.ContentLength != 0 {
			t.Error("unexpected application request")
		}
		count.Add(1)
		w.Header().Set("X-Blue-SOC-Service", readinessID)
		w.Header().Set("Set-Cookie", "example=private-test-header")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("private-test-body"))
	})
	f := configuredReadiness(t, b)
	const w = serviceTestSpace
	poll := func() {
		t.Helper()
		_, err := f.s.pollApplication(t.Context(), b)
		projectionCheck(t, err)
	}
	initial := f.call(w, "services", nil, 200, nil)
	if !strings.Contains(initial, `"via":"local-check"`) || strings.Contains(initial, "local_check") ||
		strings.Contains(initial, strconv.Itoa(b.LocalCheck.Port)) {
		t.Fatal("the public connector exposed the operator target or omitted transport")
	}
	for _, k := range []string{"port", "url", "path", "trusted_request_id", "confirm_local_check", "mode", "id", "resource"} {
		args := monitorConsent()
		switch k {
		case "trusted_request_id":
			args[k] = true
		case "confirm_local_check":
			args[k] = false
		case "mode":
			args[k] = "import"
		default:
			args[k] = "alternative"
		}
		f.call(w, localSources, args, 400, nil)
	}
	for k := range monitorConsent() {
		args := monitorConsent()
		delete(args, k)
		f.call(w, localSources, args, 400, nil)
	}
	poll()
	if count.Load() != 0 {
		t.Fatal("checked an unregistered application")
	}
	f.call(w, localSources, monitorConsent(), 200, nil)
	f.readiness("waiting", "")
	f.call(w, monitorPath+"/import", obj{"data": `{"outcome":"up"}`}, 400, nil)
	poll()
	poll()
	a := f.readiness("up", "")
	if a.Checked == "" || a.Checked != a.LastOK || a.Failures != 0 || a.HTTPStatus != 200 || count.Load() != 1 {
		t.Fatal(a, count.Load())
	}
	var page servicePage
	result := f.call(w, "services/shop/events?kind=availability", nil, 200, &page)
	if len(page.Events) != 1 || page.Events[0].Attrs["outcome"] != "up" {
		t.Fatal("lost evidence")
	}
	// A status search without an explicit kind includes local checks.
	// A route search is narrower and must not infer a request from a probe.
	var statusPage, requests servicePage
	f.call(w, "services/shop/events?status=200", nil, 200, &statusPage)
	f.call(w, "services/shop/events?status=200&kind=http_request", nil, 200, &requests)
	if len(statusPage.Events) != 1 || statusPage.Events[0].ID != page.Events[0].ID || len(requests.Events) != 0 {
		t.Fatal("status or kind lost the readiness distinction")
	}
	var original string
	projectionCheck(t, f.s.DB.QueryRow("SELECT raw FROM originals WHERE w=? AND id=?", w, page.Events[0].ID).Scan(&original))
	var report serviceReport
	result += original + f.call(w, shopReport, nil, 200, &report) + f.call(w, "services", nil, 200, nil)
	if report.Availability == nil || *report.Availability != a || !slices.Contains(report.Codes, "local_check") ||
		!slices.Contains(report.Codes, "coverage") || report.Sources[0].Format != "availability" {
		t.Fatal("report lost readiness or absence of coverage")
	}
	for _, bad := range []string{"private-test", "Set-Cookie", "127.0.0.1", "healthz", "checkpoint", `"port":`, b.localCheckID()} {
		if strings.Contains(result, bad) {
			t.Fatal("unsafe field", bad)
		}
	}
	f.call(w, monitorPath+"/pause", obj{}, 200, nil)
	f.readiness("paused", "")
	poll()
	f.call(w, monitorPath+"/resume", obj{}, 200, nil)
	if fresh := f.readiness("waiting", ""); fresh.Checked != "" || fresh.LastOK != a.Checked {
		t.Fatal("stale success after resume")
	}
	poll()
	f.readiness("up", "")
	f.call(w, monitorPath+"/revoke", obj{}, 200, nil)
	poll()
	f.readiness("revoked", "")
	f.call(w, monitorPath+"/resume", obj{}, 400, nil)
	if count.Load() != 2 {
		t.Fatal("unexpected checks", count.Load())
	}
}

func TestServiceLocalCheckTransportAndFreshness(t *testing.T) {
	var redirected atomic.Int32
	other := localApp(t, func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		w.Header().Set("X-Blue-SOC-Service", readinessID)
		w.WriteHeader(200)
	})
	for _, tc := range []struct {
		name    string
		labels  []string
		code    int
		outcome string
	}{
		{"recognized", []string{readinessID}, 204, "up"},
		{"failure", []string{readinessID}, 503, "http"},
		{"missing", nil, 200, "identity"},
		{"other site", []string{"svc-lab/second/production"}, 200, "identity"},
		{"other workspace", []string{"svc-other/shop/production"}, 200, "identity"},
		{"repeated", []string{readinessID, readinessID}, 204, "identity"},
		{"redirect", []string{readinessID}, 302, "http"},
		{"other environment", []string{"svc-lab/shop/training"}, 503, "identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := localApp(t, func(w http.ResponseWriter, r *http.Request) {
				for _, id := range tc.labels {
					w.Header().Add("X-Blue-SOC-Service", id)
				}
				w.Header().Set("Location", "http://127.0.0.1:"+strconv.Itoa(other.LocalCheck.Port)+"/healthz")
				w.WriteHeader(tc.code)
			})
			got := checkApplication(t.Context(), b)
			if got.Outcome != tc.outcome || got.Status != tc.code || !got.Valid() {
				t.Fatal(got)
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("followed a redirect")
	}
	slow := localApp(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	if a := checkApplication(ctx, slow); a.Outcome != "timeout" || !a.Valid() {
		t.Fatal("deadline", a)
	}
	f := configuredReadiness(t, other)
	f.call(serviceTestSpace, localSources, monitorConsent(), 200, nil)
	_, err := f.s.pollApplication(t.Context(), other)
	projectionCheck(t, err)
	a := f.readiness("up", "")
	at, err := time.Parse(time.RFC3339Nano, a.Checked)
	projectionCheck(t, err)
	src := f.readerState("readiness").serviceSource
	for _, d := range []time.Duration{-time.Nanosecond, 75*time.Second + time.Nanosecond} {
		stale := describeReadiness(f.s.describeSource(serviceTestSpace, shopDefinition(), src, at.Add(d)))
		if stale.Status != "unknown" || stale.Reason != "stale" || stale.LastOK != a.LastOK {
			t.Fatal(stale)
		}
	}
	if a := describeReadiness(f.s.describeSource(serviceTestSpace, shopDefinition(), src, at.Add(75*time.Second))); a.Status != "up" {
		t.Fatal(a)
	}
	cp := src
	cp.Readiness = &localReadiness{Outcome: "up", HTTPStatus: 200}
	if a := describeReadiness(cp); a.Status != "unknown" {
		t.Fatal("partial confirmation treated as current")
	}
}

func TestServiceAvailabilityCaseRecoveryAndQuietTraffic(t *testing.T) {
	b := readinessBinding(50231)
	f := configuredReadiness(t, b)
	const w = serviceTestSpace
	f.s.services.Receivers = []serviceReceiver{{Workspace: w, Service: "shop", ID: "duty", Port: 53432, Channel: "webhook"}}
	f.call(w, "services/shop/notifications/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	f.call(w, localSources, monitorConsent(), 200, nil)
	at := time.Now().Add(-65 * time.Second)
	save := func(sec int, outcome string, code int) {
		t.Helper()
		before := f.readerState(b.Source)
		observation := serviceinput.Availability{Outcome: outcome, Status: code, LatencyMS: 3}
		projectionCheck(t, f.s.saveApplicationCheck(t.Context(), b, before.generation, at.Add(time.Duration(sec)*time.Second), observation))
	}
	save(0, "http", 503)
	if a := f.readiness("down", "http"); a.HTTPStatus != 503 || a.Failures != 1 || len(f.readerIssues()) != 0 {
		t.Fatal(a)
	}
	save(30, "identity", 200)
	if a := f.readiness("unknown", "identity"); a.LastOK != "" || a.Failures != 2 {
		t.Fatal(a)
	}
	opened := f.readerIssues()
	if len(opened) != 1 || opened[0].Rule != servicesignals.Availability || opened[0].Status != "open" ||
		opened[0].Subject != "readiness/app" || len(opened[0].Case.EventIDs) != 2 || opened[0].Count != 2 || opened[0].Case.Version != 1 {
		t.Fatal(opened)
	}
	save(60, "timeout", 0)
	if a := f.readiness("down", "timeout"); a.Failures != 3 || a.HTTPStatus != 0 {
		t.Fatal(a)
	}
	if still := f.readerIssues(); len(still) != 1 || still[0].Case.Version != 1 {
		t.Fatal("duplicated initial decision", still)
	}
	if got := f.readerState(b.Source); got.Status != "healthy" || got.Gap != "" {
		t.Fatal("reader and application status confused", got.sourceStats)
	}
	state := f.readerState(b.Source)
	err := f.s.saveApplicationCheck(t.Context(), b, state.generation, at.Add(30*time.Second), serviceinput.Availability{Outcome: "up", Status: 200})
	if !errors.Is(err, stale) {
		t.Fatal("late result superseded a failure", err)
	}
	save(61, "up", 204)
	if a := f.readiness("up", ""); a.Failures != 0 || a.LastOK != a.Checked || a.HTTPStatus != 204 {
		t.Fatal(a)
	}
	recovered := f.readerIssues()
	if len(recovered) != 1 || recovered[0].ID != opened[0].ID || recovered[0].Status != "recovered" ||
		recovered[0].Case.Disposition != "open" || recovered[0].Case.Version != 2 ||
		!slices.Equal(opened[0].Case.EventIDs, recovered[0].Case.EventIDs) {
		t.Fatal(recovered)
	}
	var q servicenotify.Snapshot
	f.call(w, "services/shop/notifications", nil, 200, &q)
	if q.Pending != 2 || len(q.Deliveries) != 2 || q.Deliveries[0].Kind == q.Deliveries[1].Kind {
		t.Fatal(q)
	}
	var report serviceReport
	f.call(w, shopReport+"?case="+opened[0].ID, nil, 200, &report)
	if len(report.History) != 2 || report.History[0].Action != "recovered" || report.History[1].Action != "opened" {
		t.Fatal(report.History)
	}
	save(62, "connection", 0)
	if a := f.readiness("down", "connection"); a.Failures != 1 || a.LastOK == "" || a.LastOK == a.Checked {
		t.Fatal(a)
	}
	if more := f.readerIssues(); len(more) != 1 || more[0].Status != "recovered" {
		t.Fatal("skipped intervening recovery", more)
	}
	save(63, "http", 502)
	if more := f.readerIssues(); len(more) != 2 || more[0].Status != "open" || more[0].ID == opened[0].ID {
		t.Fatal("no new episode", more)
	}
}

func TestServiceLocalCheckPauseWinsInFlight(t *testing.T) {
	const w = serviceTestSpace
	for _, action := range []string{"pause", "revoke"} {
		t.Run(action, func(t *testing.T) {
			reached, release := make(chan struct{}), make(chan struct{})
			b := localApp(t, func(w http.ResponseWriter, r *http.Request) {
				close(reached)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("X-Blue-SOC-Service", readinessID)
				w.WriteHeader(204)
			})
			f := configuredReadiness(t, b)
			f.call(w, localSources, monitorConsent(), 200, nil)
			done := make(chan error, 1)
			go func() {
				_, err := f.s.pollApplication(t.Context(), b)
				done <- err
			}()
			select {
			case <-reached:
			case <-time.After(4 * time.Second):
				t.Fatal("monitor not started")
			}
			f.call(w, monitorPath+"/"+action, obj{}, 200, nil)
			if action == "pause" {
				f.call(w, monitorPath+"/resume", obj{}, 200, nil)
			}
			close(release)
			projectionCheck(t, <-done)
			if got := f.readerState(b.Source); got.Accepted != 0 || got.Checked != "" {
				t.Fatal("recorded a disallowed result", got.sourceStats)
			}
			if action == "pause" {
				f.readiness("waiting", "")
			} else {
				f.readiness("revoked", "")
			}
		})
	}
}

func TestServiceLocalCheckRestartAndReplacement(t *testing.T) {
	var first, other atomic.Int32
	handler := func(n *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.Header().Set("X-Blue-SOC-Service", readinessID)
			w.WriteHeader(204)
		}
	}
	b := localApp(t, handler(&first))
	replacement := localApp(t, handler(&other))
	f := configuredReadiness(t, b)
	const w = serviceTestSpace
	f.call(w, localSources, monitorConsent(), 200, nil)
	func() {
		stop := f.s.StartServiceWorkers(t.Context())
		defer stop()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if f.readerState(b.Source).Accepted == 1 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("worker did not record an observation")
	}()
	before := f.readiness("up", "")
	file := filepath.Join(t.TempDir(), "monitor.db")
	projectionCheck(t, f.s.Backup(t.Context(), file))
	copy := filepath.Join(t.TempDir(), "restored.db")
	projectionCheck(t, Restore(t.Context(), file, copy))
	s, err := Open(copy, Seed{}, false)
	projectionCheck(t, err)
	defer s.DB.Close()
	g := serviceTest{t, s, s.Handler("127.0.0.1", http.NotFoundHandler())}
	load := func(cfg *fileBinding) {
		t.Helper()
		path := ""
		if cfg != nil {
			path = serviceFleetConfig(t, *cfg)
		}
		projectionCheck(t, s.ConfigureServices(t.Context(), path, "lite", false, nil))
	}
	load(nil)
	g.readiness("unknown", "configuration")
	load(&b)
	if a := g.readiness("up", ""); a != before {
		t.Fatal("restored status", a)
	}
	_, err = s.pollApplication(t.Context(), b)
	projectionCheck(t, err)
	load(&replacement)
	g.readiness("unknown", "configuration")
	g.call(w, monitorPath+"/pause", obj{}, 200, nil)
	g.call(w, monitorPath+"/resume", obj{}, 200, nil)
	_, err = s.pollApplication(t.Context(), replacement)
	projectionCheck(t, err)
	g.readiness("unknown", "configuration")
	replacement.Source = "replacement"
	load(&replacement)
	consent := monitorConsent()
	consent["id"] = replacement.Source
	g.call(w, localSources, consent, 400, nil)
	g.call(w, monitorPath+"/revoke", obj{}, 200, nil)
	g.call(w, localSources, consent, 200, nil)
	if first.Load() != 1 || other.Load() != 0 {
		t.Fatal("registration changed target without consent")
	}
	_, err = s.pollApplication(t.Context(), replacement)
	projectionCheck(t, err)
	if other.Load() != 1 || g.readerState(replacement.Source).Accepted != 1 {
		t.Fatal("fresh registration failed")
	}
}

func TestServiceLocalCheckStorageAndCancellation(t *testing.T) {
	b := localApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Blue-SOC-Service", readinessID)
		w.WriteHeader(200)
	})
	const w = serviceTestSpace
	f := configuredReadiness(t, b)
	f.call(w, localSources, monitorConsent(), 200, nil)
	_, err := f.s.DB.Exec("INSERT INTO service_usage(w,records,bytes) VALUES(?,?,0)", w, serviceRowLimit)
	projectionCheck(t, err)
	_, err = f.s.pollApplication(t.Context(), b)
	if !errors.Is(err, errServiceCapacity) {
		t.Fatal(err)
	}
	f.s.notePollError(t.Context(), b, err)
	f.readiness("unknown", "reader")
	if got := f.readerState(b.Source); got.Accepted != 0 || got.Reason != "storage_limit" {
		t.Fatal(got.sourceStats)
	}
	_, err = f.s.DB.Exec("DELETE FROM service_usage WHERE w=?", w)
	projectionCheck(t, err)
	_, err = f.s.pollApplication(t.Context(), b)
	projectionCheck(t, err)
	f.readiness("up", "")
	waiting := make(chan struct{})
	slow := localApp(t, func(w http.ResponseWriter, r *http.Request) {
		close(waiting)
		<-r.Context().Done()
	})
	g := configuredReadiness(t, slow)
	g.call(w, localSources, monitorConsent(), 200, nil)
	stop := g.s.StartServiceWorkers(t.Context())
	select {
	case <-waiting:
	case <-time.After(4 * time.Second):
		stop()
		t.Fatal("no local application request")
	}
	stop()
	if got := g.readerState(slow.Source); got.Accepted != 0 || got.Checked != "" || got.Status != "waiting" {
		t.Fatal("shutdown became a failure", got)
	}
}
