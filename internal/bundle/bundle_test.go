package bundle

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

func sample(t *testing.T) Case {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	c := Case{A: read("rule-a.yml"), B: read("rule-b.yml"), Positive: []string{"e06"}, Negative: []string{"e03", "e04"}}
	cfg := ingest.Settings{Workspace: "private-workspace", Source: "private-source", Host: "private-host", User: "private-user", Product: "windows"}
	out, err := ingest.Read(strings.NewReader(read("events.jsonl")), cfg, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		c.Events = append(c.Events, e)
		return "accepted", nil
	})
	if err != nil || out.Accepted != 8 {
		t.Fatalf("fixture %v %v", out, err)
	}
	return c
}

func exported(t *testing.T, c Case) []byte {
	t.Helper()
	b, err := Export(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTripAndRedaction(t *testing.T) {
	c := sample(t)
	c.B += "# private-rule-comment\n"
	c.Events[1].Attrs["secret"] = "private-secret"
	c.Events[1].Attrs["Image"] = `C:\Users\private-name\Scheduler.exe`
	c.Events[1].Locator = "private-locator"
	c.Events[1].Hash = "private-hash"
	c.Events[4].Proc = "private-proc"
	c.Events[6].Proc = "private-proc"
	c.Events[7].Proc = "private-proc"
	data := exported(t, c)
	for _, bad := range []string{"private-", "summary.csv", "reports.example.invalid", "Demo team", "Lab", "line:"} {
		if bytes.Contains(data, []byte(bad)) {
			t.Errorf("leaked %q", bad)
		}
	}
	if c.Events[1].Attrs["secret"] != "private-secret" {
		t.Fatal("input mutated")
	}
	got, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Events) != 8 || !slices.Equal(got.Positive, c.Positive) || !slices.Equal(got.Negative, c.Negative) {
		t.Fatalf("unexpected case %+v", got)
	}
	if got.Events[4].Parent != got.Events[5].Proc || got.Events[4].Proc != got.Events[6].Proc || got.Events[6].Proc != got.Events[7].Proc || got.Events[4].Proc == "" {
		t.Fatal("lost late parent, file or query join")
	}
	for _, tc := range []struct {
		rule    string
		matches []string
	}{{got.A, []string{"e03", "e04", "e06"}}, {got.B, []string{"e06"}}} {
		r, err := detect.Parse(tc.rule)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range got.Events {
			if r.Eval(e).Match {
				ids = append(ids, e.ID)
			}
		}
		if !slices.Equal(ids, tc.matches) {
			t.Fatalf("matches %v want %v", ids, tc.matches)
		}
	}
	if !bytes.Equal(data, exported(t, got)) {
		t.Fatal("repeat export should be stable")
	}
}

func TestRemapsLabels(t *testing.T) {
	c := sample(t)
	c.Events[4].ID = "private-export"
	c.Positive[0] = c.Events[4].ID
	c.Events[2].ID = "private-routine"
	c.Negative[0] = c.Events[2].ID
	data := exported(t, c)
	got, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Positive[0] != got.Events[4].ID || got.Negative[0] != got.Events[2].ID || bytes.Contains(data, []byte("private-")) {
		t.Fatal("broken label remapping")
	}
}

func TestPortableRejectsExtendedSigmaOnExportAndOpen(t *testing.T) {
	c := sample(t)
	data := exported(t, c)
	for _, tc := range []struct{ name, before, after, cause string }{
		{"contains", "Image|endswith", "Image|contains", "scalar equality or endswith"},
		{"startswith", "Image|endswith", "Image|startswith", "scalar equality or endswith"},
		{"list", `'\LedgerExport.exe'`, `['\LedgerExport.exe']`, "scalar equality or endswith"},
		{"techniques", "logsource:", "tags: [attack.t1059.001]\nlogsource:", "ATT&CK tags"},
		{"category", "process_creation", "network_connection", "category process_creation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			change := func(rule string) string {
				s := strings.Replace(rule, tc.before, tc.after, 1)
				if _, err := detect.Parse(s); s == rule || err != nil {
					t.Fatalf("expected a supported local extension: %v", err)
				}
				return s
			}
			for _, revisionA := range []bool{true, false} {
				local := c
				var env envelope
				if err := json.Unmarshal(data, &env); err != nil {
					t.Fatal(err)
				}
				if revisionA {
					local.A, env.Case.A = change(local.A), change(env.Case.A)
				} else {
					local.B, env.Case.B = change(local.B), change(env.Case.B)
				}
				if out, err := Export(local); out != nil || err == nil || !strings.Contains(err.Error(), tc.cause) {
					t.Fatalf("expected export to reject extended rule, got %v", err)
				}
				var err error
				if env.Manifest, err = seal(env.Case, currentVersion); err != nil {
					t.Fatal(err)
				}
				modified, err := json.Marshal(env)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := Open(modified); len(got.Events) != 0 || err == nil || !strings.Contains(err.Error(), tc.cause) {
					t.Fatalf("expected resealed import to reject extended rule, got %v", err)
				}
			}
		})
	}
}

func TestPortableScalarEquality(t *testing.T) {
	c := sample(t)
	for _, i := range []int{2, 3, 4} {
		c.Events[i].Attrs["Image"] = "LedgerExport.exe"
	}
	for _, rule := range []*string{&c.A, &c.B} {
		*rule = strings.Replace(*rule, `Image|endswith: '\LedgerExport.exe'`, `Image: 'LedgerExport.exe'`, 1)
	}
	got, err := Open(exported(t, c))
	if err != nil || !strings.Contains(got.A, "Image: 'LedgerExport.exe'") ||
		!strings.Contains(got.B, "ParentImage|endswith:") || !slices.Equal(got.Positive, c.Positive) {
		t.Fatalf("scalar equality or suffix was lost: %v", err)
	}
}

func TestBadCase(t *testing.T) {
	for name, edit := range map[string]func(*Case){
		"empty":             func(c *Case) { c.Events = nil },
		"duplicate":         func(c *Case) { c.Events[0].ID = c.Events[1].ID },
		"cross workspace":   func(c *Case) { c.Events[0].Workspace = "other" },
		"cross user":        func(c *Case) { c.Events[0].User = "other" },
		"cross source":      func(c *Case) { c.Events[0].Source = "other" },
		"cross host":        func(c *Case) { c.Events[0].Host = "other" },
		"time":              func(c *Case) { c.Events[0].TS = "2026-03-10T09:05:00Z" },
		"bad time":          func(c *Case) { c.Events[0].TS = "2026" },
		"duplicate labels":  func(c *Case) { c.Negative = append(c.Negative, "e03") },
		"wrong label":       func(c *Case) { c.Positive[0] = "e01" },
		"missing label":     func(c *Case) { c.Negative[0] = "other" },
		"unsupported field": func(c *Case) { c.B = strings.Replace(c.B, "ParentImage", "Password", 1) },
		"rule paths":        func(c *Case) { c.B = strings.Replace(c.B, `\SheetViewer.exe`, `C:\Lab\SheetViewer.exe`, 1) },
		"match change": func(c *Case) {
			c.Events[4].Attrs["Image"] = `a@b\private@name.exe`
			c.B = strings.Replace(c.B, `\LedgerExport.exe`, `name.exe`, 1)
		},
		"syntax": func(c *Case) { c.B = "malformed" },
	} {
		t.Run(name, func(t *testing.T) {
			c := sample(t)
			edit(&c)
			if data, err := Export(c); err == nil || data != nil {
				t.Fatal("accepted invalid case")
			}
			if data, err := ExportForRC3(c); err == nil || data != nil {
				t.Fatal("RC3 copy accepted invalid case")
			}
		})
	}
}

func TestCorruptOrPartial(t *testing.T) {
	data := exported(t, sample(t))
	replace := func(before, after string) []byte { return bytes.Replace(data, []byte(before), []byte(after), 1) }
	for name, raw := range map[string][]byte{
		"digest":        replace(`"events_sha256":"`, `"events_sha256":"0`),
		"version":       replace(`"version":2`, `"version":3`),
		"missing":       replace(`"schema":1,`, ""),
		"payload":       replace("LedgerExport.exe", "Other.exe"),
		"truncated":     data[:len(data)-1],
		"duplicate key": replace(`"schema":1`, `"schema":1,"schema":1`),
		"unknown":       replace(`"schema":1`, `"schema":1,"path":"../../untrusted"`),
		"too many":      []byte(`{"case":{"events":[` + strings.Repeat("{},", maxEvents) + `{}]}}`),
		"oversized":     make([]byte, MaxBytes+1),
		"empty":         nil,
		"archive":       []byte("PK\x03\x04"),
	} {
		t.Run(name, func(t *testing.T) {
			if c, err := Open(raw); err == nil || len(c.Events) > 0 {
				t.Fatal("accepted invalid bundle")
			}
		})
	}
}

func TestResealedUntrustedValues(t *testing.T) {
	data := exported(t, sample(t))
	for _, edit := range []func(*payload){
		func(p *payload) { p.Events[0].Attrs["path"] = "../../private" },
		func(p *payload) { p.Events[0].ID = "../event" },
		func(p *payload) { p.B += "# extra text" },
		func(p *payload) { p.Negative[0] = "e06" },
		func(p *payload) { p.Events[0].Proc = "other-device" },
	} {
		var e envelope
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		edit(&e.Case)
		var err error
		if e.Manifest, err = seal(e.Case, currentVersion); err != nil {
			t.Fatal(err)
		}
		changed, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Open(changed); err == nil {
			t.Fatal("a recomputed digest bypassed policy")
		}
	}
}

func TestLegacyReplayLimits(t *testing.T) {
	c := sample(t)
	c.Events[1].ID = "private-source-id"
	legacy, err := encodeCase(c, 1)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := Open(legacy)
	if err != nil || opened.Events[1].ID != "event-00002" {
		t.Fatalf("cannot open unambiguous v1 case: %v", err)
	}
	current := exported(t, opened)
	if !bytes.Contains(current, []byte(`"version":2`)) {
		t.Fatal("re-export must use v2")
	}
	for _, changed := range [][]byte{
		bytes.Replace(legacy, []byte(`"version":1`), []byte(`"version":2`), 1),
		bytes.Replace(current, []byte(`"version":2`), []byte(`"version":1`), 1),
	} {
		if _, err := Open(changed); err == nil {
			t.Fatal("version-only edit accepted")
		}
	}
	for name, change := range map[string]func([]row){
		"lost exit":   func(rows []row) { rows[0].Kind = "other" },
		"lost device": func(rows []row) { rows[0].Product = "other" },
		"lost order":  func(rows []row) { rows[1].TS = rows[2].TS },
	} {
		t.Run(name, func(t *testing.T) {
			var doc envelope
			if err := json.Unmarshal(legacy, &doc); err != nil {
				t.Fatal(err)
			}
			change(doc.Case.Events)
			m, err := seal(doc.Case, 1)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(envelope{m, doc.Case})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := Open(raw); len(got.Events) != 0 || err == nil || !strings.Contains(err.Error(), "Re-export from the original workspace") {
				t.Fatalf("expected actionable refusal for ambiguous legacy data, got %v", err)
			}
		})
	}
}

func TestOriginalMappingRoundTrip(t *testing.T) {
	// These SHA-256 values cover the entire canonical byte strings from the
	// pre-status-class writer. Keep the old process and application formats
	// readable without making the new gateway filter valid on that mapping.
	v1 := sample(t)
	v1.Events[1].ID = "private-source-id"
	for _, tc := range []struct {
		name    string
		input   Case
		version int
		sum     string
	}{
		{"v1 process", v1, 1, "732756ee7d2ef0098032dd00d3191b136043726da5dea09a619dc1c77b0b910e"},
		{"v2 process", sample(t), 2, "d34a7a3925763c0e04d19abdace604ab077c0151d3aef9b4edcb00b8f28c4bd5"},
		{"v2 application", serviceFixture(), 2, "13fb6560b2d8e49f32cc4d5c46007354287d76356fb4a90a0b9ab18b56c208a4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var legacy []byte
			var err error
			if tc.version == 1 {
				legacy, err = encodeMapped(tc.input, 1, originalMapping)
			} else {
				legacy, err = ExportForRC3(tc.input)
			}
			if err != nil {
				t.Fatal(err)
			}
			if digest(legacy) != tc.sum {
				t.Fatal("legacy fixture drift")
			}
			c, err := Open(legacy)
			if err != nil || digest(legacy) != tc.sum {
				t.Fatal("legacy case did not reopen without modification")
			}
			current := exported(t, c)
			if !bytes.Contains(current, []byte(`"mapping":"event-attrs/2"`)) || !bytes.Contains(current, []byte(`"version":2`)) {
				t.Fatal("new exports must use the current format and mapping")
			}
			if tc.version == 2 {
				want := bytes.Replace(legacy, []byte(`"mapping":"event-attrs/1"`), []byte(`"mapping":"event-attrs/2"`), 1)
				if !bytes.Equal(current, want) || !bytes.Equal(exported(t, tc.input), want) {
					t.Fatal("re-export changed more than the v2 manifest mapping")
				}
				if again, err := ExportForRC3(c); err != nil || !bytes.Equal(again, legacy) {
					t.Fatal("RC3 copy changed on re-export")
				}
			}
			for _, invalid := range [][]byte{
				bytes.Replace(legacy, []byte("event-attrs/1"), []byte("event-attrs/9"), 1),
				bytes.Replace(legacy, []byte("sigma-lite/1"), []byte("sigma-lite/9"), 1),
				bytes.Replace(legacy, []byte(`"case_sha256":"`), []byte(`"case_sha256":"0`), 1),
				bytes.Replace(legacy, []byte(`"mapping":`), []byte(`"mapping":"event-attrs/1","mapping":`), 1),
			} {
				if _, err = Open(invalid); err == nil {
					t.Fatal("invalid historical manifest accepted")
				}
			}
		})
	}
}

func TestRC3CopyRefusesGateway(t *testing.T) {
	c := gatewayFixture()
	gateway := exported(t, c)
	if data, err := ExportForRC3(c); data != nil || err == nil || !strings.Contains(err.Error(), "event-attrs/2") {
		t.Fatal("expected a mapping error without a partial RC3 copy")
	}
	if !bytes.Equal(gateway, exported(t, c)) {
		t.Fatal("failed RC3 copy changed the default export")
	}
	old := bytes.Replace(gateway, []byte("event-attrs/2"), []byte("event-attrs/1"), 1)
	if _, err := Open(old); err == nil {
		t.Fatal("status class accepted under a mapping that predates it")
	}
}

func TestPortableUnknownKindRefused(t *testing.T) {
	c := sample(t)
	c.Events[0].Kind = "private-kind"
	if raw, err := Export(c); raw != nil || err == nil || strings.Contains(err.Error(), "private-kind") {
		t.Fatalf("unsupported kind must fail without exposing its value: %v", err)
	}
}
