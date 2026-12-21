package readers

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/investigate"
)

func TestManifests(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range Manifests() {
		if m.ID == "" || seen[m.ID] || m.Version != 1 || !slices.Equal(m.Permissions, []Permission{ReadInput}) ||
			!fs.ValidPath(m.Sample) || !strings.HasPrefix(m.Sample, "testdata/") {
			t.Fatalf("invalid manifest %+v", m)
		}
		seen[m.ID] = true
		t.Run(m.ID, func(t *testing.T) {
			rows := through(t, m.ID, strings.TrimPrefix(m.Sample, "testdata/"))
			ids := map[string]bool{}
			for _, e := range rows {
				if e.ID == "" || ids[e.ID] || e.Host == "" || e.Kind == "" || e.Product == "" || !validTime(e.TS) {
					t.Fatalf("invalid row %s", e.ID)
				}
				ids[e.ID] = true
			}
			if len(rows) == 0 || len(investigate.Snapshot(rows, nil, "").Events) != len(rows) {
				t.Fatal("missing timeline records")
			}
			if out, err := Convert(m.ID, read(t, m.Sample)+"\ninvalid"); err == nil || out != "" {
				t.Fatal("malformed file produced partial output")
			}
		})
	}
	for _, id := range []string{"sysmon", "wazuh", "auth", "zeek", "suricata", "cloudtrail", "endpoint"} {
		if !seen[id] {
			t.Errorf("missing %s", id)
		}
	}
	Manifests()[0].Permissions[0] = "changed"
	if Manifests()[0].Permissions[0] != ReadInput {
		t.Fatal("manifest registry mutated through caller copy")
	}
}

func TestNetworkAndCloud(t *testing.T) {
	z := through(t, "zeek", "zeek.jsonl")
	if z[0].TS != "2026-03-10T09:00:40.123456789Z" || z[0].Kind != "network_connection" || z[0].ID != "CTestOne" || z[0].Attrs["orig_bytes"] != json.Number("0") || z[0].Attrs["resp_bytes"] != nil || z[0].Host != "lab-north" || z[1].Attrs["dst_ip"] != "2001:db8::53" {
		t.Fatal("bad Zeek mapping", z)
	}
	s := through(t, "suricata", "suricata.jsonl")
	if s[0].TS != "2026-03-10T09:00:40.123456Z" || s[0].Kind != "network_alert" || s[0].ID == s[1].ID || s[0].Attrs["flow_id"] != "9007199254740993" || s[0].Attrs["signature_id"] != json.Number("990001") || s[1].Attrs["severity"] != json.Number("2") {
		t.Fatal("bad EVE mapping", s)
	}
	c := through(t, "cloudtrail", "cloudtrail.jsonl")
	if c[0].Kind != "cloud_management" || c[0].ID != "57f34f78-7119-48ea-8031-f9dc62102d21" || c[0].Attrs["read_only"] != true || c[0].User != "demo-auditor" || c[1].User != "synthetic-reviewer" || c[1].Attrs["error_code"] != "AccessDenied" {
		t.Fatal("bad CloudTrail mapping", c)
	}
	for _, e := range slices.Concat(z, s, c) {
		if e.Proc != "" || e.Parent != "" {
			t.Fatal("these profiles cannot establish process identity")
		}
	}
}

func TestAmbiguousProfiles(t *testing.T) {
	for _, test := range [][3]string{
		{"zeek", "1773133240.123456789", "1773133240.1234567890"},
		{"zeek", "1773133240.123456789", "1e9"},
		{"zeek", "192.0.2.90", "999.1.1.1"},
		{"zeek", "CTestOne", "../file"},
		{"zeek", "tcp", "icmp"},
		{"zeek", "49300", "65536"},
		{"suricata", `"alert",`, `"flow",`},
		{"suricata", "+0200", "+2900"},
		{"suricata", "9007199254740993", "-1"},
		{"suricata", "signature_id", "unknown_field"},
		{"suricata", `"dest_port":443`, `"dest_port":443,"Dest_Port":123`},
		{"cloudtrail", "Management", "Data"},
		{"cloudtrail", `"managementEvent":true`, `"managementEvent":false`},
		{"cloudtrail", "57F34F78", "bad"},
		{"cloudtrail", "eventTime", "other"},
		{"cloudtrail", "userIdentity", "other"},
	} {
		src := read(t, "testdata/"+test[0]+".jsonl")
		changed := strings.Replace(src, test[1], test[2], 1)
		if changed == src {
			t.Fatal("invalid test setup", test)
		}
		if out, err := Convert(test[0], changed); err == nil || out != "" {
			t.Errorf("accepted %v", test)
		}
	}
	if _, err := Convert("cloudtrail", `{"Records":[]}`); err == nil {
		t.Fatal("unsupported wrapper accepted")
	}
}
