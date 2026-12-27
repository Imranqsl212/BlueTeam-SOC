package serviceinput_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

func binding(format string) serviceinput.Binding {
	return serviceinput.Binding{
		Workspace: "svc-demo", Service: "shop", Environment: "production",
		Format: format, Source: format + "-one", Host: "edge-one",
		TrustedRequestID: format == "nginx" || format == "app", Routes: []string{"/", "/api/login", "/api/orders"},
	}
}

func cleaned(t testing.TB, b serviceinput.Binding, line string) []byte {
	t.Helper()
	out, err := serviceinput.Normalize(b, []byte(line))
	if err != nil {
		t.Fatalf("normalize %s: %v", b.Format, err)
	}
	return out
}

func event(t testing.TB, b serviceinput.Binding, line string) model.Event {
	t.Helper()
	data := cleaned(t, b, line)
	var got model.Event
	now := time.Date(2026, 4, 1, 0, 0, 0, 123, time.UTC)
	sum, err := ingest.Read(bytes.NewReader(data), ingest.Settings{Workspace: b.Workspace, Source: serviceid.Source}, now,
		func(e model.Event, raw []byte) (string, error) {
			got = e
			if !bytes.Equal(raw, data) {
				t.Fatal("event raw bytes must equal the cleaned record")
			}
			return "accepted", nil
		})
	if err != nil || sum.Accepted != 1 || sum.Invalid != 0 {
		t.Fatalf("ingest: %+v %v", sum, err)
	}
	if got.Host != b.Service || got.Workspace != b.Workspace || got.Source != serviceid.Source ||
		got.Product != serviceinput.Product || got.Attrs["service"] != b.Service || got.Attrs["environment"] != b.Environment ||
		got.Attrs["resource"] != b.Host || got.Attrs["source_id"] != b.Source || got.Attrs["reader"] != b.Format+"/1" ||
		!serviceid.Belongs(got.ID, serviceid.Prefix(b.Workspace, b.Service, b.Environment)) ||
		got.Ingested != now.Format(time.RFC3339Nano) || got.Observed != got.Ingested || got.Schema != 1 {
		t.Fatalf("wrong scope or provenance: %+v", got)
	}
	return got
}

func rows(t testing.TB, format string) []string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + format + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestBoundProjection(t *testing.T) {
	for _, format := range []string{"app", "nginx", "linux", "docker", "cloudtrail"} {
		for i, line := range rows(t, format) {
			b := binding(format)
			original := cleaned(t, b, line)
			// Even a caller that accidentally exports these fields must
			// get a minimized record with a server-selected identity.
			extra := `"workspace":"OMIT","source":"OMIT","service":"OMIT","source_id":"OMIT","product":"OMIT","host":"OMIT","resource":"OMIT","observed":"OMIT","environment":"OMIT","password":"OMIT","authorization":"OMIT","cookie":"OMIT","agent":"OMIT","api_key":"OMIT","url":"/?value=OMIT","body":{"message":"OMIT"},"argv":["OMIT"],"src_ip":"OMIT","user":"OMIT","original":"OMIT","appuser":"OMIT"`
			noisy := strings.TrimSuffix(line, "}") + "," + extra + "}"
			if !bytes.Equal(original, cleaned(t, b, noisy)) || bytes.Contains(original, []byte("OMIT")) {
				t.Fatalf("unexpected metadata escaped %s row %d", format, i+1)
			}
			e := event(t, b, noisy)
			if e.User != "" || e.Proc != "" || e.Parent != "" {
				t.Fatal("unexpected identities")
			}
			if format == "nginx" && e.Attrs["auth"] != nil {
				t.Fatal("a gateway row cannot confirm authentication")
			}
		}
	}
}

func TestIdentity(t *testing.T) {
	b := binding("app")
	line := rows(t, "app")[0]
	a := event(t, b, line)
	if retry := event(t, b, " "+line); a.ID != retry.ID || a.Hash != retry.Hash {
		t.Fatal("whitespace changed a retry")
	}
	replaced := strings.Replace(line, `"status":200`, `"status":503`, 1)
	if conflict := event(t, b, replaced); conflict.ID != a.ID || a.Hash == conflict.Hash {
		t.Fatal("same external ID must expose content conflicts to the store")
	}
	for _, change := range []func(*serviceinput.Binding){
		func(b *serviceinput.Binding) { b.Workspace = "svc-neighbor" },
		func(b *serviceinput.Binding) { b.Service = "second" },
		func(b *serviceinput.Binding) { b.Environment = "staging" },
		func(b *serviceinput.Binding) { b.Source = "another-app" },
	} {
		other := b
		change(&other)
		if event(t, other, line).ID == a.ID {
			t.Fatal("scope must separate identical external IDs")
		}
	}
	fallback := strings.Replace(line, `"id":"api-81",`, "", 1)
	withoutID := event(t, b, fallback)
	retry := event(t, b, strings.Replace(fallback, "{", `{"ignored":"OMIT",`, 1))
	if withoutID.ID != retry.ID || withoutID.Hash != retry.Hash || withoutID.ID == a.ID {
		t.Fatal("fallback uses only minimized fields")
	}
	if event(t, b, strings.Replace(fallback, "200", "503", 1)).ID == withoutID.ID {
		t.Fatal("a changed fallback is a separate event")
	}
}

func TestLogClocksAndDecisions(t *testing.T) {
	line := `{"ts":"2026-01-01T06:00:00+06:00","msec":1767225600.007,"status":200,"method":"GET","route":"/","request_time":0.029,"auth":"admin_success","decision":"%s"}`
	for _, decision := range []string{"", "-", "PASSED", "DELAYED", "REJECTED", "DELAYED_DRY_RUN", "REJECTED_DRY_RUN"} {
		e := event(t, binding("nginx"), fmt.Sprintf(line, decision))
		if e.TS != "2026-01-01T00:00:00.007Z" || e.OriginalTS != "2026-01-01T06:00:00.007+06:00" ||
			e.Attrs["latency_ms"] != json.Number("29") || e.Attrs["auth"] != nil {
			t.Fatalf("clock, latency, or identity: %+v", e)
		}
		if decision == "" || decision == "-" {
			if e.Attrs["decision"] != nil {
				t.Fatal("missing decision must remain unknown")
			}
		} else if e.Attrs["decision"] != decision {
			t.Fatal("gateway decision must stay explicit")
		}
	}
	projection := `{"ts":"2026-03-10T11:01:08.123456789Z","method":"GET","route":"/","status":200,"latency_ms":1.75,"decision":"REJECTED"}`
	e := event(t, binding("app"), projection)
	if e.TS != "2026-03-10T11:01:08.123456789Z" || e.Attrs["latency_ms"] != json.Number("1.75") ||
		e.Attrs["auth"] != nil || e.Attrs["decision"] != nil {
		t.Fatalf("a status alone cannot confirm a login or a gateway decision: %+v", e)
	}
	for _, auth := range []string{"denied", "success", "admin_success", "role_changed"} {
		line := strings.Replace(projection, "{", `{"auth":"`+auth+`",`, 1)
		if got := event(t, binding("app"), line).Attrs["auth"]; got != auth {
			t.Fatalf("lost explicit app result %s", auth)
		}
	}
}

func TestInvalidRecordsReturnNoData(t *testing.T) {
	nginx := rows(t, "nginx")[0]
	app := rows(t, "app")[0]
	bad := func(format, line string) {
		t.Helper()
		if data, err := serviceinput.Normalize(binding(format), []byte(line)); err == nil || data != nil || strings.Contains(err.Error(), "OMIT") {
			t.Fatalf("wanted a safe error and no data for %s, got err=%v data=%q", format, err, data)
		}
	}
	for _, line := range []string{
		"", "false", "[]", "{}", "null", nginx + nginx, nginx + "\n", nginx + "\r", nginx + string([]byte{0xff}),
		strings.Repeat(" ", serviceinput.MaxRowBytes) + nginx,
		`{"ts":"2026-03-10T11:00:00Z","kind":"deploy"}`,
		`{"method":"GET","METHOD":"POST","OMIT":true}`,
	} {
		bad("nginx", line)
	}
	for _, pair := range [][2]string{
		{"2026-03-10", "2026-02-30"}, {"+00:00", ""}, {"+00:00", "+24:00"}, {"09+00:00", "09.1234567890Z"},
		{"GET", "OMIT"}, {"/api/orders", "/api/orders?cookie=OMIT"}, {"/api/orders", "/api/OMIT"},
		{"11112222333344445555666677778888", "OMIT#"}, {`"status":200`, `"status":200,"Status":201`},
		{`"status":200`, `"status":0`}, {`"status":200`, `"status":600`}, {`"status":200`, `"status":"200"`},
		{"0.022", "-1"}, {"0.022", "0.0001"}, {"0.022", "86401"}, {`"PASSED"`, "true"}, {"PASSED", "OMIT"},
		{"{", `{"msec":123.123,`}, {"{", `{"msec":"OMIT",`},
		{"{", `{"OMIT":13,"OMIT":14,`}, {"{", `{"kind":"login",`},
	} {
		bad("nginx", strings.Replace(nginx, pair[0], pair[1], 1))
	}
	for _, change := range []string{`"auth":"OMIT"`, `"auth":null`, `"kind":"login"`} {
		bad("app", strings.Replace(app, "{", "{"+change+",", 1))
	}
	for _, duration := range []string{"-0.5", "86400001", "1e999", `"2"`, "null"} {
		bad("app", strings.Replace(app, `"latency_ms":18`, `"latency_ms":`+duration, 1))
	}
	for _, snippet := range []string{
		`"kind":"OMIT"`, `"kind":"login"`, `"kind":"process_start","process":"/synthetic/OMIT"`,
		`"kind":"process_exit","process":"worker --token OMIT"`, `"kind":"service_start","unit":"OMIT.socket"`,
	} {
		bad("linux", `{"ts":"2026-01-01T00:00:00Z",`+snippet+"}")
	}
}

func TestValidRoute(t *testing.T) {
	for _, route := range []string{"/", "/other", "/api-v2/orders/{id}", "/shop/main_:id.json", "/" + strings.Repeat("a", 95)} {
		if !serviceinput.ValidRoute(route) {
			t.Fatal("expected a valid route")
		}
	}
	for _, route := range []string{"", "api", "//", "/a//b", "/..", "/x../y", "/order?q=1", "/#id",
		"/a b", "/line\n", "/%", "/é", "/" + strings.Repeat("a", 96)} {
		b := binding("app")
		b.Routes = []string{route}
		if serviceinput.ValidRoute(route) || b.Validate() == nil {
			t.Fatal("invalid route accepted")
		}
	}
}

func TestBindingLimits(t *testing.T) {
	for _, change := range []func(*serviceinput.Binding){
		func(b *serviceinput.Binding) { b.Workspace = "" },
		func(b *serviceinput.Binding) { b.Source = "bad\nsource" },
		func(b *serviceinput.Binding) { b.Environment = "" },
		func(b *serviceinput.Binding) { b.Host = "" },
		func(b *serviceinput.Binding) { b.Service = "http://unrelated.invalid" },
		func(b *serviceinput.Binding) { b.Format = "other" },
		func(b *serviceinput.Binding) { b.Routes = nil },
		func(b *serviceinput.Binding) { b.Routes = make([]string, 129) },
		func(b *serviceinput.Binding) { b.Routes = []string{"//site"} },
		func(b *serviceinput.Binding) { b.Routes = []string{"/route?value=secret"} },
	} {
		b := binding("nginx")
		change(&b)
		if b.Validate() == nil {
			t.Fatal("invalid binding accepted")
		}
	}
}
