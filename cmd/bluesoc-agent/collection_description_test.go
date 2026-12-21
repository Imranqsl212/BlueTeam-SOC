package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

func checkCollectionDescription(t *testing.T, os, profile string, c collection, want, absent []string) {
	t.Helper()
	d := fleet.Device{
		ID:   "0123456789abcdef0123456789abcdef",
		Spec: fleet.Spec{OS: os, Profile: profile, Alias: "synthetic-private-alias"},
	}
	c.interval = 1500 * time.Millisecond
	var buf bytes.Buffer
	c.describe(&buf, d)
	got := buf.String()
	for _, part := range append(want, "Profile "+profile+" on "+os+".", "Poll every 1500 ms.",
		"agent version and last successful contact", "pending records from earlier selections", "queue -state DIR") {
		if !strings.Contains(got, part) {
			t.Errorf("missing disclosure %q", part)
		}
	}
	for _, part := range append(absent, d.ID, d.Alias, "synthetic-private-") {
		if strings.Contains(got, part) {
			t.Errorf("unexpected disclosure %q", part)
		}
	}
}

func TestCollectionDescriptionProfiles(t *testing.T) {
	for _, tc := range []struct {
		os, profile  string
		options      collection
		want, absent []string
	}{
		{
			"linux", "minimal", collection{},
			[]string{
				"device ID, alias, time and sequence", "OS, architecture, collector version, profile",
				"source status, process scope, count and errors", "logical CPU count", "collector uptime",
				"user and system CPU time", "peak memory", "ordinary account", "No process inventory.",
			},
			[]string{"Short names", "CPU ticks", "Selected files", "TCP", "SSH", "dpkg", "SHA-256"},
		},
		{
			"linux", "standard", collection{scope: "pid:42"},
			[]string{
				"Process scope pid:42", "Short names, process IDs, start markers", "No command lines",
				"descendants and their parent IDs", "root's parent ID is suppressed", "miss short-lived processes",
				"clock ticks since boot", "tree retires on root exit", "until you stop the agent", "1024 lifecycle events",
				"Total and idle CPU ticks", "total and available RAM and storage", "whole host",
			},
			[]string{"No process inventory", "All visible processes", "No parent", "TCP", "Selected files", "macOS"},
		},
		{
			"macos", "standard", collection{scope: "all"},
			[]string{"All visible processes", "Parent PIDs can appear even when the parent itself is missing", "metrics are unavailable on macOS", "Unix microseconds", "4096 processes",
				"user and group IDs", "terminal, scheduling and file-count fields locally", "discards these fields"},
			[]string{"whole host", "CPU ticks", "No parent", "Selected files", "TCP", "After retirement"},
		},
		{
			"linux", "advanced", collection{scope: "single:42", network: true},
			[]string{
				"No parent or descendant records", "detected PID reuse", "whole host", "Established TCP addresses, ports",
				"parent PID locally", "suppressed in the record", "clock ticks since boot",
				"network namespace", "independent of PID scope", "No packets or process attribution",
			},
			[]string{"Selected files", "SHA-256", "SSH", "dpkg", "All visible processes"},
		},
		{
			"linux", "custom", collection{metrics: true},
			[]string{"No process inventory.", "CPU ticks", "whole host"},
			[]string{"Short names", "Selected files", "TCP", "SSH", "dpkg"},
		},
		{
			"windows", "custom", collection{scope: "single:42"},
			[]string{"Process scope single:42", "No parent or descendant records", "Recheck the PID",
				"Unix microseconds", "executable path locally", "base name is sent", "until you stop the agent"},
			[]string{"whole host", "CPU ticks", "Selected files", "TCP", "SSH", "dpkg", "parent PID locally"},
		},
	} {
		t.Run(tc.os+"/"+tc.profile, func(t *testing.T) {
			checkCollectionDescription(t, tc.os, tc.profile, tc.options, tc.want, tc.absent)
		})
	}
}

func TestCollectionDescriptionSelectedInputs(t *testing.T) {
	t.Run("log export", func(t *testing.T) {
		c := collection{system: "/lab/synthetic-private-journal"}
		checkCollectionDescription(t, "macos", "custom", c, []string{
			"No process inventory.", "Selected files are read locally", "starts at the beginning",
			"resumes from a private cursor", "SSH outcomes and source IPs", "systemd unit names and changes",
			"file identity, byte offset and a digest", "4096 preceding bytes", "can stop log import",
			"audit or denial actions", "without raw lines or SSH usernames",
		}, []string{"dpkg", "SHA-256", "TCP", "whole host"})
	})
	t.Run("package export", func(t *testing.T) {
		c := collection{packages: "/lab/synthetic-private-status"}
		checkCollectionDescription(t, "macos", "custom", c, []string{
			"No process inventory.", "selected dpkg status export", "package names, architectures, versions and changes",
			"system described by that export", "Exclude secrets and device state",
			"packages marked installed", "4096 entries", "16 MiB export",
		}, []string{"private cursor", "SSH", "SHA-256", "TCP", "whole host"})
	})
	t.Run("watched files", func(t *testing.T) {
		c := collection{scope: "single:42", watched: files{"/lab/synthetic-private-a", "/lab/synthetic-private-b"}}
		checkCollectionDescription(t, "macos", "advanced", c, []string{
			"metrics are unavailable on macOS", "2 selected files", "paths, sizes, modification times and SHA-256",
			"paths and errors", "File contents stay local", "64 regular files", "16 MiB each",
			"Path checks cannot identify sensitive content",
		}, []string{"SSH", "dpkg", "TCP", "30 seconds", "whole host"})
	})
}

func TestCollectionDescriptionQueueAndRetention(t *testing.T) {
	for _, tc := range []struct {
		limit int
		want  string
	}{
		{0, "Private queue: 8 MiB."},
		{1 << 20, "Private queue: 1 MiB."},
		{64 << 20, "Private queue: 64 MiB."},
	} {
		t.Run(tc.want, func(t *testing.T) {
			checkCollectionDescription(t, "linux", "minimal", collection{limit: tc.limit}, []string{
				tc.want, "Pending records survive restarts without time expiry", "full queue pauses sampling",
				"lose the waiting in-memory sample", "even if you narrow the scope",
				"Gaps are possible", "oversized sample fails", "enrolled mTLS receiver",
				"next successful append removes acknowledged rows", "Server events do not expire automatically",
				"Team history cleanup retains them", "pause -state DIR", "Resume only unlocks collection",
				"Uninstalling leaves private state and delivered records in place",
			}, nil)
		})
	}
}
