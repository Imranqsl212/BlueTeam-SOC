package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
)

func TestFleetPairSurvivesStaleRegistryAndRestoredEvidence(t *testing.T) {
	dir := t.TempDir()
	registry := filepath.Join(dir, "registry", "registry.json")
	oldDB := filepath.Join(dir, "previous.db")
	var id fleet.Identity
	var prior []byte
	if !t.Run("commit and revoke", func(t *testing.T) {
		f := startFleetLab(t, dir)
		id = f.enroll(fleet.Spec{Alias: "lab-mica", OS: "linux", Arch: "arm64", Profile: "minimal", Tags: []string{"synthetic"}})
		f.send(id, fleet.Receipt{}, nil)
		if err := f.store.Backup(t.Context(), oldDB); err != nil {
			t.Fatal(err)
		}
		var err error
		prior, err = os.ReadFile(registry)
		if err != nil {
			t.Fatal(err)
		}
		f.expect(f.request("admin", "POST", "fleet/revoke", obj{"id": id.Device.ID}), 200, nil)
	}) {
		return
	}
	if err := os.WriteFile(registry, prior, 0600); err != nil {
		t.Fatal(err)
	}
	if !t.Run("stale registry", func(t *testing.T) {
		f := startFleetLab(t, dir)
		f.ca = f.store.fleet.manager.CAPEM()
		f.send(id, fleet.Receipt{}, fleet.ErrRevoked)
		if !f.devices()[id.Device.ID].Revoked {
			t.Fatal("old credential became active")
		}
	}) {
		return
	}
	restored := filepath.Join(dir, "restored.db")
	if err := Restore(t.Context(), oldDB, restored); err != nil {
		t.Fatal(err)
	}
	open := func(name string) *Store {
		s, err := Open(name, Seed{}, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.DB.Close() })
		return s
	}
	connect := func(s *Store, folder string) error {
		_, err := s.EnableFleet(t.Context(), filepath.Join(dir, folder), fleetTestSpace, "127.0.0.1", "https://127.0.0.1:9443", "")
		return err
	}
	if err := connect(open(filepath.Join(dir, "unrelated.db")), "registry"); !errors.Is(err, errFleetPair) {
		t.Fatal("existing registry paired to empty database", err)
	}
	s := open(restored)
	if err := connect(s, "unrelated"); !errors.Is(err, errFleetPair) {
		t.Fatal("unrelated CA accepted", err)
	}
	if err := connect(s, "registry"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM fleet_denied WHERE w=? AND device=?", fleetTestSpace, id.Device.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("restored evidence did not recover revocation", err)
	}
}

// -fleet-rule is a bootstrap option. Restarting without a path should recover
// the exact validated rule, even if the original import file is unavailable.
func TestReceiverResumesInitialRule(t *testing.T) {
	dir := t.TempDir()
	start := func(rule string) error {
		s, err := Open(filepath.Join(dir, "evidence.db"), Seed{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer s.DB.Close()
		_, err = s.EnableFleet(t.Context(), filepath.Join(dir, "receiver"), fleetTestSpace, "127.0.0.1", "https://127.0.0.1:9443", rule)
		return err
	}
	custom := strings.Replace(defaultFleetRule, "name: su", "name: sleep", 1)
	for _, rule := range []string{custom, "", custom} {
		if err := start(rule); err != nil {
			t.Fatal("resume registered rule", err)
		}
	}
	if err := start(defaultFleetRule); err == nil {
		t.Fatal("silently replaced a different rule")
	}
}
