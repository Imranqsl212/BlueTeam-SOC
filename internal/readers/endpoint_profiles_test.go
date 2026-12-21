package readers

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// Original synthetic schema 1 samples. The tests never probe the host.
func endpointSample(kind string, attrs record) record {
	row := record{
		"schema": 1, "kind": kind, "host_alias": "training-node",
		"device_id": endpointTestDevice, "observed_unix_ms": 1784000000123,
	}
	for k, v := range attrs {
		row[k] = v
	}
	return row
}

func endpointHealthSample(profile string) record {
	row := endpointSample("endpoint_health", record{
		"os": "linux", "arch": "aarch64", "collector_version": "0.1.0",
		"logical_cpus": 2, "collector_uptime_ms": 1234, "collector_cpu_user_ms": 10, "collector_cpu_system_ms": 3,
		"collector_max_rss_bytes": 1048576, "collector_resource_visibility": "available",
		"process_visibility": "disabled", "process_error": nil, "process_count": 0,
		"process_scope": "none", "collection_profile": profile, "metrics_visibility": "disabled",
		"network_visibility": "disabled", "security_event_visibility": "disabled", "software_visibility": "disabled",
	})
	if profile == "advanced" || profile == "standard" {
		row["process_visibility"] = "polling"
		row["process_count"] = 5
		row["process_scope"] = "tree"
		row["metrics_visibility"] = "available"
		row["cpu_total_ticks"], row["cpu_idle_ticks"] = 11000, 9000
		row["memory_total_bytes"], row["memory_available_bytes"] = 8388608, 4096
		row["disk_total_bytes"], row["disk_available_bytes"] = 10485760, 1048576
	}
	if profile == "advanced" {
		row["network_visibility"] = "polling"
		row["security_event_visibility"] = "polling"
		row["software_visibility"] = "polling"
	}
	return row
}

func endpointJSON(t *testing.T, sequence int, row record) string {
	t.Helper()
	row["sequence"] = sequence
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func endpointAdvancedRows() []record {
	return []record{
		endpointSample("connection_test", nil),
		endpointHealthSample("advanced"),
		endpointSample("network_connection", record{"src_ip": "192.0.2.12", "dst_ip": "198.51.100.8", "src_port": 8080, "dst_port": 443, "protocol": "tcp", "change": "opened"}),
		endpointSample("login", record{"src_ip": "2001:db8::5", "service": "sshd", "result": "failure"}),
		endpointSample("login", record{"src_ip": "192.0.2.9", "service": "sshd", "result": "success"}),
		endpointSample("service_change", record{"service": "sample-check@1.service", "change": "started"}),
		endpointSample("security_event", record{"action": "apparmor_denied"}),
		endpointSample("software_inventory", record{"package": "sample-utils", "version": "1:2.3.1-1+deb1", "architecture": "arm64", "change": "installed"}),
	}
}

func TestEndpointAdvancedBatchThroughIngestion(t *testing.T) {
	rows := endpointAdvancedRows()
	var lines []string
	for i, row := range rows {
		lines = append(lines, endpointJSON(t, i+1, row))
	}
	data, err := Convert("endpoint", strings.Join(lines, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	summary, err := ingest.Read(strings.NewReader(data), ingest.Settings{Workspace: "scope-unit", Source: "fixture"}, time.Unix(0, 0), func(event model.Event, _ []byte) (string, error) {
		events = append(events, event)
		return "accepted", nil
	})
	if err != nil || summary.Accepted != len(rows) || len(events) != len(rows) {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	for i, e := range events {
		if e.Kind != rows[i]["kind"] || e.ID != fmt.Sprintf("%s:%d", endpointTestDevice, i+1) || e.Product != "bluesoc-endpoint" ||
			e.Host != "training-node" || e.Workspace != "scope-unit" || e.User != "" || e.Proc != "" || e.Parent != "" {
			t.Errorf("unexpected context for row %d", i)
		}
		if e.Attrs["original"] != lines[i] || e.Attrs["original_sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(lines[i]))) {
			t.Errorf("lost provenance for row %d", i)
		}
	}
	if events[1].Attrs["memory_available_bytes"] != json.Number("4096") || events[2].Attrs["dst_port"] != json.Number("443") ||
		events[3].Attrs["result"] != "failure" || events[4].Attrs["result"] != "success" || events[7].Attrs["architecture"] != "arm64" {
		t.Fatal("typed activity or health fields lost")
	}
}

func TestEndpointProfilesAndPartialVisibility(t *testing.T) {
	partial := endpointHealthSample("custom")
	partial["metrics_visibility"] = "partial"
	partial["disk_total_bytes"] = 1000
	partial["disk_available_bytes"] = 0
	partial["software_visibility"] = "error"
	limited := endpointHealthSample("custom")
	limited["os"] = "macos"
	limited["process_scope"] = "all"
	limited["process_visibility"] = "polling_permission_limited"
	limited["process_count"] = 1
	limited["metrics_visibility"] = "unavailable"
	failed := endpointHealthSample("standard")
	failed["process_visibility"] = "error"
	failed["process_count"] = 0
	failed["process_error"] = "selected process changed during poll"
	for _, row := range []record{
		endpointHealthSample("minimal"), endpointHealthSample("standard"), endpointHealthSample("advanced"),
		endpointHealthSample("custom"), partial, limited, failed,
	} {
		if _, err := Convert("endpoint", endpointJSON(t, 1, row)); err != nil {
			t.Errorf("%s: %v", row["collection_profile"], err)
		}
	}
}

func TestWindowsCustomHealthExcludesSystemMetrics(t *testing.T) {
	for _, scope := range []string{"none", "single"} {
		row := endpointHealthSample("custom")
		row["os"], row["arch"], row["process_scope"] = "windows", "amd64", scope
		if scope == "single" {
			row["process_visibility"], row["process_count"] = "polling_permission_limited", 1
		}
		check := func(want bool) {
			t.Helper()
			_, err := Convert("endpoint", endpointJSON(t, 1, row))
			if (err == nil) != want {
				t.Fatalf("unexpected %s/%s/%s result: %v", row["os"], scope, row["metrics_visibility"], err)
			}
		}
		check(true)
		row["metrics_visibility"] = "unavailable"
		check(false)
		row["metrics_visibility"] = "partial"
		row["cpu_total_ticks"], row["cpu_idle_ticks"] = 400, 10
		check(false)
		row["os"] = "linux"
		check(true)
		row["os"] = "windows"
		row["metrics_visibility"] = "available"
		row["disk_total_bytes"], row["disk_available_bytes"] = 4096, 3000
		row["memory_total_bytes"], row["memory_available_bytes"] = 16384, 500
		check(false)
		if scope == "single" {
			for _, profile := range []string{"standard", "advanced"} {
				row["collection_profile"] = profile
				check(true)
			}
		}
	}
}

func TestFileRecordLimitRequiresVerifiedWindowsContext(t *testing.T) {
	row := endpointSample("file_integrity_observation", record{
		"path": `C:\Training\sample.ini`, "modified_unix_ms": 1784000000000, "sha256": strings.Repeat("a", 64),
	})
	for _, size := range []int{0, 2 << 20, 2<<20 + 1, 16 << 20, 16<<20 + 1} {
		row["bytes"] = size
		raw := endpointJSON(t, 1, row)
		if err := ValidateWindowsFileRecord(json.RawMessage(raw)); (err == nil) != (size <= 2<<20) {
			t.Fatalf("Windows size %d: %v", size, err)
		}
		if _, err := Convert("endpoint", raw); (err == nil) != (size <= 16<<20) {
			t.Fatalf("generic size %d: %v", size, err)
		}
	}
	if err := ValidateWindowsFileRecord(json.RawMessage(endpointJSON(t, 1, endpointSample("connection_test", nil)))); err == nil {
		t.Fatal("accepted a non-file record")
	}
}

func TestEndpointSingleProcessScope(t *testing.T) {
	for _, os := range []string{"linux", "macos", "windows", "unknown"} {
		for count := 0; count <= 2; count++ {
			row := endpointHealthSample("custom")
			row["os"], row["process_scope"], row["process_count"] = os, "single", count
			row["process_visibility"] = "polling"
			if os == "macos" {
				row["process_visibility"] = "polling_permission_limited"
			}
			_, err := Convert("endpoint", endpointJSON(t, 1, row))
			if (err == nil) != (count <= 1 && os != "unknown") {
				t.Errorf("os=%s count=%d unexpected acceptance: %v", os, count, err)
			}
		}
	}
}

func TestEndpointProfileAndPrivacyFailuresRejectEntireBatch(t *testing.T) {
	valid := endpointJSON(t, 1, endpointSample("connection_test", nil))
	reject := func(name string, row record) {
		t.Helper()
		output, err := Convert("endpoint", valid+"\n"+endpointJSON(t, 2, row))
		if err == nil || output != "" || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "PRIVATE_MARKER") {
			t.Errorf("%s: expected atomic rejection without echoing input, got output length %d, err=%v", name, len(output), err)
		}
	}
	for _, tc := range []struct {
		profile, field string
		value          any
	}{
		{"minimal", "collection_profile", "unspecified"},
		{"minimal", "process_scope", "tree"},
		{"minimal", "process_count", 1},
		{"minimal", "metrics_visibility", "unavailable"},
		{"minimal", "network_visibility", "polling"},
		{"minimal", "security_event_visibility", "error"},
		{"minimal", "software_visibility", "polling"},
		{"minimal", "memory_available_bytes", 1},
		{"minimal", "process_error", "PRIVATE_MARKER"},
		{"standard", "process_scope", "none"},
		{"standard", "security_event_visibility", "polling"},
		{"standard", "network_visibility", "polling"},
		{"standard", "process_count", 4097},
		{"standard", "metrics_visibility", "disabled"},
		{"advanced", "collection_profile", "standard"},
		{"advanced", "cpu_idle_ticks", 11001},
		{"advanced", "memory_total_bytes", 0},
		{"advanced", "disk_available_bytes", 10485761},
		{"advanced", "metrics_visibility", "partial"},
		{"advanced", "metrics_visibility", "unavailable"},
		{"advanced", "metrics_visibility", "unknown"},
		{"advanced", "cpu_total_ticks", 1.5},
		{"advanced", "os", "macos"},
		{"custom", "software_visibility", "automatic"},
		{"custom", "metrics_visibility", "partial"},
		{"custom", "network_visibility", true},
	} {
		row := endpointHealthSample(tc.profile)
		row[tc.field] = tc.value
		reject(tc.profile+" "+tc.field, row)
	}
	for _, key := range []string{"collection_profile", "process_scope", "software_visibility", "security_event_visibility", "metrics_visibility", "cpu_total_ticks", "memory_available_bytes"} {
		row := endpointHealthSample("advanced")
		delete(row, key)
		reject("missing "+key, row)
	}
	for _, tc := range []struct {
		index int
		key   string
		value any
	}{
		{0, "name", "PRIVATE_MARKER"},
		{1, "command_line", "PRIVATE_MARKER"},
		{2, "payload", "PRIVATE_MARKER"},
		{2, "src_port", 0},
		{2, "dst_port", 65536},
		{2, "src_ip", "2001:db8::1%PRIVATE_MARKER"},
		{2, "dst_ip", "hostname.example.invalid"},
		{2, "protocol", "udp"},
		{2, "change", "listen"},
		{3, "user", "PRIVATE_MARKER"},
		{3, "password", "PRIVATE_MARKER"},
		{4, "result", "unknown"},
		{4, "service", "ftp"},
		{5, "service", "PRIVATE_MARKER.service --with-arguments"},
		{5, "change", "restart"},
		{6, "action", "allow"},
		{6, "raw", "PRIVATE_MARKER"},
		{7, "package", "PRIVATE_MARKER data"},
		{7, "version", "/PRIVATE_MARKER"},
		{7, "architecture", ""},
		{7, "description", "PRIVATE_MARKER"},
	} {
		row := endpointAdvancedRows()[tc.index]
		row[tc.key] = tc.value
		reject(fmt.Sprintf("%s %s", row["kind"], tc.key), row)
	}
}
