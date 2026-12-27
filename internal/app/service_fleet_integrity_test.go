package app

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceinput"
)

// This is a string in a synthetic receipt. No test creates or opens a monitored file.
const serviceIntegrityPath = "/synthetic/blue-control.txt"

func integrityBinding(d fleet.Device) fileBinding {
	return fileBinding{
		Workspace: serviceTestSpace, Service: "shop", Environment: "production", Source: "release_node",
		Format: "linux", Resource: d.Alias,
		Fleet: &serviceFleetBinding{
			Workspace: d.Workspace, DeviceID: d.ID,
			FileCheck: &serviceinput.FileCheck{
				Label: "release_marker", PathSHA256: hash(serviceIntegrityPath), ExpectedSHA256: hash("release=blue\n"),
			},
		},
	}
}

func TestServiceFleetIntegrityConfiguration(t *testing.T) {
	d := fleet.Device{Workspace: fleetTestSpace, ID: strings.Repeat("1", 32), Spec: fleet.Spec{Alias: "edge-one"}}
	b := integrityBinding(d)
	cfg := serviceConfig{Workspaces: []string{b.Workspace}, Inputs: []fileBinding{b}}
	raw := encode(cfg)
	s := serviceFixture(t).s
	try := func(text string) error {
		t.Helper()
		file := filepath.Join(t.TempDir(), "private.json")
		projectionCheck(t, os.WriteFile(file, []byte(text), 0600))
		return s.ConfigureServices(t.Context(), file, "lite", false, nil)
	}
	for _, edit := range [][2]string{
		{`"file_check":{`, `"file_check":{"all":true,`},
		{`"label":`, `"label":"alternate","label":`},
		{`"label":`, `"Label":`},
		{`"release_marker"`, `""`},
		{`"path_sha256":`, `"path_sha256":null,"path_sha256":`},
		{`"path_sha256":`, `"path_sha257":`},
		{`"path_sha256":`, `"path":`},
		{b.Fleet.FileCheck.PathSHA256, ""},
		{b.Fleet.FileCheck.ExpectedSHA256, "INVALID"},
	} {
		changed := strings.Replace(raw, edit[0], edit[1], 1)
		if changed == raw || !errors.Is(try(changed), errServiceConfig) {
			t.Fatal("ambiguous, missing or unsupported private selection was accepted")
		}
	}
	projectionCheck(t, try(raw))
	selected, ok := s.services.binding(b.Workspace, b.Service, b.Source)
	if !ok || selected.selection().HealthOnly() || selected.Fleet.FileCheck == nil ||
		*selected.Fleet.FileCheck != *b.Fleet.FileCheck {
		t.Fatal("the configured file check did not survive registration")
	}
	b.Fleet.FileCheck = nil
	if strings.Contains(encode(b), "file_check") || !b.selection().HealthOnly() {
		t.Fatal("the pre-existing health-only binding changed")
	}
}

func syntheticIntegrityRow(d fleet.Device, at time.Time, seq int, kind, path, digest string) json.RawMessage {
	stamp := at.Add(time.Duration(seq) * time.Millisecond).UnixMilli()
	fields := obj{"observed_unix_ms": stamp, "path": path}
	if kind == "file_integrity_error" {
		fields["error"] = "OMIT private synthetic reason"
	} else {
		fields["sha256"], fields["bytes"], fields["modified_unix_ms"] = digest, 13, stamp
	}
	return fleetRow(d, seq, kind, fields)
}

func TestServiceFleetIntegrityProjection(t *testing.T) {
	f := startFleetLab(t, t.TempDir())
	spec := fleet.Spec{Alias: "edge-one", OS: "linux", Arch: "amd64", Profile: "custom"}
	id := f.enroll(spec)
	b := integrityBinding(id.Device)
	check := b.Fleet.FileCheck
	ctx := t.Context()
	projectionCheck(t, f.store.ConfigureServices(ctx, serviceFleetConfig(t, b), "lite", false, nil))
	minimal := f.enroll(fleet.Spec{Alias: "health-only", OS: "linux", Arch: "amd64", Profile: "minimal"})
	if _, reason := f.store.serviceFleetAccess(ctx, integrityBinding(minimal.Device)); reason != "fleet_device_inactive" {
		t.Fatal("Minimal was allowed to project file results")
	}
	api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
	const endpoint = "services/shop/sources"
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
	alternate := hash("release=teal\n")
	row := func(seq int, kind, path, digest string) json.RawMessage {
		return syntheticIntegrityRow(id.Device, at, seq, "file_integrity_"+kind, path, digest)
	}
	// A previously committed observation belongs only to Fleet.
	f.send(id, fleet.Receipt{Accepted: 1}, nil, row(1, "observation", serviceIntegrityPath, alternate))
	raw := api.call(b.Workspace, "services", nil, 200, nil)
	if !strings.Contains(raw, `"file_label":"release_marker"`) || !strings.Contains(raw, `"via":"fleet"`) {
		t.Fatal("operator cannot identify the selected Fleet check")
	}
	api.call(b.Workspace, "services", shopDefinition(), 200, nil)
	def := obj{"id": b.Source, "format": "linux", "mode": "live", "resource": b.Resource, "trusted_request_id": false}
	api.call(b.Workspace, endpoint, def, 400, nil)
	for k, v := range (obj{"file_label": check.Label, "confirm_file_label": "wrong_label"}) {
		invalid := maps.Clone(def)
		invalid[k] = v
		api.call(b.Workspace, endpoint, invalid, 400, nil)
	}
	def["confirm_file_label"] = check.Label
	var registration serviceSource
	raw += api.call(b.Workspace, endpoint, def, 200, &registration)
	if registration.FileLabel != check.Label || strings.Contains(raw, `"file_observed_at"`) || strings.Contains(raw, `"file_integrity"`) {
		t.Fatal("registration did not distinguish a binding from an observation")
	}
	before := pollBoundFleet(t, f.store, b, 0)
	batch := []json.RawMessage{
		row(2, "observation", serviceIntegrityPath+".other", alternate),
		row(3, "observation", serviceIntegrityPath, check.ExpectedSHA256),
		row(4, "change", serviceIntegrityPath, alternate),
		row(5, "error", serviceIntegrityPath, ""),
	}
	f.send(id, fleet.Receipt{Accepted: len(batch)}, nil, batch...)
	f.send(id, fleet.Receipt{Duplicates: len(batch)}, nil, batch...)
	spec.Alias = "another-node"
	other := f.enroll(spec)
	f.send(other, fleet.Receipt{Accepted: 1}, nil,
		syntheticIntegrityRow(other.Device, at, 1, "file_integrity_change", serviceIntegrityPath, alternate))
	after := pollBoundFleet(t, f.store, b, 3)
	if before.Accepted != 0 || after.Accepted != 3 || after.Duplicates != 0 ||
		after.Heartbeat != "" || after.HeartbeatTime != "" {
		t.Fatal("replayed evidence, changed scope or fabricated heartbeat")
	}
	// Pausing the service does not pause an already authorized Fleet sender.
	api.call(b.Workspace, endpoint+"/"+b.Source+"/pause", obj{}, 200, nil)
	f.send(id, fleet.Receipt{Accepted: 1}, nil, row(6, "observation", serviceIntegrityPath, check.ExpectedSHA256))
	if current := pollBoundFleet(t, f.store, b, 0); current.checkpoint != after.checkpoint {
		t.Fatal("paused service cursor advanced")
	}
	api.call(b.Workspace, endpoint+"/"+b.Source+"/resume", obj{}, 200, nil)
	latest := pollBoundFleet(t, f.store, b, 1)
	if latest.Accepted != 4 || latest.Invalid != 0 || latest.Conflicts != 0 {
		t.Fatal("recovery failed to preserve the confirmed prefix")
	}

	var page servicePage
	raw += api.call(b.Workspace, "services/shop/events", nil, 200, &page)
	if len(page.Events) != 4 {
		t.Fatal("events from before registration, another path or another device were included")
	}
	counts := map[string]int{}
	for _, e := range page.Events {
		value, ok := e.Attrs["integrity"].(string)
		if !ok || e.Kind != "file_check" || e.Attrs["file_label"] != check.Label || e.Attrs["source_id"] != b.Source {
			t.Fatal("the service changed the file control scope")
		}
		counts[value]++
	}
	if !maps.Equal(counts, map[string]int{"match": 2, "different": 1, "unavailable": 1}) {
		t.Fatal("wrong reference comparison or error result")
	}
	// Only minimized rows may enter the service's original record store.
	for _, query := range []string{
		"SELECT group_concat(raw) FROM originals WHERE w=?",
		"SELECT group_concat(data) FROM events WHERE w=?",
		"SELECT group_concat(config || stats || checkpoint) FROM service_inputs WHERE w=?",
	} {
		var text string
		projectionCheck(t, f.store.DB.QueryRow(query, b.Workspace).Scan(&text))
		raw += text
	}
	for _, private := range []string{serviceIntegrityPath, check.PathSHA256, check.ExpectedSHA256, alternate,
		"OMIT", id.Device.ID, b.Fleet.Workspace, other.Device.ID, other.Device.Alias,
		`"path"`, `"path_sha256"`, `"expected_sha256"`, `"sha256"`, `"modified_unix_ms"`} {
		if strings.Contains(raw, private) {
			t.Fatal("private Fleet metadata entered the service")
		}
	}
	// Neither a standard Linux file nor an HTTP client can supply the result.
	manual := obj{"id": "manual", "format": "linux", "mode": "import", "resource": "another", "trusted_request_id": false}
	withLabel := maps.Clone(manual)
	withLabel["confirm_file_label"] = check.Label
	api.call(b.Workspace, endpoint, withLabel, 400, nil)
	api.call(b.Workspace, endpoint, manual, 200, nil)
	payload := obj{"data": encode(obj{"id": "synthetic", "ts": at.Format(time.RFC3339), "kind": "file_check",
		"file_label": check.Label, "integrity": "match"})}
	var summary ingest.Summary
	api.call(b.Workspace, endpoint+"/manual/import", payload, 200, &summary)
	if summary.Invalid != 1 || summary.Accepted != 0 {
		t.Fatal("an import asserted a Fleet comparison")
	}
	api.call(b.Workspace, endpoint+"/"+b.Source+"/import", payload, 400, nil)

	// A different reference requires a new source even if its label is unchanged.
	changed, selection, replacement := b, *b.Fleet, *check
	replacement.ExpectedSHA256 = alternate
	selection.FileCheck = &replacement
	changed.Fleet = &selection
	if current := pollBoundFleet(t, f.store, changed, 0); current.Reason != "fleet_source_changed" || current.checkpoint != latest.checkpoint {
		t.Fatal("an unapproved reference change updated the existing source")
	}
	f.send(id, fleet.Receipt{Accepted: 1}, nil, row(7, "change", serviceIntegrityPath, alternate))
	f.expect(f.request("admin", "POST", "fleet/revoke", obj{"id": id.Device.ID}), 200, nil)
	if current := pollBoundFleet(t, f.store, b, 0); current.Reason != "fleet_device_inactive" || current.Accepted != 4 {
		t.Fatal("a revoked device updated file evidence")
	}
}
