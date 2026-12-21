package readers

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func through(t *testing.T, format, name string) []model.Event {
	t.Helper()
	data := read(t, "testdata/"+name)
	normalized, err := Convert(format, data)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := Convert(format, data)
	if err != nil || retry != normalized {
		t.Fatal("unstable retry")
	}
	var events []model.Event
	scope := ingest.Settings{Workspace: "offline", Source: "fixture", User: "default"}
	sum, err := ingest.Read(strings.NewReader(normalized), scope, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		events = append(events, e)
		return "accepted", nil
	})
	rows := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if err != nil || sum.Accepted != len(rows) || sum.Invalid != 0 {
		t.Fatalf("import %v: %v", sum, err)
	}
	for i, e := range events {
		if e.Attrs["original"] != rows[i] || e.Attrs["original_sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(rows[i]))) || e.Attrs["reader"] != format+"/1" {
			t.Fatal("original line or provenance changed")
		}
		if e.Source != "fixture" || e.Workspace != "offline" {
			t.Fatal("source scope was not preserved")
		}
	}
	return events
}

func TestSysmonAndWazuh(t *testing.T) {
	r, err := detect.Parse(read(t, "../../testdata/third-export/rule-b.yml"))
	if err != nil {
		t.Fatal(err)
	}
	sys := through(t, "sysmon", "sysmon.jsonl")
	if sys[1].Parent != sys[0].Proc || sys[1].Parent == "" || sys[1].ID == sys[0].ID || r.Eval(sys[0]).Match || !r.Eval(sys[1]).Match {
		t.Fatalf("wrong Sysmon records %+v", sys)
	}
	v := investigate.Snapshot(sys, nil, "")
	if len(v.Edges) != 1 || v.Edges[0].EventID != sys[1].ID || v.Events[0].TS != "2026-03-10T09:00:30.0012345Z" {
		t.Fatal("process join or timestamp missing")
	}
	w := through(t, "wazuh", "wazuh.jsonl")[0]
	if w.TS != "2026-03-10T09:00:40.1234567Z" || w.Observed != "2026-03-10T09:00:42.3Z" || w.Host != "LAB-WIN-02" || w.ID != "1773133242.470" || !r.Eval(w).Match {
		t.Fatalf("bad Wazuh mapping %+v", w)
	}
	groups := investigate.Group([]model.Event{w}, []model.Alert{{EventID: w.ID, RuleID: r.ID, Revision: "B"}})
	if len(groups) != 1 || groups[0].Host != w.Host || len(groups[0].EventIDs) != 1 {
		t.Fatal("Wazuh alert did not create an incident")
	}
}

func TestAuth(t *testing.T) {
	ev := through(t, "auth", "auth.log")
	a, b := ev[0], ev[1]
	if a.Kind != "login" || a.Product != "linux" || a.TS != "2026-03-10T09:00:01.1Z" || a.User != "guest" || a.Host != "trainer" || a.Attrs["result"] != "failure" || a.Attrs["invalid_user"] != true || a.Attrs["src_port"] != json.Number("52040") {
		t.Fatalf("wrong login data %+v", a)
	}
	if b.Proc != "" || b.Attrs["src_ip"] != "2001:db8::4" || b.Attrs["result"] != "success" || b.ID == a.ID {
		t.Fatalf("bad second row %+v", b)
	}
	if got := investigate.Snapshot(ev, nil, "2026-03-10T09:00:01.1Z"); len(got.Events) != 1 || got.Events[0].ID != a.ID || len(got.Edges) != 0 {
		t.Fatal("authentication timeline mismatch")
	}
}

func TestMalformed(t *testing.T) {
	s := read(t, "testdata/sysmon.jsonl")
	w := read(t, "testdata/wazuh.jsonl")
	a := read(t, "testdata/auth.log")
	for _, tc := range []struct{ format, data string }{
		{"unknown", s}, {"wazuh", ""}, {"sysmon", "{}"}, {"sysmon", s + "{incomplete"},
		{"sysmon", strings.Replace(s, `"EventID":1`, `"EventID":3`, 1)},
		{"sysmon", strings.Replace(s, `"Image":`, `"image":"alt","Image":`, 1)},
		{"sysmon", strings.Replace(s, "Microsoft-Windows-Sysmon", "other-provider", 1)},
		{"sysmon", strings.Replace(s, "ProcessGuid", "ProcessIDOnly", 1)},
		{"sysmon", strings.Replace(s, "A1111111-1111", "not-a-guid", 1)},
		{"sysmon", strings.Replace(s, ".0012345Z", ".0012345678Z", 1)},
		{"wazuh", strings.Replace(w, "eventdata", "missing", 1)},
		{"wazuh", strings.Replace(w, "+0200", "+2500", 1)},
		{"wazuh", strings.Replace(w, "1773133242.470", "../unexpected", 1)},
		{"wazuh", strings.Replace(w, "systemTime", "noTime", 1)},
		{"auth", strings.Replace(a, "port 52040", "port 99999", 1)},
		{"auth", strings.Replace(a, "192.0.2.41", "invalid", 1)},
		{"auth", strings.Replace(a, "2026-03-10T10:00:01.100+01:00", "Mar 10 10:00:01", 1)},
		{"auth", strings.Replace(a, "Failed", "Accepted", 1)},
		{"auth", a + "invalid line"},
		{"auth", strings.Repeat("x", ingest.MaxRowBytes+1)},
		{"auth", a + "\xff"},
	} {
		if out, err := Convert(tc.format, tc.data); err == nil || out != "" {
			t.Errorf("%s: malformed %.70q produced partial output or no error", tc.format, tc.data)
		}
	}
	if _, err := Convert("auth", a+"private-message"); err == nil || !strings.Contains(err.Error(), "line 3") || strings.Contains(err.Error(), "private-message") {
		t.Fatal("diagnostics must locate the error without echoing input")
	}
}
