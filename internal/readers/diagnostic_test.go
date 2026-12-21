package readers

import (
	"strings"
	"testing"
)

// An operator must be able to fix the row without copying its values into
// logs. The key names in these diagnostics are static schema labels.
func TestMissingSourceFields(t *testing.T) {
	for _, tc := range []struct{ format, key, expected string }{
		{"sysmon", "Computer", "System.Computer"},
		{"sysmon", "Image", "EventData.Image"},
		{"sysmon", "ProcessGuid", "EventData.ProcessGuid"},
		{"wazuh", "image", "data.win.eventdata.image"},
		{"wazuh", "computer", "data.win.system.computer"},
		{"wazuh", "processGuid", "data.win.eventdata.processGuid"},
		{"zeek", "id.orig_h", "id.orig_h"},
		{"zeek", "id.resp_p", "id.resp_p"},
		{"zeek", "uid", "uid"},
		{"suricata", "signature_id", "alert.signature_id"},
		{"suricata", "dest_ip", "dest_ip"},
		{"suricata", "flow_id", "flow_id"},
		{"cloudtrail", "eventID", "eventID"},
		{"cloudtrail", "userIdentity", "userIdentity.type"},
		{"cloudtrail", "eventName", "eventName"},
		{"endpoint", "device_id", "device_id"},
	} {
		t.Run(tc.format+"_"+tc.key, func(t *testing.T) {
			first, _, _ := strings.Cut(read(t, "testdata/"+tc.format+".jsonl"), "\n")
			broken := strings.Replace(first, `"`+tc.key+`"`, `"PRIVATE_MARKER"`, 1)
			if broken == first {
				t.Fatal("fixture no longer contains expected key")
			}
			rows, err := Convert(tc.format, first+"\n"+broken+"\n")
			if err == nil || rows != "" || !strings.Contains(err.Error(), tc.format+" line 2:") || !strings.Contains(err.Error(), tc.expected) || strings.Contains(err.Error(), "PRIVATE_MARKER") {
				t.Fatalf("missing field %s should be located without exposing data or returning partial records: %v", tc.expected, err)
			}
		})
	}
}
