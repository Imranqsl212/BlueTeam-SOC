package wincollector

import (
	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	p      *Process
	err    error
	system bool
}

func (f *fixture) Open(uint32) (Probe, error) { return f, nil }
func (f *fixture) Poll() (*Process, error)    { return f.p, f.err }
func (*fixture) Close()                       {}
func (f *fixture) Metrics(system bool, _ string) Metrics {
	f.system = system
	return Metrics{3, 4, 100, 1000, 200, 4000, 900, 10000, 4000, 2}
}
func enrolled(t *testing.T) config {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	args := []string{"--state", dir, "--init", "--device-id", strings.Repeat("a", 32), "--device-alias", "fixture"}
	c, err := parse(args)
	if err != nil {
		t.Fatal(err)
	}
	if err = Run(context.Background(), args, nil); err != nil {
		t.Fatal(err)
	}
	if Run(context.Background(), args, nil) == nil {
		t.Fatal("overwrote existing queue")
	}
	if err = Run(context.Background(), []string{"--state", dir, "--verify", "--reliable"}, nil); err != nil {
		t.Fatal(err)
	}
	return c
}
func TestSchemaAndQueue(t *testing.T) {
	c := enrolled(t)
	c.profile = "standard"
	c.pid = 45
	f := &fixture{p: &Process{45, 1700000000123456, "controlled.exe"}}
	var prior processState
	for i := 0; i < 5; i++ {
		if i == 1 {
			f.err = errors.New("untrusted path must not appear")
		}
		if i == 2 {
			f.err = nil
		}
		if i == 3 {
			f.p = nil
		}
		rows := c.sample(f, f, &prior, time.Now())
		if !f.system || (len(rows) == 2) != (i == 0 || i == 3) {
			t.Fatalf("step %d %+v", i, rows)
		}
		if err := c.append(rows, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	get := func() []byte {
		data, err := privatefs.ReadFile(c.path("spool.jsonl"), limit)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = readers.Convert("endpoint", string(data)); err != nil {
			t.Fatal(err)
		}
		return data
	}
	all := get()
	if bytes.Count(all, []byte("\n")) != 9 || bytes.Contains(all, []byte("untrusted")) || bytes.Count(all, []byte("process_exit")) != 1 {
		t.Fatal(string(all))
	}
	for k, v := range map[string]string{"ack": "9\n", "sequence": "11\n"} {
		if err := privatefs.WriteFile(c.path(k), []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.append([]record{{"kind": "connection_test"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(get(), []byte("\"sequence\":12")) || bytes.Count(get(), []byte("\n")) != 1 {
		t.Fatal("reuse or lost compaction")
	}
	if err := privatefs.WriteFile(c.path("ack"), []byte("13\n")); err != nil {
		t.Fatal(err)
	}
	if c.append([]record{{"kind": "connection_test"}}, time.Now()) == nil {
		t.Fatal("accepted impossible receipt")
	}
}
func TestMinimalAndExplicitScope(t *testing.T) {
	f := &fixture{}
	c := enrolled(t)
	for _, spec := range []string{"minimal single:1", "custom all", "standard single:0", "custom pid:12", "standard", "advanced", "advanced all", "custom single:01"} {
		pair := strings.Fields(spec)
		args := []string{"--state", c.state, "--run", "--profile", pair[0], "--reliable"}
		if len(pair) == 2 {
			args = append(args, "--process-scope", pair[1])
		}
		if _, err := parse(args); err == nil {
			t.Fatal(spec)
		}
	}
	c.profile = "minimal"
	rows := c.sample(f, nil, nil, time.Now())
	if len(rows) != 1 || f.system || rows[0]["process_visibility"] != "disabled" || rows[0]["metrics_visibility"] != "disabled" {
		t.Fatal(rows)
	}
}

func TestSinglePIDNeverFollowsAReusedProcess(t *testing.T) {
	c := enrolled(t)
	c.profile, c.pid = "custom", 41
	f := &fixture{p: &Process{41, 100, "first.exe"}}
	var prior processState
	if rows := c.sample(f, f, &prior, time.Now()); len(rows) != 2 || rows[1]["kind"] != "process_observed" {
		t.Fatal("expected the original selection")
	}
	// A host implementation may reuse a result buffer between polls.
	*f.p = Process{41, 101, "unselected.exe"}
	rows := c.sample(f, f, &prior, time.Now())
	if len(rows) != 2 || rows[1]["kind"] != "process_exit" || rows[1]["name"] != "first.exe" || rows[0]["process_count"] != 0 {
		t.Fatal("PID reuse must retire the original process")
	}
	rows = c.sample(f, f, &prior, time.Now())
	if len(rows) != 1 || rows[0]["process_visibility"] != "error" {
		t.Fatal("retired selection must remain unavailable until explicitly restarted")
	}
}

func TestWindowsQueueUsesTheSelectedBoundAndWaitsForReceipts(t *testing.T) {
	base := enrolled(t)
	args := []string{"--state", base.state, "--verify", "--reliable", "--max-bytes"}
	for _, v := range []string{"0", "4095", "67108865"} {
		if _, err := parse(append(args, v)); err == nil {
			t.Fatal("invalid size accepted")
		}
	}
	for _, v := range []string{"1048576", "67108864"} {
		if _, err := parse(append(args, v)); err != nil {
			t.Fatal("agent-selected queue size rejected", err)
		}
	}
	c, err := parse(append(args, "4096"))
	if err != nil {
		t.Fatal(err)
	}
	c.identity = base.identity
	rows := []record{{"kind": "connection_test", "padding": strings.Repeat("x", 3760)}}
	before, err := privatefs.ReadFile(c.path("spool.jsonl"), 4096)
	if err != nil || !errors.Is(c.append(rows, time.Now()), errFull) {
		t.Fatal("expected backpressure")
	}
	after, err := privatefs.ReadFile(c.path("spool.jsonl"), 4096)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("unacknowledged data was changed")
	}
	if err := privatefs.WriteFile(c.path("ack"), []byte("2\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.append(rows, time.Now()); err != nil {
		t.Fatal("confirmed prefix did not free space", err)
	}
	rows[0]["padding"] = strings.Repeat("x", 4096)
	if err := c.append(rows, time.Now()); err == nil || errors.Is(err, errFull) {
		t.Fatal("an oversized sample cannot wait for receipts forever")
	}
}
