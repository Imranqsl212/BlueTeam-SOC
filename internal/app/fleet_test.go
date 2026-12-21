package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

// Both listeners are loopback-only. All endpoint messages are synthetic.
const fleetTestSpace = "fleet-cedar"

type fleetLab struct {
	t          *testing.T
	store      *Store
	ui, sensor *httptest.Server
	tokens     map[string]string
	ca         string
}

func startFleetLab(t *testing.T, dir string) *fleetLab {
	t.Helper()
	store, err := Open(filepath.Join(dir, "lite.db"), Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.DB.Close() })
	sensor := httptest.NewUnstartedServer(nil)
	t.Cleanup(sensor.Close)
	origin := "https://" + sensor.Listener.Addr().String()
	manager, err := store.EnableFleet(t.Context(), filepath.Join(dir, "registry"), fleetTestSpace, "127.0.0.1", origin, "")
	if err != nil {
		t.Fatal(err)
	}
	sensor.Config.Handler, sensor.TLS = manager.Handler(), manager.TLSConfig()
	sensor.StartTLS()

	tokens := map[string]string{}
	var accounts []obj
	for _, role := range []string{"admin", "approver", "analyst", "viewer"} {
		tokens[role] = hash(uid())
		accounts = append(accounts, obj{
			"id": "lab-" + role, "role": role, "token_sha256": hash(tokens[role]),
			"workspaces": []string{fleetTestSpace},
		})
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(encode(accounts)), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ui := httptest.NewUnstartedServer(nil)
	t.Cleanup(ui.Close)
	ui.Config.Handler = policy.Wrap(store.Handler(ui.Listener.Addr().String(), http.NotFoundHandler()))
	ui.Start()
	return &fleetLab{t: t, store: store, sensor: sensor, ui: ui, tokens: tokens}
}

func (f *fleetLab) request(role, method, path string, body any) *http.Request {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.t.Context(), method, f.ui.URL+"/api/v1/"+path, strings.NewReader(encode(body)))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Origin", f.ui.URL)
	req.Header.Set("X-Workspace", fleetTestSpace)
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("Authorization", "Bearer "+f.tokens[role])
	}
	return req
}

func (f *fleetLab) expect(req *http.Request, status int, out any) {
	f.t.Helper()
	res, err := f.ui.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
		f.t.Fatalf("%s %s returned %d, expected %d with no-store", req.Method, req.URL.Path, res.StatusCode, status)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fleetLab) enroll(spec fleet.Spec) fleet.Identity {
	f.t.Helper()
	var grant struct {
		fleet.Grant
		Origin string
		CA     string `json:"ca_pem"`
	}
	f.expect(f.request("admin", "POST", "fleet/grants", spec), 200, &grant)
	until, err := time.Parse(time.RFC3339Nano, grant.ExpiresAt)
	if err != nil || !until.After(time.Now()) || grant.Origin != f.sensor.URL || grant.CA == "" {
		f.t.Fatal("invalid provisioning response")
	}
	f.ca = grant.CA
	id, err := fleet.Enroll(f.t.Context(), grant.Origin, grant.CA, grant.Token)
	// The registry returns an empty array even when the caller omitted tags.
	if spec.Tags == nil {
		spec.Tags = []string{}
	}
	if err != nil || id.Device.Workspace != fleetTestSpace || encode(id.Device.Spec) != encode(spec) {
		f.t.Fatal("device did not inherit the grant scope", err)
	}
	if _, err := fleet.Enroll(f.t.Context(), grant.Origin, grant.CA, grant.Token); !errors.Is(err, fleet.ErrDenied) {
		f.t.Fatal("spent grant", err)
	}
	return id
}

func (f *fleetLab) send(id fleet.Identity, want fleet.Receipt, wantErr error, rows ...json.RawMessage) {
	f.t.Helper()
	got, err := fleet.Send(f.t.Context(), f.sensor.URL, f.ca, id, rows, "0.2.1")
	if got != want || !errors.Is(err, wantErr) {
		f.t.Fatalf("receipt %+v, %v, expected %+v, %v", got, err, want, wantErr)
	}
}

func (f *fleetLab) devices() map[string]fleetDevice {
	f.t.Helper()
	var list struct {
		Workspace, Origin string
		Devices           []fleetDevice
	}
	f.expect(f.request("viewer", "GET", "fleet", nil), 200, &list)
	if list.Workspace != fleetTestSpace || list.Origin != f.sensor.URL {
		f.t.Fatal("wrong fleet scope")
	}
	index := map[string]fleetDevice{}
	for _, d := range list.Devices {
		index[d.ID] = d
	}
	return index
}

func (f *fleetLab) state(count int) []model.Case {
	f.t.Helper()
	var state struct {
		Profile, Source, Role string
		Count                 int
		Cases                 []model.Case
	}
	f.expect(f.request("viewer", "GET", "state", nil), 200, &state)
	if state.Profile != "lite" || state.Source != fleetSource || state.Role != "viewer" || state.Count != count {
		f.t.Fatalf("unexpected Lite state, got %d events, expected %d", state.Count, count)
	}
	return state.Cases
}

func fleetRow(d fleet.Device, seq int, kind string, attrs obj) json.RawMessage {
	// The SSH sequence deliberately spans a five-minute UTC case boundary.
	at := time.Date(2026, 2, 4, 12, 4, 56+seq, 0, time.UTC)
	row := obj{"schema": 1, "device_id": d.ID, "host_alias": d.Alias, "sequence": seq, "kind": kind, "observed_unix_ms": at.UnixMilli()}
	for k, v := range attrs {
		row[k] = v
	}
	return json.RawMessage(encode(row))
}

func fleetLogin(d fleet.Device, seq int, result string) json.RawMessage {
	return fleetRow(d, seq, "login", obj{"service": "sshd", "src_ip": "192.0.2.19", "result": result})
}

func TestFleetAuthenticatedDeliveryAfterRestart(t *testing.T) {
	dir := t.TempDir()
	var id fleet.Identity
	var ca string
	var batch []json.RawMessage
	// Subtest cleanup stops both servers and closes SQLite before reopening.
	if !t.Run("grant and deliver", func(t *testing.T) {
		f := startFleetLab(t, dir)
		spec := fleet.Spec{Alias: "lab-cedar", OS: "linux", Arch: "amd64", Profile: "advanced", Tags: []string{"synthetic"}}
		f.expect(f.request("", "POST", "fleet/grants", spec), 401, nil)
		for _, role := range []string{"viewer", "analyst", "approver"} {
			f.expect(f.request(role, "POST", "fleet/grants", spec), 403, nil)
		}
		req := f.request("admin", "POST", "fleet/grants", spec)
		req.Header.Set("Origin", "https://other.invalid")
		f.expect(req, 403, nil)
		req = f.request("admin", "GET", "fleet", nil)
		req.Header.Set("X-Workspace", "fleet-other")
		f.expect(req, 403, nil)
		id = f.enroll(spec)
		ca = f.ca
		var denied struct{ Error string }
		f.expect(f.request("admin", "POST", "fleet/grants", spec), 400, &denied)
		if denied.Error != fleet.ErrConflict.Error() || f.devices()[id.Device.ID].Status != "enrolled" {
			t.Fatal("alias collision or initial device status")
		}
		update := obj{"id": id.Device.ID, "group": "Test", "tags": []string{"blue", "training"}}
		f.expect(f.request("analyst", "POST", "fleet/update", update), 403, nil)
		f.expect(f.request("admin", "POST", "fleet/update", update), 200, nil)
		f.send(id, fleet.Receipt{}, nil)
		if d := f.devices()[id.Device.ID]; d.Events != 0 || d.Status != "online" || d.Version != "0.2.1" || d.VerifiedAt != "" {
			t.Fatal("heartbeat must not count as a verification event")
		}
		batch = []json.RawMessage{
			fleetRow(id.Device, 1, "endpoint_registration", obj{"os": "linux", "arch": "x86_64", "collector_version": "0.2.1"}),
			fleetRow(id.Device, 2, "connection_test", nil),
			fleetRow(id.Device, 3, "endpoint_health", obj{
				"os": "linux", "arch": "x86_64", "collector_version": "0.2.1", "logical_cpus": 2,
				"collector_uptime_ms": 3000, "collector_cpu_user_ms": 9, "collector_cpu_system_ms": 1,
				"collector_max_rss_bytes": 524288, "collector_resource_visibility": "available",
				"collection_profile": "advanced", "process_visibility": "polling", "process_scope": "tree",
				"process_error": nil, "process_count": 3, "metrics_visibility": "partial",
				"cpu_total_ticks": 2000, "cpu_idle_ticks": 1500, "network_visibility": "polling",
				"security_event_visibility": "polling", "software_visibility": "polling",
			}),
		}
		for _, invalid := range []json.RawMessage{
			fleetRow(id.Device, 2, "connection_test", obj{"host_alias": "lab-ash"}),
			fleetRow(id.Device, 2, "connection_test", obj{"device_id": strings.Repeat("b", 32)}),
			fleetLogin(id.Device, 2, "unknown"),
		} {
			f.send(id, fleet.Receipt{}, fleet.ErrInvalid, batch[0], invalid)
			f.state(0)
		}
		f.send(id, fleet.Receipt{Accepted: len(batch)}, nil, batch...)
	}) {
		return
	}
	f := startFleetLab(t, dir)
	f.ca = ca
	f.send(id, fleet.Receipt{Duplicates: len(batch)}, nil, batch...)
	f.state(len(batch))
	d := f.devices()[id.Device.ID]
	if d.Events != len(batch) || d.VerifiedAt == "" || d.LastEvent == "" || d.Group != "Test" || !slices.Equal(d.Tags, []string{"blue", "training"}) {
		t.Fatal("lost verification, telemetry or labels after restart")
	}
	if len(d.Readings) != 1 || d.Readings[0]["cpu_total_ticks"] != float64(2000) || d.Readings[0]["original"] != nil {
		t.Fatal("expected one health sample without the full raw event")
	}
	var detail struct {
		Event model.Event
		Raw   string
	}
	f.expect(f.request("viewer", "GET", "events/detail?id="+id.Device.ID+":1", nil), 200, &detail)
	e := detail.Event
	if e.Workspace != fleetTestSpace || e.Source != fleetSource || e.Host != d.Alias || e.Attrs["device_id"] != d.ID ||
		e.Attrs["original"] != string(batch[0]) || e.Attrs["original_sha256"] != hash(string(batch[0])) || e.Hash != hash(detail.Raw) {
		t.Fatal("lost evidence provenance")
	}
	var grants, deliveries int
	err := f.store.DB.QueryRow(`SELECT sum(action='fleet/grants' AND actor='lab-admin'),sum(action='fleet ingest' AND actor=?) FROM audit WHERE w=?`, d.ID, fleetTestSpace).Scan(&grants, &deliveries)
	if err != nil || grants != 1 || deliveries != 1 {
		t.Fatalf("unexpected audit counts %d grants and %d deliveries: %v", grants, deliveries, err)
	}
}

func TestFleetSSHCaseIsolationAfterRevocation(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	spec := fleet.Spec{Alias: "lab-birch", OS: "linux", Arch: "arm64", Profile: "advanced", Tags: []string{"synthetic"}}
	first := f.enroll(spec)
	failures := func(id fleet.Identity) []json.RawMessage {
		var rows []json.RawMessage
		for i := 1; i <= 5; i++ {
			rows = append(rows, fleetLogin(id.Device, i, "failure"))
		}
		return rows
	}
	rows := failures(first)
	f.send(first, fleet.Receipt{Accepted: 3}, nil, rows[:3]...)
	// A conflicting replay follows two valid rows that would create a case.
	f.send(first, fleet.Receipt{}, fleet.ErrConflict, rows[3], rows[4], fleetLogin(first.Device, 1, "success"))
	if len(f.state(3)) != 0 || f.devices()[first.Device.ID].Risk != 0 {
		t.Fatal("conflict failed to roll back events and derived cases")
	}
	f.send(first, fleet.Receipt{Accepted: 2}, nil, rows[3:]...)
	cs := f.state(5)
	if len(cs) != 1 || f.devices()[first.Device.ID].Risk != 20 {
		t.Fatal("expected one correlated SSH case across batches")
	}
	f.expect(f.request("analyst", "PATCH", "cases/"+cs[0].ID, obj{"version": cs[0].Version, "disposition": "benign", "note": "Scheduled lab exercise"}), 200, nil)
	revoke := obj{"id": first.Device.ID}
	f.expect(f.request("analyst", "POST", "fleet/revoke", revoke), 403, nil)
	f.send(first, fleet.Receipt{Duplicates: 5}, nil, rows...)
	f.expect(f.request("admin", "POST", "fleet/revoke", revoke), 200, nil)
	f.send(first, fleet.Receipt{}, fleet.ErrRevoked, fleetLogin(first.Device, 6, "success"))

	// A replacement has the same alias, source address, times and sequences.
	second := f.enroll(spec)
	if first.Device.ID == second.Device.ID {
		t.Fatal("replacement reused a revoked identity")
	}
	rows = failures(second)
	f.send(second, fleet.Receipt{Accepted: 2}, nil, rows[:2]...)
	if len(f.state(7)) != 1 || f.devices()[second.Device.ID].Alerts != 0 {
		t.Fatal("inherited authentication history from a revoked device")
	}
	f.send(second, fleet.Receipt{Accepted: 3}, nil, rows[2:]...)
	cs = f.state(10)
	devices := f.devices()
	old, current := devices[first.Device.ID], devices[second.Device.ID]
	if len(cs) != 2 || len(devices) != 2 || old.Status != "revoked" || old.Events != 5 || old.Risk != 0 ||
		current.Events != 5 || current.Status != "online" || current.Risk != 20 || current.Alerts != 1 {
		t.Fatal("case disposition, risk or evidence leaked between identities")
	}
	for _, c := range cs {
		if len(c.Alerts) != 1 || c.Alerts[0].RuleID != "fleet-ssh-failures" || len(c.EventIDs) != 5 {
			t.Fatal("missing SSH alert or prior-window context")
		}
		device := second.Device.ID
		if c.Disposition == "benign" && slices.Equal(c.Notes, []string{"Scheduled lab exercise"}) {
			device = first.Device.ID
		} else if c.Disposition != "open" || len(c.Notes) != 0 {
			t.Fatal("analyst state changed on replay or replacement")
		}
		for i := 1; i <= 5; i++ {
			id := device + ":" + strconv.Itoa(i)
			if !slices.Contains(c.EventIDs, id) || !slices.Contains(c.Alerts[0].EvidenceIDs, id) {
				t.Fatalf("missing device-scoped evidence for sequence %d", i)
			}
		}
	}
}
