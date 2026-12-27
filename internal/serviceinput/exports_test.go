package serviceinput_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/readers"
	"bluesoc/internal/serviceinput"
)

const container = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func ref(t *testing.T, e model.Event, key string) string {
	t.Helper()
	v, _ := e.Attrs[key].(string)
	if !regexp.MustCompile("^[a-f0-9]{32}$").MatchString(v) {
		t.Fatalf("missing scoped %s", key)
	}
	return v
}

func TestContainerLifecycle(t *testing.T) {
	b := binding("docker")
	lines := rows(t, b.Format)
	var events []model.Event
	for i, action := range []string{"start", "log", "die", "start", "restart"} {
		e := event(t, b, lines[i])
		if e.Kind != "container_"+action || e.Attrs["action"] != action || e.Attrs["auth"] != nil {
			t.Fatalf("wrong lifecycle row %d", i+1)
		}
		r := ref(t, e, "container_ref")
		for _, prior := range events {
			if prior.ID == e.ID || prior.Attrs["container_ref"] != r {
				t.Fatal("container identity is distinct from lifecycle event identity")
			}
		}
		events = append(events, e)
	}
	if len(serviceinput.Correlate(events)) != 0 ||
		events[0].TS != "2026-03-10T11:00:09.123456789Z" ||
		events[1].Attrs["level"] != "info" || events[1].Attrs["stream"] != "stdout" ||
		events[2].Attrs["exit_code"] != json.Number("7") || events[3].TS == events[4].TS {
		t.Fatal("wrong precision or projection")
	}
	// Legacy id and status may accompany the current API shape.
	legacy := strings.Replace(lines[0], "{", `{"id":"`+container+`","status":"start",`, 1)
	if got := event(t, b, legacy); got.Hash != events[0].Hash || got.ID != events[0].ID {
		t.Fatal("legacy fields changed an observation")
	}
	for _, action := range []string{"create", "stop", "destroy"} {
		row := strings.ReplaceAll(legacy, `"start"`, `"`+action+`"`)
		got := event(t, b, row)
		if got.Kind != "container_"+action || got.ID == events[0].ID {
			t.Fatal("lifecycle event collapsed")
		}
	}
	nextNS := strings.Replace(lines[0], "123456789", "123456790", 1)
	if got := event(t, b, nextNS); got.ID == events[0].ID || got.TS == events[0].TS {
		t.Fatal("lost a one-nanosecond difference")
	}
	changed := event(t, b, strings.Replace(lines[2], `"7"`, `"0"`, 1))
	if changed.ID != events[2].ID || changed.Hash == events[2].Hash {
		t.Fatal("exit code correction must be detectable as a conflict")
	}
}

func TestExportMinimization(t *testing.T) {
	docker := binding("docker")
	line := rows(t, docker.Format)[2]
	withLabels := strings.Replace(line, `"exitCode"`, `"name":"OMIT","image":"OMIT","label":"OMIT","exitCode"`, 1)
	original := cleaned(t, docker, line)
	if !bytes.Equal(original, cleaned(t, docker, withLabels)) || bytes.Contains(original, []byte(container)) {
		t.Fatal("container metadata leaked")
	}
	log := `{"time":"2026-03-10T11:00:09.124Z","stream":"stderr","log":"OMIT"}`
	plain := event(t, docker, log)
	if plain.Attrs["stream"] != "stderr" || plain.Attrs["container_ref"] != nil || plain.Attrs["level"] != nil ||
		bytes.Contains(cleaned(t, docker, log), []byte("OMIT")) {
		t.Fatal("unstructured log retained text or inferred a level or container")
	}
	for _, text := range []string{"different", strings.Repeat("x", 4096), `{\"level\":\"OMIT\"}`, `{\"level\":\"warn\",\"LEVEL\":\"info\"}`} {
		if got := event(t, docker, strings.Replace(log, "OMIT", text, 1)); got.Hash != plain.Hash {
			t.Fatal("a raw log must not influence the cleaned identity")
		}
	}
	typed := strings.Replace(log, "OMIT", `{\"level\":\"WARN\",\"message\":\"OMIT\"}\n`, 1)
	if got := event(t, docker, typed); got.Attrs["level"] != "warn" || got.ID == plain.ID ||
		bytes.Contains(cleaned(t, docker, typed), []byte("OMIT")) {
		t.Fatal("structured log should retain only the normalized level")
	}

	trail := binding("cloudtrail")
	line = rows(t, trail.Format)[0]
	noise := `"accessKeyId":"OMIT","sourceIPAddress":"OMIT","userAgent":"OMIT","requestParameters":{"value":"OMIT"},"responseElements":{"message":"OMIT"},"auth":"admin_success","id":"OMIT","request_id":"OMIT",`
	extra := strings.Replace(line, "{", "{"+noise, 1)
	extra = strings.Replace(extra, `"type"`, `"arn":"OMIT","userName":"OMIT","type"`, 1)
	extra = strings.Replace(extra, ":example", ":OMIT", 1)
	original = cleaned(t, trail, line)
	if !bytes.Equal(original, cleaned(t, trail, extra)) {
		t.Fatal("discarded metadata changed the scoped ID or hash")
	}
	for _, text := range []string{"OMIT", "AROATEST", "example", "arn:", "07f46df8", "request_id", "admin_success"} {
		if bytes.Contains(original, []byte(text)) {
			t.Fatalf("unexpected cloud field %q", text)
		}
	}
}

func TestCloudManagement(t *testing.T) {
	b := binding("cloudtrail")
	lines := rows(t, b.Format)
	var events []model.Event
	for _, line := range lines {
		e := event(t, b, line)
		// Check compatibility on synthetic input only. The generic importer
		// retains the original and must not feed the service journal.
		data, err := readers.Convert("cloudtrail", line)
		var generic map[string]any
		if err != nil || json.Unmarshal([]byte(data), &generic) != nil || generic["ts"] != e.TS ||
			generic["kind"] != e.Kind || generic["event_name"] != e.Attrs["action"] ||
			generic["identity_type"] != e.Attrs["identity_type"] || generic["read_only"] != e.Attrs["read_only"] ||
			generic["region"] != e.Attrs["region"] || generic["host"] != e.Attrs["cloud_service"] {
			t.Fatal("readers disagree on shared synthetic fields")
		}
		events = append(events, e)
	}
	change, read, late := events[0], events[1], events[2]
	if change.Kind != "cloud_management" || change.Attrs["action"] != "UpdateRole" ||
		change.Attrs["outcome"] != "unconfirmed" || change.Attrs["read_only"] != false ||
		change.Attrs["identity_type"] != "AssumedRole" || read.Attrs["read_only"] != true ||
		late.Attrs["outcome"] != "error_reported" || late.Attrs["error_code"] != nil || late.TS >= change.TS ||
		ref(t, change, "actor_ref") != ref(t, read, "actor_ref") || ref(t, change, "actor_ref") == ref(t, late, "actor_ref") ||
		ref(t, change, "resource_ref") != ref(t, late, "resource_ref") || len(serviceinput.Correlate(events)) != 0 {
		t.Fatal("unexpected action, grouping, outcome or late delivery")
	}
	retry := strings.Replace(lines[0], "07f46df8", "07F46DF8", 1)
	if got := event(t, b, retry); got.ID != change.ID || got.Hash != change.Hash {
		t.Fatal("UUID case must not change a retry")
	}
	if got := event(t, b, strings.Replace(retry, "UpdateRole", "DeleteRole", 1)); got.ID != change.ID || got.Hash == change.Hash {
		t.Fatal("event ID content conflict hidden")
	}
	for _, resources := range []string{"[]", "[{}]", `[{"ARN":"OMIT"}]`, `[{"ARN":"arn:aws:iam::000000000000:role/a"},{}]`} {
		row := strings.Replace(lines[0], `[{"ARN":"arn:aws:iam::000000000000:role/example"}]`, resources, 1)
		row = strings.Replace(row, "AROATEST0000000000001:example", "unknown", 1)
		row = strings.Replace(row, `,"readOnly":false`, "", 1)
		got := event(t, b, row)
		if got.Attrs["actor_ref"] != nil || got.Attrs["resource_ref"] != nil || got.Attrs["read_only"] != nil {
			t.Fatal("uncertain references and missing readOnly must stay absent")
		}
	}
}

func TestScopedReferencesAndSearch(t *testing.T) {
	for _, format := range []string{"docker", "cloudtrail"} {
		b := binding(format)
		b.Routes = nil
		line := rows(t, format)[0]
		e := event(t, b, line)
		at, _ := time.Parse(time.RFC3339Nano, e.TS)
		f := serviceinput.Filter{Service: b.Service, Workspace: b.Workspace, Resource: b.Host, From: at, To: at}
		keys := []string{"container_ref"}
		if format == "cloudtrail" {
			keys = []string{"actor_ref", "resource_ref"}
			f.Action, f.Region = "UpdateRole", "us-east-1"
			f.ActorRef, f.ResourceRef = ref(t, e, keys[0]), ref(t, e, keys[1])
		} else {
			f.Action, f.ContainerRef = "start", ref(t, e, keys[0])
		}
		if !serviceinput.Match(e, f) {
			t.Fatal("exact filter mismatch")
		}
		for _, field := range []string{"action", "region", "actor_ref", "resource_ref", "container_ref"} {
			var mismatch serviceinput.Filter
			if json.Unmarshal([]byte(`{"`+field+`":"unrelated"}`), &mismatch) != nil || serviceinput.Match(e, mismatch) {
				t.Fatalf("ignored filter %q", field)
			}
		}
		other := b
		other.Source = "alternate"
		replay := event(t, other, line)
		if replay.ID == e.ID || !serviceinput.Match(replay, f) {
			t.Fatal("expected distinct source event IDs with the same resource references")
		}
		for _, field := range []string{"workspace", "service", "environment", "host"} {
			other = b
			if err := json.Unmarshal([]byte(`{"`+field+`":"neighbor"}`), &other); err != nil {
				t.Fatal(err)
			}
			neighbor := event(t, other, line)
			for _, key := range keys {
				if ref(t, neighbor, key) == ref(t, e, key) {
					t.Fatalf("reference reused across %s", field)
				}
			}
		}
		b.TrustedRequestID = true
		if b.Validate() == nil {
			t.Fatal("exports cannot be trusted HTTP request sources")
		}
	}
}

func TestInvalidExports(t *testing.T) {
	check := func(format, line string, replacements [][2]string) {
		t.Helper()
		for _, pair := range replacements {
			changed := strings.Replace(line, pair[0], pair[1], 1)
			if changed == line {
				t.Fatalf("test fixture missing %q", pair[0])
			}
			data, err := serviceinput.Normalize(binding(format), []byte(changed))
			if err == nil || data != nil || strings.Contains(err.Error(), "OMIT") {
				t.Fatalf("expected safe %s failure for %s, got %v", format, pair[0], err)
			}
		}
	}
	d := rows(t, "docker")
	check("docker", d[0], [][2]string{
		{"container", "volume"}, {"start", "OMIT"}, {container, "abc"}, {container, strings.ToUpper(container)},
		{"1773140409,", "1773140410,"}, {"1773140409123456789", "0"}, {"1773140409123456789", "9223372036854775808"},
		{"1773140409123456789", "1.23"}, {"1773140409123456789", `"1773140409123456789"`},
		{"{", `{"id":"other",`}, {"{", `{"status":"create",`}, {"{", `{"stream":"stdout",`}, {`"ID"`, `"id":"OMIT","ID"`},
	})
	check("docker", d[1], [][2]string{
		{"stdout", "input"}, {"2026-03-10", "2026-03-30-01"}, {container, "a"}, {`"log"`, `"message"`},
		{`"log":`, `"log":null,"other":`}, {`"log":`, `"log":{},"other":`},
	})
	check("docker", d[2], [][2]string{{`"7"`, "7"}, {`"7"`, `"256"`}, {`"exitCode"`, `"exitcode":"0","exitCode"`}})
	c := rows(t, "cloudtrail")
	check("cloudtrail", c[0], [][2]string{
		{"1.10", "1.06"}, {"1.10", "2.10"}, {"1.10", "1.7"}, {"Management", "Data"},
		{"07f46df8", "OMIT"}, {"07f46df8-e647-47fe-b001-000000000001", "00000000-0000-0000-0000-000000000000"},
		{"11:00:10Z", "11:00:10"}, {"UpdateRole", "UpdateRole?OMIT"}, {"us-east-1", "OMIT"},
		{"iam.amazonaws.com", "iam.amazonaws.com.OMIT"}, {"AssumedRole", "OMIT"}, {"false", "null"},
		{`"type"`, `"TYPE":"OMIT","type"`}, {`"ARN"`, `"arn":"OMIT","ARN"`},
		{`"resources":`, `"resources":{},"other":`}, {"{", `{"managementEvent":false,`}, {"{", `{"errorCode":null,`},
	})
	check("cloudtrail", c[0], [][2]string{{"{", `{"Records":[`}, {`"eventID"`, `"eventId"`}})
}
