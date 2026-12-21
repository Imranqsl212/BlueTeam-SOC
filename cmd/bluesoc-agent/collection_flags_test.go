package main

import (
	"flag"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
)

// Test only the argument boundary. No command, controller, filesystem, or
// companion is involved, even if the options accidentally disable dry-run.
func parseSelection(args ...string) (collection, bool, error) {
	var c collection
	var dryRun bool
	f := flag.NewFlagSet("synthetic", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	c.bindFlags(f, &dryRun)
	err := f.Parse(args)
	return c, dryRun, err
}

func TestCollectionFlagsRejectAmbiguousSelection(t *testing.T) {
	for _, args := range [][]string{
		{"-system-log", "-dry-run"}, {"--package-db", "--dry-run"},
		{"-system-log", "--help"}, {"-package-db", "-network"},
		{"-process-scope", "-dry-run"}, {"-process-scope", "single:42", "--process-scope=all"},
		{"-system-log", "a", "-system-log", "b"}, {"--package-db=a", "-package-db=b"},
		{"-network=false", "--network"}, {"-system-metrics=false", "-system-metrics=true"},
		{"-system-log", ""}, {"-system-log", "a\nb"}, {"-package-db", "a\x00b"},
		{"-dry-run", "--dry-run=false"}, {"--dry-run=false"},
	} {
		if _, _, err := parseSelection(args...); err == nil {
			t.Errorf("ambiguous options accepted: %q", args)
		}
	}
}

func TestCollectionFlagsPreserveLocalSelection(t *testing.T) {
	c, preview, err := parseSelection("-system-log", "./-synthetic", "--package-db=mock-status",
		"-network=false", "-system-metrics", "-process-scope", "single:42", "--dry-run")
	if err != nil || !preview {
		t.Fatal("expected a local preview", err)
	}
	device := fleet.Device{Spec: fleet.Spec{OS: "linux", Profile: "custom"}}
	args, err := c.arguments(device)
	want := []string{"--run", "--reliable", "--profile", "custom", "--interval-ms", "5000",
		"--process-scope", "single:42", "--system-metrics", "--system-log", "./-synthetic", "--package-db", "mock-status"}
	if err != nil || !slices.Equal(args, want) {
		t.Fatal("changed explicit selections", args, err)
	}
}

func TestCollectionFlagsPathsCannotEatPreview(t *testing.T) {
	for _, name := range []string{"state", "grant", "system-log", "package-db"} {
		for _, value := range []string{"--dry-run", "-dry-run", "--help", "", " ", "-", "./-local"} {
			f := flag.NewFlagSet("synthetic", flag.ContinueOnError)
			f.SetOutput(io.Discard)
			var path string
			bindPath(f, &path, name, "synthetic")
			err := f.Parse([]string{"-" + name, value})
			valid := name == "grant" && value == "-" || value == "./-local"
			if valid != (err == nil) || valid && path != value || !valid && path != "" {
				t.Errorf("unexpected path decision for %s %q", name, value)
			}
		}
	}
}

func TestCollectionFlagsWatchedFilesAreDistinct(t *testing.T) {
	root := "/synthetic"
	if runtime.GOOS == "windows" {
		root = `C:\synthetic`
	}
	one, two := filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")
	c, preview, err := parseSelection("-watch-file", one, "-watch-file", two, "-dry-run")
	if err != nil || !preview || !slices.Equal(c.watched, files{one, two}) {
		t.Fatal("lost a selected path")
	}
	for _, invalid := range []string{one, one + "\n", "-dry-run", "relative", one + strings.Repeat("a", 4096)} {
		if _, _, err := parseSelection("-watch-file", one, "-watch-file", invalid); err == nil {
			t.Error("accepted a duplicate, ambiguous or invalid watch target")
		}
	}
}

func TestCollectionFlagsCanonicalProcessScope(t *testing.T) {
	for _, os := range []string{"linux", "macos", "windows"} {
		d := fleet.Device{Spec: fleet.Spec{OS: os, Profile: "custom"}}
		for _, scope := range []string{"single:0", "single:01", "single:+4", "single:-4", "single:4 ",
			"single:４", "pid:+4", "pid:00", "all ", "ALL", "single:4,all", "single:4294967296", "single:4\x00"} {
			c, _, err := parseSelection("-process-scope", scope)
			if err != nil {
				continue
			}
			if _, err = c.arguments(d); err == nil || strings.Contains(err.Error(), scope) {
				t.Errorf("%s accepted or echoed invalid scope %q", os, scope)
			}
		}
		for _, scope := range []string{"single:2147483647", "single:2147483648", "single:4294967295", "pid:42", "all"} {
			c, _, err := parseSelection("--process-scope=" + scope)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.arguments(d)
			want := scope == "single:2147483647" || scope == "pid:42" && os == "linux" ||
				scope == "all" && os != "windows" || os == "windows" && strings.HasPrefix(scope, "single:")
			if (err == nil) != want {
				t.Errorf("unexpected %s scope decision for %s", os, scope)
			}
		}
	}
}
