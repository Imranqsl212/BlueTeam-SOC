package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

func TestLocalScopeMustAgreeWithTheEnrolledPlatform(t *testing.T) {
	for _, tt := range []struct {
		os, profile, scope string
		valid              bool
	}{
		{"windows", "minimal", "", true}, {"windows", "custom", "", true}, {"windows", "custom", "single:700", true},
		{"windows", "minimal", "single:42", false}, {"windows", "standard", "", false}, {"windows", "standard", "single:42", true},
		{"windows", "advanced", "single:42", true}, {"windows", "custom", "all", false}, {"windows", "standard", "pid:42", false},
		{"macos", "standard", "single:42", true}, {"macos", "standard", "pid:42", false}, {"macos", "advanced", "all", true},
		{"linux", "advanced", "pid:7", true}, {"linux", "advanced", "", false}, {"linux", "minimal", "all", false},
		{"linux", "standard", "all", true}, {"linux", "custom", "single:1", true}, {"linux", "other", "", false},
	} {
		d := fleet.Device{Spec: fleet.Spec{OS: tt.os, Profile: tt.profile}}
		c := collection{interval: 500 * time.Millisecond, scope: tt.scope}
		args, err := c.arguments(d)
		if (err == nil) != tt.valid {
			t.Fatalf("%+v: %v", tt, err)
		}
		if err == nil {
			expected := []string{"--run", "--reliable", "--profile", tt.profile, "--interval-ms", "500"}
			if tt.scope != "" {
				expected = append(expected, "--process-scope", tt.scope)
			}
			if !slices.Equal(args, expected) {
				t.Fatalf("unexpected args: %v", args)
			}
		}
	}
	for _, scope := range []string{"pid:1", "all", "single:0", "single:01", "single:4294967296", "single:+1", "single:-1", "single:1 ", "single:4:5", "single:"} {
		if scopeAllowed("windows", scope) {
			t.Fatal("accepted scope", scope)
		}
	}
	d := fleet.Device{Spec: fleet.Spec{OS: "windows", Profile: "custom"}}
	for _, c := range []collection{{metrics: true}, {network: true}, {system: "file"}, {packages: "file"}, {watched: files{"file"}}} {
		c.interval = time.Second
		if _, err := c.arguments(d); err == nil {
			t.Fatal("accepted unsupported source")
		}
	}
}

func TestDryRunUsesOnlySyntheticCredentials(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := privatefs.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	var c credentials
	c.Identity.Device = fleet.Device{ID: strings.Repeat("a", 32), Spec: fleet.Spec{OS: platform(), Arch: runtime.GOARCH, Profile: "standard"}}
	if err := c.persist(dir); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"run", "-dry-run", "-state", dir, "-process-scope", "single:42"}); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"run", "-dry-run", "-state", dir}); err == nil {
		t.Fatal("missing explicit scope")
	}
	if err := run(t.Context(), []string{"run", "-dry-run", "-state", dir, "-process-scope", "single:42", "-process-scope", "all"}); err == nil {
		t.Fatal("ambiguous process selection was widened")
	}
	if err := run(t.Context(), []string{"verify", "-state", dir, "-process-scope", "single:42"}); err == nil {
		t.Fatal("accepted run flags during verify")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "identity.json" {
		t.Fatal("wrote new state during validation", err)
	}
}

func TestCollectionSummaryExplainsIndependentSources(t *testing.T) {
	var buf bytes.Buffer
	c := collection{scope: "single:7", network: true, watched: files{"private-path"}, interval: time.Second}
	c.describe(&buf, fleet.Device{Spec: fleet.Spec{OS: "linux", Profile: "advanced", Alias: "private-alias"}})
	for _, want := range []string{"single:7", "No parent", "whole host", "independent of PID", "8 MiB", "SHA-256", "mTLS", "Ctrl+C"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatal(want, "missing from summary")
		}
	}
	if strings.Contains(buf.String(), "private-") {
		t.Fatal("leaked private input")
	}
}

func TestWindowsFileCheckSummaryAndLimits(t *testing.T) {
	d := fleet.Device{Spec: fleet.Spec{OS: "windows", Profile: "advanced", Alias: "private-host"}}
	c := collection{scope: "single:42", interval: 500 * time.Millisecond, watched: files{`C:\private-folder\training.ini`}}
	var buf bytes.Buffer
	c.describe(&buf, d)
	for _, want := range []string{"500 ms", "eight", "2 MiB", "30 seconds", "at startup", "SHA-256"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %q in the Windows file check description", want)
		}
	}
	if strings.Contains(buf.String(), "private-") {
		t.Fatal("Windows description exposed a hostname or path")
	}
	c.watched = nil
	buf.Reset()
	c.describe(&buf, d)
	if strings.Contains(buf.String(), "30 seconds") {
		t.Fatal("described file activity when none was selected")
	}
	for i := range 8 {
		c.watched = append(c.watched, "sample-"+string(rune('a'+i)))
	}
	if _, err := c.arguments(d); err != nil {
		t.Fatal(err)
	}
	c.watched = append(c.watched, "ninth")
	if _, err := c.arguments(d); err == nil {
		t.Fatal("accepted a ninth file")
	}
	d.OS = "linux"
	if _, err := c.arguments(d); err != nil {
		t.Fatal("Windows limit applied to Linux", err)
	}
	buf.Reset()
	c.describe(&buf, d)
	if strings.Contains(buf.String(), "30 seconds") {
		t.Fatal("Windows cadence applied to Linux")
	}
}
