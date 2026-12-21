package wincollector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
)

func watchArgs(state, profile, scope string, paths ...string) []string {
	args := []string{"--run", "--state", state, "--profile", profile, "--interval-ms", "500", "--reliable"}
	if scope != "" {
		args = append(args, "--process-scope", scope)
	}
	for _, name := range paths {
		args = append(args, "--watch-file", name)
	}
	return args
}

func testFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func testWatch(t *testing.T, state string, names ...string) fileWatch {
	t.Helper()
	c, err := parse(watchArgs(state, "advanced", "single:42", names...))
	if err != nil {
		t.Fatal(err)
	}
	w, err := prepareFiles(c)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestAdvancedRequiresSinglePIDAndExplicitTargets(t *testing.T) {
	state := enrolled(t).state
	dir := t.TempDir()
	name := filepath.Join(dir, "example.txt")
	testFile(t, name, "fixture")
	for _, tc := range []struct {
		profile, scope string
		system         bool
	}{
		{"advanced", "single:42", true}, {"standard", "single:42", true},
		{"custom", "", false}, {"custom", "single:42", false}, {"minimal", "", false},
	} {
		c, err := parse(watchArgs(state, tc.profile, tc.scope))
		if err != nil {
			t.Fatal(err)
		}
		f := &fixture{p: &Process{42, 1700000000123456, "training.exe"}}
		var prev processState
		var probe Probe
		wantRows := 1
		if c.pid != 0 {
			probe = f
			wantRows++
		}
		rows := c.sample(f, probe, &prev, time.Now())
		if f.system != tc.system || (rows[0]["metrics_visibility"] == "available") != tc.system ||
			len(c.watched) != 0 || len(rows) != wantRows {
			t.Fatalf("unexpected profile behavior: %s %v", tc.profile, rows)
		}
	}
	for _, args := range [][]string{
		watchArgs(state, "advanced", "", name),
		watchArgs(state, "advanced", "all", name),
		watchArgs(state, "standard", "single:42", name),
		watchArgs(state, "minimal", "", name),
		watchArgs(state, "custom", "single:42", name),
		watchArgs(state, "custom", "", name),
		{"--verify", "--state", state, "--reliable", "--watch-file", name},
		{"--init", "--state", state, "--device-id", strings.Repeat("1", 32), "--device-alias", "training", "--watch-file", name},
	} {
		if _, err := parse(args); err == nil {
			t.Fatal("accepted file checks outside the advanced single-PID run")
		}
	}
	for _, names := range [][]string{
		{name, name}, {name, strings.ToUpper(name)}, {"relative.txt"}, {""},
		{name + "\n"}, {name + strings.Repeat("x", 4096)}, {filepath.Join(state, "spool.jsonl")},
		{filepath.Join(filepath.Dir(state), "transport", "config.json")},
		{filepath.Join(strings.ToUpper(filepath.Dir(state)), "sibling.txt")},
		{filepath.Join(dir, ".ssh", "anything")}, {filepath.Join(dir, ".env.local")}, {filepath.Join(dir, "identity.json")},
		{filepath.Join(dir, "transport.PEM")}, {filepath.Join(dir, "credentials")}, {filepath.Join(dir, "binding.key")},
	} {
		if _, err := parse(watchArgs(state, "advanced", "single:42", names...)); err == nil || strings.Contains(err.Error(), dir) {
			t.Fatal("accepted or disclosed a restricted selection")
		}
	}
	var names []string
	for i := range maxWatchedFiles {
		path := filepath.Join(dir, fmt.Sprintf("selected-%d", i))
		testFile(t, path, "")
		names = append(names, path)
	}
	w := testWatch(t, state, names...)
	if got := w.poll(t.Context(), time.Now()); len(got) != maxWatchedFiles {
		t.Fatalf("expected all %d explicit targets, got %d", maxWatchedFiles, len(got))
	}
	if _, err := parse(watchArgs(state, "advanced", "single:42", append(names, name)...)); err == nil {
		t.Fatal("accepted a ninth target")
	}
}

func TestWatchRefusesNonRegularAndUnstableFiles(t *testing.T) {
	state := enrolled(t).state
	dir := t.TempDir()
	name := filepath.Join(dir, "selected.bin")
	refuse := func(t *testing.T, path string) {
		t.Helper()
		c, err := parse(watchArgs(state, "advanced", "single:42", path))
		if err == nil {
			_, err = prepareFiles(c)
		}
		if !errors.Is(err, errWatch) || strings.Contains(err.Error(), dir) {
			t.Fatalf("expected generic watch error, got %v", err)
		}
	}
	refuse(t, dir)
	refuse(t, name)
	testFile(t, name, "sample")
	if err := os.Truncate(name, maxWatchedBytes+1); err != nil {
		t.Fatal(err)
	}
	refuse(t, name)
	if err := os.Truncate(name, maxWatchedBytes); err != nil {
		t.Fatal(err)
	}
	w := testWatch(t, state, name)
	got := w.poll(t.Context(), time.Now())
	if len(got) != 1 || got[0]["bytes"] != int64(maxWatchedBytes) {
		t.Fatal("limit-sized file was lost")
	}
	f, err := readers.OpenLocalSource(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = os.Rename(name, name+".old"); err != nil {
		t.Fatal(err)
	}
	testFile(t, name, "replacement")
	if _, err = hashStableFile(f); !errors.Is(err, errWatch) {
		t.Fatal("source replaced during hashing")
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(name, name+".link"); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
				t.Skip("Windows symlink creation privilege unavailable")
			}
			t.Fatal(err)
		}
		refuse(t, name+".link")
		stateAlias := filepath.Join(dir, "device-alias")
		testFile(t, filepath.Join(filepath.Dir(state), "reserved.txt"), "synthetic device state")
		if err := os.Symlink(filepath.Dir(state), stateAlias); err != nil {
			t.Fatal(err)
		}
		refuse(t, filepath.Join(stateAlias, "reserved.txt"))
	})
	if err := os.Link(name, name+".other"); err != nil {
		t.Fatal(err)
	}
	refuse(t, name)
}

func TestWatchRateChangesAndRecovery(t *testing.T) {
	c := enrolled(t)
	name := filepath.Join(t.TempDir(), "authorized.txt")
	testFile(t, name, "training-a")
	w := testWatch(t, c.state, name)
	at := time.Unix(1_800_000_000, 0)
	poll := func(kind string) record {
		t.Helper()
		rows := w.poll(t.Context(), at)
		if kind == "" {
			if len(rows) != 0 {
				t.Fatal("repeated or premature record")
			}
			return nil
		}
		if len(rows) != 1 || rows[0]["kind"] != "file_integrity_"+kind || rows[0]["path"] != name {
			t.Fatalf("expected %s, got %v", kind, rows)
		}
		expected := 5
		if kind == "error" {
			expected = 3
		}
		if len(rows[0]) != expected {
			t.Fatal("unapproved fields in file evidence")
		}
		result := rows[0]
		if err := c.append(rows, at); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := poll("observation")
	mtime := time.UnixMilli(first["modified_unix_ms"].(int64))
	if first["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte("training-a"))) {
		t.Fatal("incorrect digest")
	}
	testFile(t, name, "training-b")
	if err := os.Chtimes(name, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	at = at.Add(minFileInterval - time.Nanosecond)
	poll("")
	at = at.Add(time.Nanosecond)
	if next := poll("change"); next["sha256"] == first["sha256"] {
		t.Fatal("missed a same-size content change")
	}
	at = at.Add(minFileInterval)
	poll("")
	mtime = mtime.Add(time.Second)
	if err := os.Chtimes(name, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	at = at.Add(minFileInterval)
	poll("change")
	if err := os.Truncate(name, maxWatchedBytes+1); err != nil {
		t.Fatal(err)
	}
	at = at.Add(minFileInterval)
	if row := poll("error"); row["error"] != "Selected file unavailable or unstable" {
		t.Fatal("unexpected error details")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	at = at.Add(minFileInterval)
	poll("")
	testFile(t, name, "training-c")
	at = at.Add(minFileInterval)
	poll("observation")
	raw, err := privatefs.ReadFile(c.path("spool.jsonl"), limit)
	if err != nil || bytes.Contains(raw, []byte("training-")) || bytes.Count(raw, []byte("file_integrity_error")) != 1 {
		t.Fatal("queue retained raw file data or repeated errors")
	}
	if _, err := readers.Convert("endpoint", string(raw)); err != nil {
		t.Fatal(err)
	}
}

type watchHost struct {
	fixture
	cancel context.CancelFunc
	opened uint32
	polls  int
}

func (h *watchHost) Open(pid uint32) (Probe, error) {
	h.opened = pid
	return h, nil
}
func (h *watchHost) Poll() (*Process, error) {
	h.polls++
	if h.polls == 2 {
		h.cancel()
	}
	return h.p, nil
}

func TestAdvancedRunWithSyntheticProbe(t *testing.T) {
	c := enrolled(t)
	name := filepath.Join(t.TempDir(), "training target.txt")
	testFile(t, name, "synthetic file data")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host := &watchHost{fixture: fixture{p: &Process{42, 1700000000123456, "training.exe"}}, cancel: cancel}
	if err := Run(ctx, watchArgs(c.state, "advanced", "single:42", name), host); err != nil {
		t.Fatal(err)
	}
	if host.opened != 42 || host.polls != 2 || !host.system {
		t.Fatal("unexpected sampling scope")
	}
	raw, err := privatefs.ReadFile(c.path("spool.jsonl"), limit)
	if err != nil || bytes.Contains(raw, []byte("synthetic file data")) {
		t.Fatal("invalid queue")
	}
	if _, err := readers.Convert("endpoint", string(raw)); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	if len(lines) != 5 {
		t.Fatalf("expected two markers, health, one process and one file, got %d", len(lines))
	}
	var health record
	if json.Unmarshal(lines[2], &health) != nil || health["collection_profile"] != "advanced" ||
		health["metrics_visibility"] != "available" || health["process_scope"] != "single" || health["logical_cpus"] != float64(2) ||
		!bytes.Contains(lines[3], []byte("process_observed")) || !bytes.Contains(lines[4], []byte("file_integrity_observation")) {
		t.Fatal("advanced profile did not preserve the standard scope")
	}
}
