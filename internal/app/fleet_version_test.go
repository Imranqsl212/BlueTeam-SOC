package app

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
)

func TestFleetVersionPrecedence(t *testing.T) {
	ascending := []string{
		"0.9.9", "0.10.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta",
		"1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0",
		"1.0.1-rc.1", "2.0.0", "99999999999999999999.0.0", "100000000000000000000.0.0",
	}
	for i, v := range ascending {
		for j, target := range ascending {
			want := "current"
			if i < j {
				want = "upgrade"
			} else if i > j {
				want = "newer"
			}
			if got := fleetVersionState(v+"+local.001", target+"+build.9"); got != want {
				t.Errorf("reported %q target %q: got %s, want %s", v, target, got, want)
			}
		}
	}
	for _, invalid := range []string{"", "nightly", "v1.2.3", "1.2", "1.2.3.4", "1.2.3-", "1.2.3-alpha..x",
		"01.2.3", "1.02.3", "1.2.03", "1.2.3-rc.01", "1.2.3+", "1.2.3+build.", "1.2.3+bad_name",
		" 1.2.3", "1.2.3\n", "1.2.3+" + strings.Repeat("x", 59)} {
		if got := fleetVersionState(invalid, "1.2.3"); got != "unknown" {
			t.Errorf("ambiguous version %q marked %s", invalid, got)
		}
	}
	if fleetVersionState("", "") != "unmanaged" || fleetVersionState("1.2.3", "") != "unmanaged" {
		t.Fatal("a platform without a target requested an upgrade")
	}
}

func (f *fleetLab) checkVersions(want ...fleetTarget) map[string]fleetDevice {
	f.t.Helper()
	var data struct {
		Targets []fleetTarget
		Devices []fleetDevice
	}
	f.expect(f.request("viewer", "GET", "fleet", nil), 200, &data)
	if data.Targets == nil || !slices.Equal(data.Targets, want) {
		f.t.Fatalf("targets %s, expected %v", encode(data.Targets), want)
	}
	devices := map[string]fleetDevice{}
	for _, d := range data.Devices {
		devices[d.ID] = d
	}
	return devices
}

func TestFleetVersionTargetsAcrossHeartbeatsAndRestart(t *testing.T) {
	dir := t.TempDir()
	linux := fleetTarget{OS: "linux", Arch: "arm64", Version: "0.2.10"}
	mac := fleetTarget{OS: "macos", Arch: "arm64", Version: "0.3.0"}
	var id fleet.Identity
	if !t.Run("enroll synthetic devices", func(t *testing.T) {
		f := startFleetLab(t, dir)
		id = f.enroll(fleet.Spec{Alias: "lab-ash", OS: "linux", Arch: "arm64", Profile: "minimal", Tags: []string{}})
		other := f.enroll(fleet.Spec{Alias: "lab-willow", OS: "linux", Arch: "amd64", Profile: "minimal", Tags: []string{}})
		desktop := f.enroll(fleet.Spec{Alias: "lab-alder", OS: "macos", Arch: "arm64", Profile: "minimal", Tags: []string{}})
		if f.checkVersions()[id.Device.ID].VersionState != "unmanaged" {
			t.Fatal("new device unexpectedly managed")
		}
		f.expect(f.request("admin", "POST", "fleet/version", mac), 200, nil)
		f.expect(f.request("admin", "POST", "fleet/version", linux), 200, nil)
		devices := f.checkVersions(linux, mac)
		if devices[id.Device.ID].VersionState != "unknown" || devices[desktop.Device.ID].TargetVersion != mac.Version ||
			devices[other.Device.ID].VersionState != "unmanaged" || devices[other.Device.ID].TargetVersion != "" {
			t.Fatal("platform matching or missing heartbeat status is incorrect")
		}
		for _, trial := range []struct{ version, state string }{
			{"nightly", "unknown"}, {"0.2.9", "upgrade"}, {"0.2.10+lab", "current"}, {"0.3.0", "newer"},
		} {
			got, err := fleet.Send(t.Context(), f.sensor.URL, f.ca, id, nil, trial.version)
			if err != nil || got != (fleet.Receipt{}) {
				t.Fatal(got, err)
			}
			d := f.checkVersions(linux, mac)[id.Device.ID]
			if d.VersionState != trial.state || d.TargetVersion != linux.Version || d.Version != trial.version || d.Events != 0 {
				t.Fatalf("reported %q, state %q, expected %q", trial.version, d.VersionState, trial.state)
			}
		}
	}) {
		return
	}
	f := startFleetLab(t, dir)
	if f.checkVersions(linux, mac)[id.Device.ID].VersionState != "newer" {
		t.Fatal("restart lost the target or last reported version")
	}
	linux.Version = "0.4.0"
	f.expect(f.request("admin", "POST", "fleet/version", linux), 200, nil)
	if f.checkVersions(linux, mac)[id.Device.ID].VersionState != "upgrade" {
		t.Fatal("new target did not supersede the prior one")
	}
	linux.Version = ""
	f.expect(f.request("admin", "POST", "fleet/version", linux), 200, nil)
	d := f.checkVersions(mac)[id.Device.ID]
	if d.TargetVersion != "" || d.VersionState != "unmanaged" || d.Version != "0.3.0" {
		t.Fatal("removal changed the device or retained a stale target")
	}
	var audits int
	err := f.store.DB.QueryRow("SELECT count(*) FROM audit WHERE w=? AND actor='lab-admin' AND action='fleet/version'", fleetTestSpace).Scan(&audits)
	if err != nil || audits != 4 {
		t.Fatal("missing target change or removal audit record", audits, err)
	}
}

func TestFleetVersionAuthorizationAndAtomicAudit(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	target := fleetTarget{OS: "linux", Arch: "amd64", Version: "0.3.1"}
	f.expect(f.request("", "POST", "fleet/version", target), 401, nil)
	for _, role := range []string{"viewer", "approver", "analyst"} {
		f.expect(f.request(role, "POST", "fleet/version", target), 403, nil)
	}
	foreign := f.request("admin", "POST", "fleet/version", target)
	foreign.Header.Set("X-Workspace", "fleet-other")
	f.expect(foreign, 403, nil)
	f.checkVersions()
	f.expect(f.request("admin", "POST", "fleet/version", target), 200, nil)
	for _, bad := range []any{
		obj{"os": "linux", "arch": "amd64"},
		obj{"os": "linux", "arch": "amd64", "version": nil},
		obj{"os": "linux", "arch": "amd64", "Version": ""},
		obj{"os": "linux", "arch": "amd64", "version": "", "url": "https://example.invalid"},
		json.RawMessage(`{"os":"linux","arch":"amd64","version":"0.2.1","version":""}`),
		fleetTarget{"linux", "amd64", "latest"}, fleetTarget{"linux", "x86_64", "1.0.0"}, fleetTarget{"other", "amd64", "1.0.0"},
	} {
		f.expect(f.request("admin", "POST", "fleet/version", bad), 400, nil)
	}
	if _, err := f.store.DB.Exec(`CREATE TRIGGER reject_version BEFORE INSERT ON audit WHEN NEW.action='fleet/version'
		BEGIN SELECT RAISE(ABORT,'synthetic audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	f.expect(f.request("admin", "POST", "fleet/version", fleetTarget{"linux", "amd64", ""}), 400, nil)
	f.checkVersions(target)
	var changes int
	if err := f.store.DB.QueryRow(`SELECT count(*) FROM history WHERE w=? AND case_id GLOB '@fleet-version:*'
		AND json_extract(data,'$.actor')='lab-admin'`, fleetTestSpace).Scan(&changes); err != nil || changes != 1 {
		t.Fatal("rejected version change persisted", changes, err)
	}
}

func TestFleetVersionLocalWorkspaceIsolation(t *testing.T) {
	dir := t.TempDir()
	store, _ := healthStore(t, dir)
	handler := store.Handler("127.0.0.1", http.NotFoundHandler())
	call := func(w, method, path string, data any) string {
		t.Helper()
		res := inferenceRequest(t.Context(), handler, w, method, path, "", data)
		if res.Code != 200 {
			t.Fatal(path, res.Code)
		}
		return res.Body.String()
	}
	target := fleetTarget{"linux", "amd64", "0.2.0"}
	call(fleetTestSpace, "POST", "fleet/version", target)
	if !strings.Contains(call(fleetTestSpace, "GET", "fleet", nil), encode(target)) {
		t.Fatal("missing locally configured target")
	}
	const other = "fleet-second"
	if _, err := store.EnableFleet(t.Context(), filepath.Join(dir, "registry"), other, "127.0.0.1", "https://127.0.0.1:8443", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call(other, "GET", "fleet", nil), `"targets":[]`) {
		t.Fatal("target crossed workspace boundary")
	}
}
