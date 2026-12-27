package serviceinput_test

import (
	"bytes"
	"maps"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

func TestFleetLinuxSelection(t *testing.T) {
	device := strings.Repeat("7", 32)
	selected := serviceinput.FleetLinux{Workspace: "fleet-lab", DeviceID: device, Alias: "node-one",
		Units: []string{"shop.service"}, Processes: []string{"worker"}, LoginOutcomes: true}
	if !selected.Valid() || selected.HealthOnly() {
		t.Fatal("expected selected Linux sources")
	}
	for _, change := range []func(*serviceinput.FleetLinux){
		func(f *serviceinput.FleetLinux) { f.DeviceID = "abc" },
		func(f *serviceinput.FleetLinux) { f.Workspace = "svc-main" },
		func(f *serviceinput.FleetLinux) { f.Alias = "invalid alias" },
		func(f *serviceinput.FleetLinux) { f.Units = []string{"invalid"} },
		func(f *serviceinput.FleetLinux) { f.Units = []string{"a.service", "a.service"} },
		func(f *serviceinput.FleetLinux) { f.Processes = []string{"invalid --flag"} },
		func(f *serviceinput.FleetLinux) { f.Processes = []string{"a", "a"} },
		func(f *serviceinput.FleetLinux) { f.Processes = make([]string, 65) },
	} {
		bad := selected
		change(&bad)
		if bad.Valid() {
			t.Fatal("invalid selection")
		}
	}
	health := selected
	health.Units, health.Processes, health.LoginOutcomes = nil, nil, false
	if !health.Valid() || !health.HealthOnly() {
		t.Fatal("expected minimal selection")
	}
	e := model.Event{Workspace: selected.Workspace, ID: device + ":42", Host: selected.Alias, Source: "authenticated-endpoint",
		Product: "bluesoc-endpoint", TS: "2026-03-10T11:00:10Z", Kind: "endpoint_health",
		Attrs: map[string]any{"device_id": device, "host_alias": selected.Alias, "os": "linux", "process_scope": "single",
			"process_visibility": "polling", "security_event_visibility": "polling", "original": "OMIT", "src_ip": "192.0.2.9",
			"pid": 321654, "path": "/tmp/OMIT", "user": "OMIT", "auth": "admin_success"}}
	evidence := func(kind, want string, f serviceinput.FleetLinux, failed bool) {
		t.Helper()
		e.Kind = kind
		line, degraded, err := f.Project(e)
		if err != nil || degraded != failed || (line == nil) != (want == "") {
			t.Fatalf("wrong selection or source health for %s", kind)
		}
		if want == "" {
			return
		}
		for _, omit := range []string{device, "192.0.2.", selected.Alias, selected.Workspace, "321654", "OMIT", "admin_success"} {
			if bytes.Contains(line, []byte(omit)) {
				t.Fatal("private Fleet attribute left the projection")
			}
		}
		if got := event(t, binding("linux"), string(line)); got.Kind != want || got.TS != e.TS {
			t.Fatal("kind or clock changed")
		}
	}
	evidence("endpoint_health", "heartbeat", selected, false)
	e.Attrs["security_event_visibility"] = "error"
	evidence("endpoint_health", "heartbeat", selected, true)
	evidence("endpoint_health", "heartbeat", health, false)
	e.Attrs["security_event_visibility"] = "polling"
	e.Attrs["process_scope"] = "none"
	evidence("endpoint_health", "heartbeat", selected, true)
	for _, kind := range []string{"process_start", "process_observed", "process_exit"} {
		e.Attrs["name"] = "worker"
		evidence(kind, kind, selected, false)
		evidence(kind, "", health, false)
		e.Attrs["name"] = "OMIT"
		evidence(kind, "", selected, false)
	}
	e.Attrs["service"] = "shop.service"
	for change, want := range map[string]string{"started": "service_start", "stopped": "service_stop", "failed": "service_failed"} {
		e.Attrs["change"] = change
		evidence("service_change", want, selected, false)
		evidence("service_change", "", health, false)
	}
	e.Attrs["service"] = "sshd"
	for _, result := range []string{"success", "failure"} {
		e.Attrs["result"] = result
		evidence("login", "login", selected, false)
		evidence("login", "", health, false)
	}
	for _, kind := range []string{"endpoint_registration", "connection_test", "file_integrity_change", "network_connection"} {
		evidence(kind, "", selected, false)
	}
	for _, change := range []func(*model.Event){
		func(e *model.Event) { e.ID = device + ":01" },
		func(e *model.Event) { e.ID = strings.Repeat("6", 32) + ":1" },
		func(e *model.Event) { e.Workspace = "fleet-other" },
		func(e *model.Event) { e.Source = "other" },
		func(e *model.Event) { e.Host = "different" },
		func(e *model.Event) { e.Kind = "login"; e.Attrs["service"] = "sshd"; e.Attrs["result"] = "OMIT" },
		func(e *model.Event) {
			e.Kind = "service_change"
			e.Attrs["service"] = "shop.service"
			e.Attrs["change"] = "OMIT"
		},
		func(e *model.Event) { e.Kind = "endpoint_health"; e.Attrs["os"] = "macos" },
	} {
		bad := e
		bad.Attrs = maps.Clone(e.Attrs)
		change(&bad)
		if data, _, err := selected.Project(bad); data != nil || err == nil || strings.Contains(err.Error(), "OMIT") {
			t.Fatal("unexpected Fleet projection")
		}
	}
}
