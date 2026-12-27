package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/team"
)

func serviceFleetInput(d fleet.Device) fileBinding {
	return fileBinding{Workspace: serviceTestSpace, Service: "shop", Source: "node", Environment: "production",
		Resource: d.Alias, Format: "linux", ExpectedProcesses: []string{"worker"},
		Fleet: &serviceFleetBinding{Workspace: d.Workspace, DeviceID: d.ID, Units: []string{"shop.service"}, LoginOutcomes: true}}
}

func serviceFleetConfig(t *testing.T, b fileBinding) string {
	t.Helper()
	cfg := serviceConfig{Workspaces: []string{b.Workspace}, Inputs: []fileBinding{b}}
	path := filepath.Join(t.TempDir(), "test-inputs.json")
	projectionCheck(t, os.WriteFile(path, []byte(encode(cfg)), 0600))
	return path
}

func serviceFleetHealth(d fleet.Device, n int, visibility string) json.RawMessage {
	return serviceFleetHealthAt(d, n, visibility, time.Now())
}

func serviceFleetHealthAt(d fleet.Device, n int, visibility string, at time.Time) json.RawMessage {
	fields := obj{"os": "linux", "arch": "x86_64", "collector_version": "0.2.0", "logical_cpus": 2,
		"collector_uptime_ms": n * 1000, "collector_cpu_user_ms": 3, "collector_cpu_system_ms": 1,
		"collector_max_rss_bytes": 524288, "collector_resource_visibility": "available",
		"collection_profile": d.Profile, "process_visibility": "polling", "process_scope": "single", "process_count": 1,
		"process_error": nil, "metrics_visibility": "disabled", "security_event_visibility": visibility,
		"network_visibility": "disabled", "software_visibility": "disabled", "observed_unix_ms": at.UnixMilli()}
	if d.Profile == "minimal" {
		fields["process_visibility"] = "disabled"
		fields["process_scope"] = "none"
		fields["process_count"] = 0
	}
	return fleetRow(d, n, "endpoint_health", fields)
}

func serviceFleetStatus(t *testing.T, s *Store, b fileBinding) storedSource {
	t.Helper()
	var state storedSource
	projectionCheck(t, s.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		state, err = readSource(tx, b.Workspace, b.Service, b.Source)
		return err
	}))
	return state
}

func pollBoundFleet(t *testing.T, s *Store, b fileBinding, want int) storedSource {
	t.Helper()
	n, err := s.pollService(t.Context(), b)
	projectionCheck(t, err)
	state := serviceFleetStatus(t, s, b)
	if n != want {
		t.Fatalf("projected=%d want=%d status=%q reason=%q", n, want, state.Status, state.Reason)
	}
	return state
}

func TestServiceFleetBindingPolicy(t *testing.T) {
	d := fleet.Device{Workspace: fleetTestSpace, ID: strings.Repeat("a", 32), Spec: fleet.Spec{Alias: "node-one"}}
	for _, change := range []func(*fileBinding){
		func(b *fileBinding) { b.Path = filepath.Join(t.TempDir(), "export.jsonl") },
		func(b *fileBinding) { b.Format = "app" },
		func(b *fileBinding) { b.Fleet.Admin = "local" },
		func(b *fileBinding) { b.Fleet.DeviceID = "missing" },
		func(b *fileBinding) { b.Fleet.Workspace = serviceTestSpace },
		func(b *fileBinding) { b.Fleet.Units = []string{"not-a-unit"} },
	} {
		b := serviceFleetInput(d)
		change(&b)
		cfg := serviceConfig{Workspaces: []string{b.Workspace}, Inputs: []fileBinding{b}}
		if cfg.validate(false) == nil {
			t.Fatal("ambiguous or invalid input accepted")
		}
	}
	path := filepath.Join(t.TempDir(), "access.json")
	roles := []obj{
		{"id": "one", "role": "admin", "token_sha256": hash(uid()), "workspaces": []string{fleetTestSpace}},
		{"id": "two", "role": "admin", "token_sha256": hash(uid()), "workspaces": []string{serviceTestSpace}},
		{"id": "viewer", "role": "viewer", "token_sha256": hash(uid()), "workspaces": []string{fleetTestSpace, serviceTestSpace}},
	}
	projectionCheck(t, os.WriteFile(path, []byte(encode(roles)), 0600))
	policy, err := access.Load(path)
	projectionCheck(t, err)
	s := serviceFixture(t).s
	for _, admin := range []string{"", "one", "two", "viewer"} {
		b := serviceFleetInput(d)
		b.Fleet.Admin = admin
		if !errors.Is(s.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "team", false, policy), team.ErrDenied) {
			t.Fatal("expected one explicit admin holding both grants")
		}
	}
}

func TestServiceFleetProjection(t *testing.T) {
	dir := t.TempDir()
	spec := fleet.Spec{Alias: "node-one", OS: "linux", Arch: "amd64", Profile: "custom"}
	var selected fleet.Identity
	var config, original, ca string
	var binding fileBinding
	if !t.Run("register", func(t *testing.T) {
		f := startFleetLab(t, dir)
		selected = f.enroll(spec)
		ca = f.ca
		binding = serviceFleetInput(selected.Device)
		b := binding
		config = serviceFleetConfig(t, b)
		// Persist the operator fixture for the following receiver restart.
		raw, err := os.ReadFile(config)
		projectionCheck(t, err)
		config = filepath.Join(dir, "service.json")
		projectionCheck(t, os.WriteFile(config, raw, 0600))
		projectionCheck(t, f.store.ConfigureServices(t.Context(), config, "lite", false, nil))
		api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
		catalog := api.call(b.Workspace, "services", nil, 200, nil)
		if !strings.Contains(catalog, `"via":"fleet"`) || strings.Contains(catalog, b.Fleet.DeviceID) || strings.Contains(catalog, b.Fleet.Workspace) {
			t.Fatal("connector must disclose the transport without private binding fields")
		}
		api.call(b.Workspace, "services", shopDefinition(), 200, nil)
		def := sourceDefinition{ID: b.Source, Mode: "live", Resource: b.Resource, Format: b.Format}
		api.call(b.Workspace, "services/shop/sources", def, 400, nil)
		d := selected.Device
		f.send(selected, fleet.Receipt{Accepted: 1}, nil, fleetLogin(d, 1, "failure"))
		api.call(b.Workspace, "services/shop/sources", def, 200, nil)
		initial := serviceFleetStatus(t, f.store, b)
		initialRows := []json.RawMessage{
			serviceFleetHealth(d, 3, "polling"), fleetRow(d, 4, "service_change", obj{"service": "shop.service", "change": "started"}),
			syntheticLaunch(d, 5, "worker", nil), fleetLogin(d, 2, "failure"),
			syntheticLaunch(d, 6, "ignored", nil), fleetRow(d, 7, "service_change", obj{"service": "ignored.service", "change": "started"}),
		}
		f.send(selected, fleet.Receipt{Accepted: len(initialRows)}, nil, initialRows...)
		f.send(selected, fleet.Receipt{Duplicates: len(initialRows)}, nil, initialRows...)
		other := f.enroll(fleet.Spec{Alias: "node-other", OS: "linux", Arch: "amd64", Profile: "custom"})
		f.send(other, fleet.Receipt{Accepted: 1}, nil, fleetLogin(other.Device, 1, "failure"))
		api.call(b.Workspace, "services/shop/sources/node/pause", obj{}, 200, nil)
		if _, err = f.store.pollServiceFleet(t.Context(), b, initial); !errors.Is(err, stale) {
			t.Fatal("in-flight projection bypassed pause")
		}
		if got := pollBoundFleet(t, f.store, b, 0); got.checkpoint != initial.checkpoint {
			t.Fatal("paused cursor advanced")
		}
		api.call(b.Workspace, "services/shop/sources/node/resume", obj{}, 200, nil)
		current := pollBoundFleet(t, f.store, b, 4)
		if current.Status != "healthy" || current.Accepted != 4 || current.Duplicates != 0 {
			t.Fatal("unexpected projection counters")
		}
		original = current.checkpoint
		var page servicePage
		data := api.call(b.Workspace, "services/shop/events", nil, 200, &page)
		if len(page.Events) != 4 {
			t.Fatal("wrong service event count")
		}
		var inspected string
		projectionCheck(t, f.store.DB.QueryRow("SELECT group_concat(raw) FROM originals WHERE w=?", b.Workspace).Scan(&inspected))
		for _, private := range []string{d.ID, "ignored", other.Device.ID, other.Device.Alias, "device_id", "process_start_marker",
			"src_ip", "192.0.2.19", "host_alias", "original_sha256", "pid", "security_event_visibility", "logical_cpus"} {
			if strings.Contains(data+inspected, private) {
				t.Fatal("unapproved Fleet detail escaped into service evidence")
			}
		}
		for _, query := range []string{"auth=denied", "process=worker", "kind=service_start", "kind=heartbeat"} {
			api.call(b.Workspace, "services/shop/events?"+query, nil, 200, &page)
			if len(page.Events) != 1 {
				t.Fatal("filter failed or earlier observations were copied")
			}
		}
		changed := b
		changed.ExpectedProcesses = []string{"another"}
		if got := pollBoundFleet(t, f.store, changed, 0); got.Reason != "fleet_source_changed" || got.checkpoint != original {
			t.Fatal("scope change must require fresh registration")
		}
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		f := startFleetLab(t, dir)
		f.ca = ca
		projectionCheck(t, f.store.ConfigureServices(t.Context(), config, "lite", false, nil))
		b := binding
		if got := pollBoundFleet(t, f.store, b, 0); got.checkpoint != original || got.Accepted != 4 {
			t.Fatal("restart replayed already projected evidence")
		}
		f.send(selected, fleet.Receipt{Accepted: 2}, nil, serviceFleetHealth(selected.Device, 8, "error"), fleetRow(selected.Device, 9, "service_change", obj{"service": "shop.service", "change": "failed"}))
		if got := pollBoundFleet(t, f.store, b, 2); got.Status != "offline" || got.Reason != "fleet_source_degraded" {
			t.Fatal("lost log visibility was hidden")
		}
		f.send(selected, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(selected.Device, 10, "polling"))
		if got := pollBoundFleet(t, f.store, b, 1); got.Status != "healthy" || got.Reason != "" {
			t.Fatal("health did not recover")
		}
		f.send(selected, fleet.Receipt{Accepted: 1}, nil, fleetLogin(selected.Device, 11, "success"))
		f.expect(f.request("admin", "POST", "fleet/revoke", obj{"id": selected.Device.ID}), 200, nil)
		if got := pollBoundFleet(t, f.store, b, 0); got.Reason != "fleet_device_inactive" || got.Accepted != 7 {
			t.Fatal("revoked device advanced evidence")
		}
		replacement := f.enroll(spec)
		f.send(replacement, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(replacement.Device, 1, "polling"))
		if got := pollBoundFleet(t, f.store, b, 0); got.Reason != "fleet_device_inactive" || got.Accepted != 7 {
			t.Fatal("reused alias rebound a service")
		}
	})
}

func registerServiceFleetReader(t *testing.T, f *fleetLab, id fleet.Identity) (fileBinding, *serviceTest) {
	t.Helper()
	b := serviceFleetInput(id.Device)
	if id.Device.Profile == "minimal" {
		b.ExpectedProcesses, b.Fleet.Units, b.Fleet.LoginOutcomes = nil, nil, false
	}
	projectionCheck(t, f.store.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "lite", false, nil))
	f.send(id, fleet.Receipt{Accepted: 1}, nil, fleetRow(id.Device, 1, "connection_test", nil))
	api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
	api.call(b.Workspace, "services", shopDefinition(), 200, nil)
	api.call(b.Workspace, "services/shop/sources", sourceDefinition{ID: b.Source, Mode: "live", Resource: b.Resource, Format: b.Format}, 200, nil)
	return b, &api
}

func saveLegacyFleetCursor(t *testing.T, f *fleetLab, b fileBinding, state storedSource, degraded bool) serviceFleetCursor {
	t.Helper()
	var cursor serviceFleetCursor
	projectionCheck(t, decode(state.checkpoint, &cursor))
	projectionCheck(t, f.store.DB.QueryRow(`SELECT json_extract(data,'$.ingested') FROM events
		WHERE w=? AND id=?`, b.Fleet.Workspace, b.Fleet.DeviceID+":"+cursor.Sequence).Scan(&cursor.Heartbeat))
	cursor.Observed, cursor.Degraded = "", degraded
	state.checkpoint = encode(cursor)
	projectionCheck(t, f.store.transaction(t.Context(), func(tx *sql.Tx) error { return state.update(tx, b.Workspace, b.Service) }))
	return cursor
}

func TestServiceFleetHeartbeatTimesAndRestart(t *testing.T) {
	dir := t.TempDir()
	var id fleet.Identity
	var b fileBinding
	var ca, receipt string
	var legacy serviceFleetCursor
	if !t.Run("deliver", func(t *testing.T) {
		f := startFleetLab(t, dir)
		id = f.enroll(fleet.Spec{Alias: "time-node", OS: "linux", Arch: "amd64", Profile: "custom"})
		ca = f.ca
		b, _ = registerServiceFleetReader(t, f, id)
		at := time.Now().UTC().Truncate(time.Millisecond).Add(-5 * time.Second)
		deliver := func(n int, offset time.Duration, visibility string) storedSource {
			t.Helper()
			f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealthAt(id.Device, n, visibility, at.Add(offset)))
			return pollBoundFleet(t, f.store, b, 1)
		}
		old := deliver(2, -time.Hour, "polling")
		if old.Status != "offline" || old.Reason != "heartbeat_overdue" || old.Gap == "" {
			t.Fatalf("old sample received now: %+v", old.sourceStats)
		}
		future := deliver(3, time.Hour, "polling")
		if future.Status != "offline" || future.Gap != old.Gap {
			t.Fatal("a future sample closed the outage")
		}
		fresh := deliver(4, 0, "polling")
		if fresh.Status != "healthy" || fresh.Gap != "" || fresh.HeartbeatTime != serviceStamp(at) {
			t.Fatal(fresh.sourceStats)
		}
		if late := deliver(5, -time.Second, "error"); late.Status != "healthy" || late.Heartbeat != fresh.Heartbeat || late.Gap != "" {
			t.Fatal("an older observation replaced current visibility")
		}
		lost := deliver(6, time.Second, "error")
		if lost.Status != "offline" || lost.Reason != "fleet_source_degraded" || lost.Gap == "" {
			t.Fatal(lost.sourceStats)
		}
		if late := deliver(7, 0, "polling"); late.Gap != lost.Gap || late.Reason != lost.Reason || late.HeartbeatTime != lost.HeartbeatTime {
			t.Fatal("late success erased a newer visibility failure")
		}
		current := deliver(8, 2*time.Second, "polling")
		if current.Status != "healthy" || current.Accepted != 7 || current.Duplicates != 0 || current.Gap != "" {
			t.Fatal(current.sourceStats)
		}
		// The last delivery is older than the newest observation. The old
		// checkpoint attached that late delivery's receipt and visibility.
		receipt = current.Heartbeat
		late := deliver(9, -2*time.Second, "error")
		legacy = saveLegacyFleetCursor(t, f, b, late, true)
		if legacy.Heartbeat == receipt || strings.Contains(encode(legacy), "Observed") {
			t.Fatal("expected a different receipt and the previous cursor format")
		}
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		f := startFleetLab(t, dir)
		f.ca = ca
		projectionCheck(t, f.store.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "lite", false, nil))
		state := pollBoundFleet(t, f.store, b, 0)
		var saved serviceFleetCursor
		projectionCheck(t, decode(state.checkpoint, &saved))
		if state.Status != "healthy" || state.Accepted != 8 || state.Duplicates != 0 || state.Heartbeat != receipt ||
			saved.Sequence != legacy.Sequence || saved.Observed != state.HeartbeatTime || saved.Degraded || saved.Heartbeat != receipt {
			t.Fatal("restart lost an observation, rewound the source or failed to migrate its clock")
		}
		api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
		var markers servicePage
		api.call(b.Workspace, "services/shop/events?kind=reader_status", nil, 200, &markers)
		if len(markers.Events) != 4 {
			t.Fatal("expected one outage and recovery per failure")
		}
		f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(id.Device, 10, "polling"))
		if got := pollBoundFleet(t, f.store, b, 1); got.Status != "healthy" || got.Accepted != 9 || got.Duplicates != 0 {
			t.Fatal(got.sourceStats)
		}
	})
}

func TestServiceFleetMissingPriorHeartbeat(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	id := f.enroll(fleet.Spec{Alias: "prior-node", OS: "linux", Arch: "amd64", Profile: "minimal"})
	at := time.Now().UTC().Truncate(time.Millisecond).Add(-5 * time.Second)
	f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealthAt(id.Device, 20, "disabled", at))
	b, _ := registerServiceFleetReader(t, f, id)
	f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealthAt(id.Device, 2, "disabled", at.Add(time.Second)))
	current := pollBoundFleet(t, f.store, b, 1)
	// Simulate a saved observation whose matching row is missing, then a
	// Fleet observation from before service registration. Neither can prove
	// the service reader is healthy. Both preserve its exact position.
	for _, stamp := range []time.Time{at.Add(-time.Second), at} {
		current.HeartbeatTime = serviceStamp(stamp)
		legacy := saveLegacyFleetCursor(t, f, b, current, false)
		current = pollBoundFleet(t, f.store, b, 0)
		var saved serviceFleetCursor
		projectionCheck(t, decode(current.checkpoint, &saved))
		if current.Status != "waiting" || current.Heartbeat != "" || current.HeartbeatTime != "" || current.Accepted != 1 ||
			saved.Sequence != legacy.Sequence || saved.Observed != "" || saved.Heartbeat != "" || saved.Degraded {
			t.Fatal("unsupported recovery claimed current health or rewound the source")
		}
	}
	f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(id.Device, 3, "disabled"))
	if got := pollBoundFleet(t, f.store, b, 1); got.Status != "healthy" || got.Accepted != 2 || got.Duplicates != 0 {
		t.Fatal(got.sourceStats)
	}
}

func TestServiceFleetResumeQueuedHeartbeats(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	id := f.enroll(fleet.Spec{Alias: "queued-node", OS: "linux", Arch: "amd64", Profile: "minimal"})
	b, api := registerServiceFleetReader(t, f, id)
	initial := pollBoundFleet(t, f.store, b, 0)
	api.call(b.Workspace, "services/shop/sources/node/pause", obj{}, 200, nil)
	// A delivery backlog can span several service pages. Preserve the
	// whole prefix without claiming that those old observations are live.
	at := time.Now().UTC().Truncate(time.Millisecond)
	var rows []json.RawMessage
	for i := range 129 {
		old := at.Add(-time.Hour + time.Duration(i)*5*time.Second)
		rows = append(rows, serviceFleetHealthAt(id.Device, i+2, "disabled", old))
	}
	rows = append(rows, serviceFleetHealthAt(id.Device, 131, "disabled", at))
	f.send(id, fleet.Receipt{Accepted: len(rows)}, nil, rows...)
	f.send(id, fleet.Receipt{Duplicates: len(rows)}, nil, rows...)
	if got := pollBoundFleet(t, f.store, b, 0); got.Status != "paused" || got.checkpoint != initial.checkpoint || got.Gap != "" {
		t.Fatal("a paused reader advanced")
	}
	api.call(b.Workspace, "services/shop/sources/node/resume", obj{}, 200, nil)
	prefix := pollBoundFleet(t, f.store, b, 128)
	if prefix.Status != "offline" || prefix.Gap == "" || prefix.Reason != "heartbeat_overdue" || prefix.Accepted != 128 {
		t.Fatal(prefix.sourceStats)
	}
	latest := pollBoundFleet(t, f.store, b, 2)
	if latest.Accepted != len(rows) || latest.Duplicates != 0 || latest.Invalid != 0 || latest.Conflicts != 0 ||
		latest.HeartbeatTime != serviceStamp(at) || latest.Status != "healthy" || latest.Gap != "" {
		t.Fatal(latest.sourceStats)
	}
	if got := pollBoundFleet(t, f.store, b, 0); got.checkpoint != latest.checkpoint || got.Accepted != len(rows) {
		t.Fatal("completed backlog was replayed")
	}
}

func TestServiceFleetTeamRevocation(t *testing.T) {
	p := newProjectionLab(t)
	ctx := t.Context()
	const admin = "transfer"
	w := serviceTestSpace
	users := []obj{
		{"id": "lab-admin", "role": "admin", "token_sha256": hash(p.tokens["admin"]), "workspaces": []string{fleetTestSpace, w}},
		{"id": admin, "role": "admin", "token_sha256": hash(uid()), "workspaces": []string{fleetTestSpace, w}},
	}
	path := filepath.Join(p.dir, "service-access.json")
	projectionCheck(t, os.WriteFile(path, []byte(encode(users)), 0600))
	policy, err := access.Load(path)
	projectionCheck(t, err)
	s, err := Open(filepath.Join(p.dir, "evidence.db"), Seed{}, false)
	projectionCheck(t, err)
	t.Cleanup(func() { s.DB.Close() })
	projectionCheck(t, s.CheckFleetMode(ctx, fleetTestSpace, true, true, policy))
	sensor := httptest.NewUnstartedServer(nil)
	t.Cleanup(sensor.Close)
	manager, err := s.EnableIndexedFleet(ctx, filepath.Join(p.dir, "receiver"), fleetTestSpace, "127.0.0.1", "https://"+sensor.Listener.Addr().String(), "")
	projectionCheck(t, err)
	spec := fleet.Spec{Alias: "node-one", OS: "linux", Arch: "amd64", Profile: "custom"}
	grant, err := manager.Grant(fleetTestSpace, spec)
	projectionCheck(t, err)
	b := serviceFleetInput(fleet.Device{Workspace: fleetTestSpace, ID: grant.ExpectedDeviceID(), Spec: spec})
	b.Fleet.Admin = admin
	projectionCheck(t, s.ConfigureServices(ctx, serviceFleetConfig(t, b), "team", false, policy))
	projectionCheck(t, s.EnableTeam(ctx, p.pool(t), policy))
	sensor.Config.Handler, sensor.TLS = manager.Handler(), manager.TLSConfig()
	sensor.StartTLS()
	ui := httptest.NewUnstartedServer(nil)
	t.Cleanup(ui.Close)
	ui.Config.Handler = policy.Wrap(s.Handler(ui.Listener.Addr().String(), http.NotFoundHandler()))
	ui.Start()
	f := &fleetLab{t: t, store: s, sensor: sensor, ui: ui, ca: manager.CAPEM(), tokens: p.tokens}
	id, err := fleet.Enroll(ctx, sensor.URL, f.ca, grant.Token)
	projectionCheck(t, err)
	f.send(id, fleet.Receipt{Accepted: 1}, nil, fleetRow(id.Device, 1, "connection_test", nil))
	call := func(endpoint string, data any) {
		t.Helper()
		request := f.request("admin", "POST", endpoint, data)
		request.Header.Set("X-Workspace", w)
		f.expect(request, 200, nil)
	}
	call("services", shopDefinition())
	call("services/shop/sources", sourceDefinition{ID: b.Source, Mode: "live", Format: b.Format, Resource: b.Resource})
	f.send(id, fleet.Receipt{Accepted: 2}, nil, serviceFleetHealth(id.Device, 2, "polling"), fleetLogin(id.Device, 3, "failure"))
	state := pollBoundFleet(t, s, b, 2)
	pg := p.pool(t)
	records, err := team.LivePage(ctx, pg, w, 0, 128)
	projectionCheck(t, err)
	if len(records) != 2 || !bytes.Contains(records[1].Raw, []byte(`"auth":"denied"`)) || bytes.Contains(records[1].Raw, []byte(id.Device.ID)) || bytes.Contains(records[1].Raw, []byte("192.0.2.")) {
		t.Fatal("unexpected service journal evidence")
	}
	for _, record := range records {
		var local []byte
		projectionCheck(t, s.DB.QueryRow("SELECT raw FROM originals WHERE w=? AND id=?", w, record.ID).Scan(&local))
		if !bytes.Equal(local, record.Raw) {
			t.Fatal("SQLite and PostgreSQL minimized evidence differs")
		}
	}
	saveLegacyFleetCursor(t, f, b, state, false)
	restored := pollBoundFleet(t, s, b, 0)
	if restored.Status != "healthy" || restored.Heartbeat != state.Heartbeat || restored.checkpoint != state.checkpoint {
		t.Fatal("authorized Team recovery changed the heartbeat or journal position")
	}
	legacy := saveLegacyFleetCursor(t, f, b, restored, false)
	members, err := team.Members(ctx, pg, "lab-admin", fleetTestSpace, s.teamPolicy[fleetTestSpace])
	projectionCheck(t, err)
	for _, m := range members {
		if m.Actor == admin {
			_, err = team.ChangeAccess(ctx, pg, "lab-admin", fleetTestSpace, s.teamPolicy[fleetTestSpace], team.AccessChange{
				Actor: admin, Role: "revoked", Revision: m.Revision, Reason: "exercise transfer revocation"})
			projectionCheck(t, err)
		}
	}
	f.send(id, fleet.Receipt{Accepted: 1}, nil, fleetLogin(id.Device, 4, "success"))
	if got := pollBoundFleet(t, s, b, 0); got.Reason != "fleet_access_denied" || got.checkpoint != encode(legacy) || got.Accepted != 2 {
		t.Fatal("grant revocation did not halt the transfer and clock recovery")
	}
	head, err := team.LiveHead(ctx, pg, w)
	projectionCheck(t, err)
	if head != 2 {
		t.Fatal("revoked transfer advanced the shared journal")
	}
}

func TestServiceFleetBackgroundHealth(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	id := f.enroll(fleet.Spec{Alias: "health-only", OS: "linux", Arch: "amd64", Profile: "minimal"})
	b, api := registerServiceFleetReader(t, f, id)
	s := f.store
	initial := pollBoundFleet(t, s, b, 0)
	if initial.Status != "waiting" {
		t.Fatal("the reader needs its first heartbeat")
	}
	// The first full page contains no eligible observations. Its cursor
	// must still advance so the following page can catch up.
	var rows []json.RawMessage
	for i := 2; i <= 129; i++ {
		rows = append(rows, fleetRow(id.Device, i, "connection_test", nil))
	}
	rows = append(rows, serviceFleetHealth(id.Device, 130, "disabled"))
	f.send(id, fleet.Receipt{Accepted: len(rows)}, nil, rows...)
	func() {
		stop := s.StartServiceWorkers(t.Context())
		defer stop()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if serviceFleetStatus(t, s, b).Accepted >= 1 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("background reader did not advance past ignored records")
	}()
	current := pollBoundFleet(t, s, b, 0)
	if current.Status != "healthy" || current.Accepted != 1 || current.checkpoint == initial.checkpoint || current.Duplicates != 0 {
		t.Fatal("expected exactly one fresh heartbeat")
	}
	forbidden := b
	forbidden.ExpectedProcesses = []string{"other"}
	if _, reason := s.serviceFleetAccess(t.Context(), forbidden); reason != "fleet_device_inactive" {
		t.Fatal("minimal allowed a custom source")
	}
	api.call(b.Workspace, "services/shop/sources/node/revoke", obj{}, 200, nil)
	f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(id.Device, 131, "disabled"))
	if got := pollBoundFleet(t, s, b, 0); got.Status != "revoked" || got.Accepted != 1 || got.checkpoint != current.checkpoint {
		t.Fatal("revoked service source advanced")
	}
}
