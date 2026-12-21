package app

import (
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

func TestMergeFleetDevicesKeepsProjectionForSameIdentity(t *testing.T) {
	previous := map[string]*fleetDevice{
		"device-a": {
			Device: fleet.Device{ID: "device-a", Spec: fleet.Spec{OS: "linux", Arch: "amd64"}},
			Events: 37, LastEvent: "event-37", VerifiedAt: "verified", Readings: []obj{{"cpu": 12}}, Alerts: 3, Risk: 44,
		},
	}
	latest := []fleet.Device{
		{ID: "device-a", Workspace: "fleet-lab", Spec: fleet.Spec{OS: "linux", Arch: "amd64"}, Version: "1.2.3", LastSeen: "new-time"},
		{ID: "device-b", Workspace: "fleet-lab", Spec: fleet.Spec{OS: "windows", Arch: "arm64"}, Version: "0.1.0"},
	}
	targets := []fleetTarget{{OS: "linux", Arch: "amd64", Version: "1.2.4"}}
	got := mergeFleetDevices(previous, latest, targets)
	if len(got) != 2 || got[0] != previous["device-a"] {
		t.Fatal("same identity did not reuse the loaded SQL projection")
	}
	if got[0].LastSeen != "new-time" || got[0].Events != 37 || got[0].LastEvent != "event-37" || got[0].VerifiedAt != "verified" ||
		got[0].Alerts != 3 || got[0].Risk != 44 || len(got[0].Readings) != 1 || got[0].TargetVersion != "1.2.4" || got[0].VersionState != "upgrade" {
		t.Fatalf("device refresh lost or failed to update data: %+v", got[0])
	}
	if got[1].ID != "device-b" || got[1].Readings == nil || len(got[1].Readings) != 0 || got[1].Events != 0 {
		t.Fatalf("newly enrolled device did not receive an empty projection: %+v", got[1])
	}
}

func TestFleetEndpointStatusUsesResponseClock(t *testing.T) {
	at := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	expiry := at.Add(time.Second).Format(time.RFC3339Nano)
	seen := at.Add(-44 * time.Second).Format(time.RFC3339Nano)
	d := fleet.Device{ExpiresAt: expiry, LastSeen: seen}
	if got := fleetEndpointStatus(d, at); got != "online" {
		t.Fatalf("status at 44 seconds: %s", got)
	}
	d.LastSeen = at.Add(-45 * time.Second).Format(time.RFC3339Nano)
	if got := fleetEndpointStatus(d, at); got != "offline" {
		t.Fatalf("status at 45 seconds: %s", got)
	}
	d.ExpiresAt = at.Format(time.RFC3339Nano)
	if got := fleetEndpointStatus(d, at); got != "expired" {
		t.Fatalf("status at expiration: %s", got)
	}
	d.Revoked = true
	if got := fleetEndpointStatus(d, at); got != "revoked" {
		t.Fatalf("revoked device status: %s", got)
	}
}
