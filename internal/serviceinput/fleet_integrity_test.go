package serviceinput_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

const integrityPath = "/synthetic/blue-control.txt"

func integrityDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func integrityFixture() (serviceinput.FleetLinux, model.Event) {
	// The published example is computed over literal strings. No watched file exists.
	check := &serviceinput.FileCheck{
		Label:          "release_marker",
		PathSHA256:     "401292c79ea953fec6d3167be1fffac6d503177f2795e72608dab25b85232a6a",
		ExpectedSHA256: "7684d8230719f42acf44aefc89a8d3ec6b538bb92ae9545234af579cbcac99c8",
	}
	f := serviceinput.FleetLinux{
		Workspace: "fleet-cedar", DeviceID: strings.Repeat("1", 32), Alias: "edge-one", FileCheck: check,
	}
	e := model.Event{
		ID: f.DeviceID + ":42", TS: "2026-06-10T09:10:11.123Z", Workspace: f.Workspace, Host: f.Alias,
		Source: "authenticated-endpoint", Product: "bluesoc-endpoint", Kind: "file_integrity_observation",
		Attrs: map[string]any{
			"device_id": f.DeviceID, "host_alias": f.Alias, "path": integrityPath, "sha256": integrityDigest("release=blue\n"),
			"bytes": 13, "modified_unix_ms": 1781082611123, "error": "OMIT synthetic details",
			"file_label": "OMIT", "integrity": "OMIT", "raw": "OMIT",
		},
	}
	return f, e
}

func TestFleetFileCheckValidation(t *testing.T) {
	f, e := integrityFixture()
	if !f.Valid() || f.HealthOnly() || !f.FileCheck.Valid() ||
		f.FileCheck.PathSHA256 != integrityDigest(integrityPath) || f.FileCheck.ExpectedSHA256 != e.Attrs["sha256"] {
		t.Fatal("invalid documented file check")
	}
	unselected := f
	unselected.FileCheck = nil
	if !unselected.Valid() || !unselected.HealthOnly() {
		t.Fatal("the ordinary health-only selection changed")
	}
	for _, alter := range []func(*serviceinput.FileCheck){
		func(c *serviceinput.FileCheck) { c.Label = "" },
		func(c *serviceinput.FileCheck) { c.Label = "Upper" },
		func(c *serviceinput.FileCheck) { c.Label = "two/paths" },
		func(c *serviceinput.FileCheck) { c.Label = strings.Repeat("a", 41) },
		func(c *serviceinput.FileCheck) { c.PathSHA256 = "" },
		func(c *serviceinput.FileCheck) { c.PathSHA256 = strings.ToUpper(c.PathSHA256) },
		func(c *serviceinput.FileCheck) { c.PathSHA256 = c.PathSHA256[1:] },
		func(c *serviceinput.FileCheck) { c.ExpectedSHA256 = "" },
		func(c *serviceinput.FileCheck) { c.ExpectedSHA256 = strings.ToUpper(c.ExpectedSHA256) },
		func(c *serviceinput.FileCheck) { c.ExpectedSHA256 = strings.Repeat("z", 64) },
		func(c *serviceinput.FileCheck) { c.ExpectedSHA256 += " " },
	} {
		bad, check := f, *f.FileCheck
		alter(&check)
		bad.FileCheck = &check
		if check.Valid() || bad.Valid() || bad.HealthOnly() {
			t.Fatal("invalid scope accepted or silently downgraded")
		}
		if line, _, err := bad.Project(e); line != nil || err == nil {
			t.Fatal("invalid operator configuration produced evidence")
		}
	}
}

func TestFleetFileCheckMinimizesAndCompares(t *testing.T) {
	f, e := integrityFixture()
	approved := f.FileCheck.ExpectedSHA256
	alternate := integrityDigest("release=teal\n")
	for _, tc := range []struct{ kind, digest, want string }{
		{"file_integrity_observation", approved, "match"},
		{"file_integrity_observation", alternate, "different"},
		{"file_integrity_change", alternate, "different"},
		{"file_integrity_change", approved, "match"},
		{"file_integrity_error", "", "unavailable"},
	} {
		e.Kind = tc.kind
		e.Attrs["sha256"] = tc.digest
		if tc.digest == "" {
			delete(e.Attrs, "sha256")
		}
		line, degraded, err := f.Project(e)
		again, _, err2 := f.Project(e)
		if err != nil || err2 != nil || degraded || !bytes.Equal(line, again) {
			t.Fatal("unstable file check projection")
		}
		want := map[string]string{"id": "fleet-" + integrityDigest(e.ID), "ts": e.TS, "kind": "file_check", "file_label": f.FileCheck.Label, "integrity": tc.want}
		var got map[string]string
		if json.Unmarshal(line, &got) != nil || !maps.Equal(got, want) {
			t.Fatal("a private attribute escaped or the reference comparison was wrong")
		}
		b := binding("linux")
		for _, denied := range []string{"", "other"} {
			b.FileLabel = denied
			if raw, err := serviceinput.Normalize(b, line); err == nil || raw != nil {
				t.Fatal("ordinary or differently bound JSONL accepted a Fleet-only result")
			}
		}
		b.FileLabel = f.FileCheck.Label
		stored := event(t, b, string(line))
		if stored.Kind != "file_check" || stored.Attrs["file_label"] != b.FileLabel || stored.Attrs["integrity"] != tc.want {
			t.Fatal("approved file evidence lost its result")
		}
	}
	// The presence of a health record says nothing about this file.
	e.Kind = "endpoint_health"
	e.Attrs["os"] = "linux"
	line, degraded, err := f.Project(e)
	if err != nil || degraded || !bytes.Contains(line, []byte("\"kind\":\"heartbeat\"")) ||
		bytes.Contains(line, []byte("file_label")) || bytes.Contains(line, []byte("integrity")) {
		t.Fatal("a heartbeat made an unsupported file claim")
	}
}

func TestFleetFileCheckExactPathAndScope(t *testing.T) {
	f, e := integrityFixture()
	absent := f
	absent.FileCheck = nil
	for _, kind := range []string{"file_integrity_observation", "file_integrity_change", "file_integrity_error"} {
		e.Kind = kind
		if line, _, err := absent.Project(e); line != nil || err != nil {
			t.Fatal("a file check was enabled implicitly")
		}
	}
	e.Kind = "file_integrity_observation"
	const exact = "/synthetic/café control "
	f.FileCheck.PathSHA256 = integrityDigest(exact)
	for _, other := range []string{strings.TrimSpace(exact), strings.ToUpper(exact), "/synthetic/cafe\u0301 control ",
		"/synthetic/./café control ", "/synthetic//café control ", integrityPath} {
		e.Attrs["path"] = other
		if line, _, err := f.Project(e); line != nil || err != nil {
			t.Fatal("a different literal path was selected")
		}
	}
	e.Attrs["path"] = exact
	if line, _, err := f.Project(e); line == nil || err != nil {
		t.Fatal("the exact UTF-8 path was skipped")
	}
	for _, alter := range []func(*model.Event){
		func(other *model.Event) { other.Workspace = "fleet-other" },
		func(other *model.Event) { other.Attrs["device_id"] = "OMIT" },
		func(other *model.Event) { other.Source = "OMIT" },
		func(other *model.Event) { other.Attrs["path"] = nil },
		func(other *model.Event) { other.Attrs["path"] = "" },
		func(other *model.Event) { other.Attrs["path"] = "OMIT\n" },
		func(other *model.Event) { other.Attrs["path"] = "OMIT\xff" },
		func(other *model.Event) { other.Attrs["path"] = strings.Repeat("a", 4097) },
		func(other *model.Event) { other.Attrs["sha256"] = nil },
		func(other *model.Event) { other.Attrs["sha256"] = "OMIT" },
		func(other *model.Event) { other.Attrs["sha256"] = strings.ToUpper(f.FileCheck.ExpectedSHA256) },
	} {
		other := e
		other.Attrs = maps.Clone(e.Attrs)
		alter(&other)
		if line, _, err := f.Project(other); line != nil || err == nil || strings.Contains(err.Error(), "OMIT") {
			t.Fatal("invalid file metadata was accepted or disclosed")
		}
	}
	e.Kind = "file_check"
	if line, _, err := f.Project(e); line != nil || err != nil {
		t.Fatal("a precomputed result bypassed comparison")
	}
}
