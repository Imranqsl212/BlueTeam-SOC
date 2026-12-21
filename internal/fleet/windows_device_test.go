package fleet

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// The receiver runs locally. These synthetic rows test the Windows wire
// contract and grant limits without sampling this host or launching an agent.
func TestWindowsEnrollmentAndDeliveryBoundaries(t *testing.T) {
	m := openTest(t, testDir(t), nil)
	server := testReceiver(t, m)
	for _, arch := range []string{"amd64", "arm64"} {
		for _, profile := range []string{"minimal", "standard", "custom", "advanced"} {
			spec := alias("win-" + arch + "-" + profile)
			spec.OS, spec.Arch, spec.Profile = "windows", arch, profile
			identity := testIdentity(t, m, server, spec)
			d := identity.Device
			row := func(kind, fields string) json.RawMessage {
				return json.RawMessage(fmt.Sprintf(`{"kind":%q,"device_id":%q,"host_alias":%q%s}`, kind, d.ID, d.Alias, fields))
			}
			host := fmt.Sprintf(`,"os":"windows","arch":%q`, arch)
			scope, metrics := "none", "disabled"
			if profile == "standard" || profile == "advanced" {
				scope, metrics = "single", "partial"
			}
			health := host + fmt.Sprintf(`,"collection_profile":%q,"process_scope":%q,"process_count":0,"metrics_visibility":%q`, profile, scope, metrics)
			rows := []json.RawMessage{row("endpoint_registration", host), row("endpoint_health", health)}
			process := row("process_observed", `,"ppid":0,"parent":""`)
			if profile == "minimal" {
				if authorizeRow(d, process) {
					t.Fatal("minimal accepted a process")
				}
			} else {
				rows = append(rows, process)
			}
			for i, kind := range []string{"file_integrity_observation", "file_integrity_change", "file_integrity_error"} {
				fields := fmt.Sprintf(`,"schema":1,"sequence":%d,"observed_unix_ms":1784000000123,"path":"C:\\Training\\sample.ini"`, i+4)
				if kind == "file_integrity_error" {
					fields += `,"error":"Selected file unavailable or unstable"`
				} else {
					fields += fmt.Sprintf(`,"modified_unix_ms":1784000000000,"bytes":2097152,"sha256":%q`, strings.Repeat("a", 64))
				}
				event := row(kind, fields)
				if authorizeRow(d, event) != (profile == "advanced") || authorizeRow(d, row(kind, "")) {
					t.Fatal("unexpected file access for", profile)
				}
				if profile == "advanced" {
					rows = append(rows, event)
				}
			}
			r, err := Send(t.Context(), server.URL, m.CAPEM(), identity, rows, "0.1")
			if err != nil || r.Accepted != len(rows) {
				t.Fatalf("%s %s: %+v %v", profile, arch, r, err)
			}
			if profile == "advanced" {
				oversized := json.RawMessage(strings.Replace(string(rows[3]), `"bytes":2097152`, `"bytes":2097153`, 1))
				receipt, err := Send(t.Context(), server.URL, m.CAPEM(), identity, []json.RawMessage{rows[3], oversized}, "0.1")
				requireError(t, err, ErrInvalid)
				if receipt.Accepted != 0 {
					t.Fatal("part of a rejected batch was accepted")
				}
			}
			for _, record := range []json.RawMessage{
				row("endpoint_registration", `,"os":"linux","arch":"amd64"`),
				row("process_start", `,"ppid":4,"parent":""`), row("process_exit", `,"ppid":0,"parent":"outside"`),
				row("endpoint_health", health+`,"network_visibility":"polling"`),
				row("network_connection", ""), row("software_inventory", ""),
				row("endpoint_health", host+`,"process_scope":"all","metrics_visibility":"disabled","collection_profile":"custom"`),
			} {
				if authorizeRow(d, record) {
					t.Fatal("unsupported Windows data accepted")
				}
			}
			if err := m.Revoke(testWorkspace, d.ID); err != nil {
				t.Fatal(err)
			}
			_, err = Send(t.Context(), server.URL, m.CAPEM(), identity, rows, "0.1")
			requireError(t, err, ErrRevoked)
		}
	}
}

func TestWindowsAdvancedFileRequiresCompleteEvidence(t *testing.T) {
	d := Device{ID: strings.Repeat("b", 32), Spec: Spec{OS: "windows", Arch: "amd64", Alias: "fixture", Profile: "advanced"}}
	for _, kind := range []string{"file_integrity_observation", "file_integrity_change", "file_integrity_error"} {
		t.Run(kind, func(t *testing.T) {
			row := map[string]any{
				"schema": 1, "sequence": 1, "device_id": d.ID, "host_alias": d.Alias, "kind": kind,
				"observed_unix_ms": 1784000000123, "path": `C:\Training\sample.ini`,
			}
			if kind == "file_integrity_error" {
				row["error"] = "Selected file unavailable or unstable"
			} else {
				row["modified_unix_ms"], row["bytes"], row["sha256"] = 1784000000000, 0, strings.Repeat("a", 64)
			}
			allowed := func(v map[string]any) bool {
				t.Helper()
				encoded, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				return authorizeRow(d, encoded)
			}
			if !allowed(row) {
				t.Fatal("valid file evidence rejected")
			}
			for field := range row {
				partial := maps.Clone(row)
				delete(partial, field)
				if allowed(partial) {
					t.Fatalf("accepted missing %s", field)
				}
				partial[field] = nil
				if allowed(partial) {
					t.Fatalf("accepted null %s", field)
				}
			}
			for _, wrong := range []any{2<<20 + 1, -1, 0.5, "0", true} {
				partial := maps.Clone(row)
				partial["bytes"] = wrong
				if allowed(partial) {
					t.Fatalf("accepted unexpected size %v", wrong)
				}
			}
			for field, wrong := range map[string]any{"path": " ", "sha256": "invalid", "modified_unix_ms": -1, "content": "sample text", "error": ""} {
				partial := maps.Clone(row)
				partial[field] = wrong
				if allowed(partial) {
					t.Fatalf("accepted invalid %s", field)
				}
			}
		})
	}
}
