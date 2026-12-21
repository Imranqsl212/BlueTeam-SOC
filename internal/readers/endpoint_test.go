package readers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

const endpointTestDevice = "0123456789abcdef0123456789abcdef"

func TestEndpointProcessFixtureConvertsThroughIngest(t *testing.T) {
	events := through(t, "endpoint", "endpoint.jsonl")
	if len(events) != 1 {
		t.Fatalf("events=%d", len(events))
	}
	event := events[0]
	if event.ID != endpointTestDevice+":42" || event.TS != "2026-03-10T09:00:40.123Z" ||
		event.Observed != event.TS || event.Host != "lab-mac-01" || event.Product != "bluesoc-endpoint" ||
		event.Kind != "process_start" || event.Proc != endpointTestDevice+":804:1773133200123456" ||
		event.Parent != endpointTestDevice+":700:1773133100000000" {
		t.Fatalf("wrong endpoint event: %+v", event)
	}
	for key, want := range map[string]any{
		"schema": json.Number("1"), "sequence": json.Number("42"),
		"observed_unix_ms": json.Number("1773133240123"), "device_id": endpointTestDevice,
		"host_alias": "lab-mac-01", "pid": json.Number("804"), "ppid": json.Number("700"),
		"process_start_marker": json.Number("1773133200123456"), "process_start_clock": "unix_us", "name": "LedgerExport",
	} {
		if event.Attrs[key] != want {
			t.Errorf("attribute %s=%v, want %v", key, event.Attrs[key], want)
		}
	}
	for _, key := range []string{"workspace", "source", "proc", "parent"} {
		if _, present := event.Attrs[key]; present {
			t.Errorf("promoted or server-owned field %s remained in attributes", key)
		}
	}
}

func TestEndpointSupportsEverySchema1Kind(t *testing.T) {
	common := func(sequence int, kind string) string {
		return fmt.Sprintf(`"sequence":%d,"schema":1,"kind":%q,"observed_unix_ms":1773133240123,"device_id":%q,"host_alias":"station-1"`, sequence, kind, endpointTestDevice)
	}
	proc := endpointTestDevice + ":17:9001"
	parent := endpointTestDevice + ":3:8001"
	rows := []string{
		"{" + common(1, "endpoint_registration") + `,"os":"macos","arch":"aarch64","collector_version":"0.1.0"}`,
		"{" + common(2, "endpoint_health") + `,"os":"macos","arch":"aarch64","collector_version":"0.1.0","logical_cpus":8,"collector_uptime_ms":9000,"collector_cpu_user_ms":21,"collector_cpu_system_ms":7,"collector_max_rss_bytes":1048576,"collector_resource_visibility":"available","process_visibility":"polling_permission_limited","process_count":42,"process_error":null,"network_visibility":"unsupported","security_event_visibility":"unsupported"}`,
		"{" + common(3, "process_observed") + fmt.Sprintf(`,"proc":%q,"parent":%q,"pid":17,"ppid":3,"process_start_marker":9001,"process_start_clock":"boot_ticks","name":"worker"}`, proc, parent),
		"{" + common(4, "process_start") + fmt.Sprintf(`,"proc":%q,"parent":"","pid":17,"ppid":3,"process_start_marker":9001,"process_start_clock":"boot_ticks","name":"worker"}`, proc),
		"{" + common(5, "process_exit") + fmt.Sprintf(`,"proc":%q,"parent":%q,"pid":17,"ppid":3,"process_start_marker":9001,"process_start_clock":"boot_ticks","name":"worker"}`, proc, parent),
		"{" + common(6, "file_integrity_observation") + `,"path":"/tmp/controlled-fixture","bytes":5,"modified_unix_ms":1773133240000,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`,
		"{" + common(7, "file_integrity_change") + `,"path":"/tmp/controlled-fixture","bytes":6,"modified_unix_ms":1773133240123,"sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`,
		"{" + common(8, "file_integrity_error") + `,"path":"/tmp/controlled-fixture","error":"controlled target unavailable"}`,
	}
	normalized, err := Convert("endpoint", strings.Join(rows, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	summary, err := ingest.Read(strings.NewReader(normalized), ingest.Settings{Workspace: "endpoint-kinds", Source: "local-spool"}, time.Unix(0, 0), func(event model.Event, _ []byte) (string, error) {
		events = append(events, event)
		return "accepted", nil
	})
	if err != nil || summary.Accepted != len(rows) || summary.Invalid != 0 {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	wantKinds := []string{"endpoint_registration", "endpoint_health", "process_observed", "process_start", "process_exit", "file_integrity_observation", "file_integrity_change", "file_integrity_error"}
	gotKinds := make([]string, len(events))
	for i, event := range events {
		gotKinds[i] = event.Kind
		if event.ID != fmt.Sprintf("%s:%d", endpointTestDevice, i+1) || event.Product != "bluesoc-endpoint" || event.Host != "station-1" {
			t.Fatalf("event %d lost canonical identity: %+v", i, event)
		}
		if i < 2 || i > 4 {
			if event.Proc != "" || event.Parent != "" {
				t.Fatalf("non-process kind derived process identity: %+v", event)
			}
		}
	}
	if !slices.Equal(gotKinds, wantKinds) || events[3].Parent != "" {
		t.Fatalf("kinds=%v or explicit empty parent changed", gotKinds)
	}
}

func TestEndpointRejectsNoncanonicalAndClientOwnedFieldsAtomically(t *testing.T) {
	valid := strings.TrimSpace(read(t, "testdata/endpoint.jsonl"))
	deviceField := `"device_id":"` + endpointTestDevice + `"`
	tests := []struct {
		name string
		data string
	}{
		{"duplicate key", strings.Replace(valid, `"sequence":42`, `"sequence":42,"sequence":43`, 1)},
		{"case ambiguous key", strings.Replace(valid, `"sequence":42`, `"Sequence":42`, 1)},
		{"schema string", strings.Replace(valid, `"schema":1`, `"schema":"1"`, 1)},
		{"schema version", strings.Replace(valid, `"schema":1`, `"schema":2`, 1)},
		{"zero sequence", strings.Replace(valid, `"sequence":42`, `"sequence":0`, 1)},
		{"fraction sequence", strings.Replace(valid, `"sequence":42`, `"sequence":42.0`, 1)},
		{"exponent sequence", strings.Replace(valid, `"sequence":42`, `"sequence":4.2e1`, 1)},
		{"overflow sequence", strings.Replace(valid, `"sequence":42`, `"sequence":18446744073709551616`, 1)},
		{"fraction time", strings.Replace(valid, `1773133240123`, `1773133240123.0`, 1)},
		{"exponent time", strings.Replace(valid, `1773133240123`, `1.773133240123e12`, 1)},
		{"negative time", strings.Replace(valid, `1773133240123`, `-1`, 1)},
		{"future time", strings.Replace(valid, `1773133240123`, `253402300800000`, 1)},
		{"uppercase device", strings.Replace(valid, deviceField, `"device_id":"A123456789abcdef0123456789abcdef"`, 1)},
		{"legacy unregistered", strings.Replace(valid, deviceField, `"device_id":"unregistered"`, 1)},
		{"bad alias", strings.Replace(valid, `"host_alias":"lab-mac-01"`, `"host_alias":"-lab"`, 1)},
		{"workspace claim", strings.Replace(valid, `"schema":1`, `"schema":1,"workspace":"client"`, 1)},
		{"source claim", strings.Replace(valid, `"schema":1`, `"schema":1,"source":"client"`, 1)},
		{"unsupported kind", strings.Replace(valid, `"process_start"`, `"credential_dump"`, 1)},
		{"missing explicit parent", strings.Replace(valid, `"parent":`, `"parent_missing":`, 1)},
		{"derived proc mismatch", strings.Replace(valid, endpointTestDevice+`:804:1773133200123456`, endpointTestDevice+`:805:1773133200123456`, 1)},
		{"parent ppid mismatch", strings.Replace(valid, endpointTestDevice+`:700:1773133100000000`, endpointTestDevice+`:701:1773133100000000`, 1)},
		{"pid string", strings.Replace(valid, `"pid":804`, `"pid":"804"`, 1)},
		{"unsupported clock", strings.Replace(valid, `"unix_us"`, `"wall_clock"`, 1)},
		{"control character in process name", strings.Replace(valid, `"name":"LedgerExport"`, `"name":"Ledger\u0001Export"`, 1)},
		{"unknown field", strings.Replace(valid, `"name":"LedgerExport"`, `"name":"LedgerExport","command_line":"private"`, 1)},
		{"partial JSON", strings.TrimSuffix(valid, "}")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.data == valid {
				t.Fatal("invalid test setup")
			}
			if output, err := Convert("endpoint", test.data); err == nil || output != "" {
				t.Fatalf("malformed record produced output or no error: output=%q err=%v", output, err)
			}
		})
	}
	badSecond := valid + "\n" + strings.Replace(valid, `"schema":1`, `"schema":2`, 1)
	if output, err := Convert("endpoint", badSecond); err == nil || output != "" || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("bad second row was not rejected atomically: output=%q err=%v", output, err)
	}
	visibleReplacement := strings.Replace(valid, `"name":"LedgerExport"`, `"name":"Ledger�Export"`, 1)
	if output, err := Convert("endpoint", visibleReplacement); err != nil || output == "" {
		t.Fatalf("visible collector replacement was rejected: output=%q err=%v", output, err)
	}
}

func TestEndpointConvertThenIngestDeduplicatesAndRetainsConflictWinner(t *testing.T) {
	fixture := strings.TrimSpace(read(t, "testdata/endpoint.jsonl"))
	normalized, err := Convert("endpoint", fixture)
	if err != nil {
		t.Fatal(err)
	}
	stored := map[string][]byte{}
	put := func(event model.Event, raw []byte) (string, error) {
		previous, exists := stored[event.ID]
		if !exists {
			stored[event.ID] = bytes.Clone(raw)
			return "accepted", nil
		}
		if bytes.Equal(previous, raw) {
			return "duplicate", nil
		}
		return "conflict", nil
	}
	settings := ingest.Settings{Workspace: "endpoint-import", Source: "registered-device"}
	first, err := ingest.Read(strings.NewReader(normalized), settings, time.Unix(0, 0), put)
	if err != nil || first.Accepted != 1 {
		t.Fatalf("first import=%+v err=%v", first, err)
	}
	winner := bytes.Clone(stored[endpointTestDevice+":42"])
	duplicate, err := ingest.Read(strings.NewReader(normalized), settings, time.Unix(0, 0), put)
	if err != nil || duplicate.Duplicates != 1 || duplicate.Accepted != 0 {
		t.Fatalf("duplicate import=%+v err=%v", duplicate, err)
	}
	changedFixture := strings.Replace(fixture, `"name":"LedgerExport"`, `"name":"LedgerExport-v2"`, 1)
	changed, err := Convert("endpoint", changedFixture)
	if err != nil || changed == normalized {
		t.Fatalf("conflict fixture conversion err=%v", err)
	}
	conflict, err := ingest.Read(strings.NewReader(changed), settings, time.Unix(0, 0), put)
	if err != nil || conflict.Conflicts != 1 || conflict.Accepted != 0 || len(conflict.Issues) != 1 {
		t.Fatalf("conflict import=%+v err=%v", conflict, err)
	}
	if !bytes.Equal(stored[endpointTestDevice+":42"], winner) {
		t.Fatal("conflicting replay replaced the first accepted evidence")
	}
}
