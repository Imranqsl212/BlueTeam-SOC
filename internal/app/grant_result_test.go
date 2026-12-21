package app

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
)

func TestEnrollmentErrorContract(t *testing.T) {
	spec := fleet.Spec{Alias: "sample-node", OS: "linux", Arch: "arm64", Profile: "minimal"}
	rejected := func(t *testing.T, f *fleetLab, input fleet.Spec, status int, code, reason string) {
		t.Helper()
		var value map[string]any
		f.expect(f.request("admin", http.MethodPost, "fleet/grants", input), status, &value)
		if len(value) != 2 || value["code"] != code || value["error"] != reason {
			// Never print a grant or internal database message on failure.
			t.Errorf("unexpected status detail or extra fields for %s", code)
		}
	}
	t.Run("input and duplicate", func(t *testing.T) {
		f := startFleetLab(t, t.TempDir())
		invalid := spec
		invalid.Alias = "invalid alias"
		rejected(t, f, invalid, 400, "grant_invalid", fleet.ErrInvalid.Error())
		f.enroll(spec)
		rejected(t, f, spec, 400, "alias_conflict", fleet.ErrConflict.Error())
	})
	t.Run("registry", func(t *testing.T) {
		dir := t.TempDir()
		f := startFleetLab(t, dir)
		path := filepath.Join(dir, "registry", "registry.json")
		if err := os.WriteFile(path, []byte("temporary-broken-fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		rejected(t, f, spec, 503, "registry_unavailable", fleet.ErrUnavailable.Error())
	})
	t.Run("audit", func(t *testing.T) {
		f := startFleetLab(t, t.TempDir())
		if _, err := f.store.DB.Exec("CREATE TRIGGER refuse_grant BEFORE INSERT ON audit WHEN NEW.action='fleet/grants' BEGIN SELECT RAISE(ABORT,'synthetic private detail'); END;"); err != nil {
			t.Fatal(err)
		}
		rejected(t, f, spec, 503, "grant_audit_unavailable", "grant audit could not be saved")
		if _, err := f.store.DB.Exec("DROP TRIGGER refuse_grant"); err != nil {
			t.Fatal(err)
		}
		f.enroll(spec)
		var n int
		if e := f.store.DB.QueryRow("SELECT COUNT(*) FROM audit WHERE action='fleet/grants'").Scan(&n); e != nil || n != 1 {
			t.Fatal("explicit replacement did not leave exactly one issued grant audit entry")
		}
	})
}

func TestFleetChangeContract(t *testing.T) {
	spec := fleet.Spec{Alias: "change-lab", OS: "linux", Arch: "arm64", Profile: "minimal"}
	rejected := func(t *testing.T, f *fleetLab, method, path string, input any, status int, code string) {
		t.Helper()
		var value map[string]any
		f.expect(f.request("admin", method, path, input), status, &value)
		reason, ok := value["error"].(string)
		if len(value) != 2 || value["code"] != code || !ok || reason == "" || strings.Contains(reason, "synthetic") {
			t.Errorf("unexpected or unsanitized result for %s", code)
		}
	}
	t.Run("unavailable registry", func(t *testing.T) {
		dir := t.TempDir()
		f := startFleetLab(t, dir)
		id := f.enroll(spec)
		if err := os.WriteFile(filepath.Join(dir, "registry", "registry.json"), []byte("temporary-broken-fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		rejected(t, f, "GET", "fleet?limit=25", nil, 503, "registry_unavailable")
		for _, action := range []string{"update", "revoke"} {
			rejected(t, f, "POST", "fleet/"+action, obj{"id": id.Device.ID}, 503, "registry_unavailable")
		}
	})
	t.Run("limits and validation", func(t *testing.T) {
		f := startFleetLab(t, t.TempDir())
		prefs := spec
		for i := 0; i < 16; i++ {
			prefs.Tags = append(prefs.Tags, strconv.Itoa(i))
		}
		id := f.enroll(prefs).Device.ID
		if len(f.devices()[id].Tags) != 16 {
			t.Fatal("valid labels not saved")
		}
		prefs.Tags = append(prefs.Tags, "extra")
		rejected(t, f, "POST", "fleet/update", obj{"id": id, "tags": prefs.Tags}, 400, "device_invalid")
		if len(f.devices()[id].Tags) != 16 {
			t.Fatal("rejected labels changed the registry")
		}
	})

	t.Run("change applied before local write failed", func(t *testing.T) {
		f := startFleetLab(t, t.TempDir())
		first := f.enroll(spec)
		id := first.Device.ID
		if _, err := f.store.DB.Exec("CREATE TRIGGER refuse_change BEFORE INSERT ON audit WHEN NEW.action IN ('fleet/update','fleet/revoke') BEGIN SELECT RAISE(ABORT,'synthetic storage detail'); END;"); err != nil {
			t.Fatal(err)
		}
		rejected(t, f, "POST", "fleet/update", obj{"id": id, "group": "purple"}, 503, "device_audit_unavailable")
		if d := f.devices()[id]; d.Group != "purple" || d.Revoked {
			t.Fatal("unexpected registry state after failed audit")
		}
		rejected(t, f, "POST", "fleet/revoke", obj{"id": id}, 503, "device_audit_unavailable")
		if !f.devices()[id].Revoked {
			t.Fatal("audit failure undid revocation")
		}
		f.send(first, fleet.Receipt{}, fleet.ErrRevoked, fleetLogin(first.Device, 1, "success"))
		rejected(t, f, "POST", "fleet/update", obj{"id": id, "group": "green"}, 400, "device_revoked")
		if _, err := f.store.DB.Exec("DROP TRIGGER refuse_change"); err != nil {
			t.Fatal(err)
		}
		f.expect(f.request("admin", "POST", "fleet/revoke", obj{"id": id}), 200, nil)
		var denied int
		if err := f.store.DB.QueryRow("SELECT count(*) FROM fleet_denied").Scan(&denied); err != nil || denied != 1 {
			t.Fatal("denial was not reconciled")
		}
	})
}

func TestGrantMatchesOnlyItsEnrollment(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	spec := fleet.Spec{Alias: "reused", OS: "linux", Arch: "arm64", Profile: "minimal"}
	type invitation struct {
		fleet.Grant
		Expected string `json:"expected_device_id"`
		CA       string `json:"ca_pem"`
	}
	issue := func() invitation {
		var result invitation
		f.expect(f.request("admin", "POST", "fleet/grants", spec), 200, &result)
		if len(result.Expected) != 32 || strings.Contains(result.Token, result.Expected) {
			t.Fatal("grant lacks an independent enrollment reference")
		}
		return result
	}
	stale, current := issue(), issue()
	if current.Expected == stale.Expected {
		t.Fatal("superseded invitation matches its replacement")
	}
	if _, err := fleet.Enroll(t.Context(), f.sensor.URL, stale.CA, stale.Token); !errors.Is(err, fleet.ErrDenied) {
		t.Fatal("replaced grant accepted")
	}
	id, err := fleet.Enroll(t.Context(), f.sensor.URL, current.CA, current.Token)
	if err != nil || id.Device.ID != current.Expected {
		t.Fatal("issued grant did not identify the device")
	}
	var page struct{ Devices []fleetDevice }
	f.expect(f.request("admin", "GET", "fleet?active_alias=reused", nil), 200, &page)
	if len(page.Devices) != 1 || page.Devices[0].ID != current.Expected || page.Devices[0].ID == stale.Expected {
		t.Fatal("alias lookup credited the wrong invitation")
	}
}

// The device registry and the SQLite projection have separate commit points.
// Interrupt the path after the first commit. A fresh receiver must reconcile
// the denial without fabricating a successful audit entry for the old user.
func TestFleetChangeRecoveryWithoutRetry(t *testing.T) {
	dir := t.TempDir()
	var old fleet.Identity
	var invitation struct {
		Token    string `json:"token"`
		Expected string `json:"expected_device_id"`
	}
	if !t.Run("leave denial and new pending grant", func(t *testing.T) {
		f := startFleetLab(t, dir)
		spec := fleet.Spec{Alias: "lab-reopen", OS: "linux", Arch: "arm64", Profile: "minimal"}
		old = f.enroll(spec)
		if _, err := f.store.DB.Exec("CREATE TRIGGER interrupt_deny BEFORE INSERT ON audit WHEN NEW.action='fleet/revoke' BEGIN SELECT RAISE(ABORT,'interrupted'); END;"); err != nil {
			t.Fatal(err)
		}
		f.expect(f.request("admin", "POST", "fleet/revoke", obj{"id": old.Device.ID}), 503, nil)
		var denied int
		if err := f.store.DB.QueryRow("SELECT count(*) FROM fleet_denied").Scan(&denied); err != nil || denied != 0 {
			t.Fatal("failed to exercise the split commit")
		}
		if _, err := f.store.DB.Exec("DROP TRIGGER interrupt_deny"); err != nil {
			t.Fatal(err)
		}
		f.expect(f.request("admin", "POST", "fleet/grants", spec), 200, &invitation)
		if invitation.Token == "" || len(invitation.Expected) != 32 || invitation.Expected == old.Device.ID {
			t.Fatal("missing distinct replacement")
		}
	}) {
		return
	}
	t.Run("reconcile from disk", func(t *testing.T) {
		f := startFleetLab(t, dir)
		f.ca = f.store.fleet.manager.CAPEM()
		f.send(old, fleet.Receipt{}, fleet.ErrRevoked)
		next, err := fleet.Enroll(t.Context(), f.sensor.URL, f.ca, invitation.Token)
		if err != nil || next.Device.ID != invitation.Expected {
			t.Fatal("pending invitation changed identity on reopen")
		}
		f.send(next, fleet.Receipt{}, nil)
		list := f.devices()
		if len(list) != 2 || !list[old.Device.ID].Revoked || list[invitation.Expected].Revoked {
			t.Fatal("alias reassignment affected original denial")
		}
		var denied, audited int
		if err := f.store.DB.QueryRow("SELECT count(*) FROM fleet_denied WHERE w=? AND device=?", fleetTestSpace, old.Device.ID).Scan(&denied); err != nil || denied != 1 {
			t.Fatal("missing reconciled denial")
		}
		if err := f.store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='fleet/revoke' AND actor='lab-admin'").Scan(&audited); err != nil || audited != 0 {
			t.Fatal("inaccurate audit after reopening")
		}
	})
}
