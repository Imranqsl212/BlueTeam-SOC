package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const crashRunID = "journal-crash-01"

// Check both journals in one SQLite snapshot, including the uncommitted
// snapshot in the child. Reading through inspect here would itself add audit.
func checkCrashJournal(t *testing.T, tx *sql.Tx, status string, replays int) localRun {
	t.Helper()
	runs, err := readRows[localRun](tx, "SELECT data FROM assistance")
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected one local simulation, got %d: %v", len(runs), err)
	}
	run := runs[0]
	if run.ID != crashRunID || run.Workspace != Demo || run.Status != status || run.Revision != run.fingerprint() {
		t.Fatalf("unexpected journal identity, revision or state (%s, want %s)", run.Status, status)
	}
	c, err := caseByID(tx, Demo, run.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := evidence(tx, c)
	if err != nil || c.Version != run.Version || hash(encode(events)) != run.Snapshot {
		t.Fatalf("case evidence changed: %v", err)
	}
	brief, err := briefFor(c, events)
	if err != nil || encode(brief.Findings) != encode(run.Findings) ||
		!slices.Equal(run.Attached, []string{"e05", "e06", "e07", "e08", "e03", "e04"}) {
		t.Fatalf("findings or cited evidence changed: %v", err)
	}

	prefix, suffix := Demo+" local POST assist/", " "+hash(crashRunID)[:16]
	want := []string{prefix + "inspect", prefix + "prepare" + suffix}
	steps := []string{"trigger", "condition", "enrichment", "draft"}
	if status != "pending" {
		want = append(want, prefix+"approve"+suffix)
		steps = append(steps, "approval")
	}
	if status == "simulated" {
		want = append(want, prefix+"simulate"+suffix)
		steps = append(steps, "simulation")
	}
	for range replays {
		want = append(want, prefix+"replay"+suffix)
	}
	if len(run.Audit) != len(steps) {
		t.Fatalf("expected %d local steps, got %d", len(steps), len(run.Audit))
	}
	for i, step := range steps {
		if run.Audit[i].Step != step {
			t.Fatalf("step %d: got %q, want %q", i, run.Audit[i].Step, step)
		}
	}
	audit, err := readRows[string](tx, "SELECT json_quote(w || ' ' || actor || ' ' || action) FROM audit ORDER BY seq")
	if err != nil || !slices.Equal(audit, want) {
		t.Fatalf("audit operations: got %q, want %q: %v", audit, want, err)
	}
	return run
}

func TestAssistSimulationCrashRecovery(t *testing.T) {
	const (
		selector     = "-test.run=^TestAssistSimulationCrashRecovery$"
		file         = "simulation.db"
		beforeCommit = 81
		afterCommit  = 82
	)
	at := time.Date(2026, 3, 10, 9, 10, 0, 0, time.UTC)
	// Only a fresh invocation of this test in the parent's private directory
	// can exit here. Neither exit runs a rollback, Close or response writer.
	if len(os.Args) == 4 && os.Args[1] == selector && os.Args[2] == "--" {
		phase := os.Args[3]
		if os.Getenv("BLUE_SOC_ASSIST_CRASH_CHILD") != "1" || (phase != "before" && phase != "after") {
			t.Fatal("unexpected child invocation")
		}
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			t.Fatal("missing temporary simulation database")
		}
		s, err := Open(file, Seed{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
			r := httptest.NewRequest("POST", "/api/v1/assist", os.Stdin)
			if _, err := assistAt(tx, Demo, r, at.Add(time.Second)); err != nil {
				return err
			}
			checkCrashJournal(t, tx, "simulated", 0)
			if phase == "before" {
				os.Exit(beforeCommit)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		os.Exit(afterCommit)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixture := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	seed := Seed{Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml")}
	runCase := func(t *testing.T, mode, phase string) {
		dir := t.TempDir()
		open := func(seed Seed) *Store {
			t.Helper()
			s, err := Open(filepath.Join(dir, file), seed, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.DB.Close() })
			return s
		}
		s := open(seed)
		var journal string
		if err := s.DB.QueryRow("PRAGMA journal_mode=" + mode).Scan(&journal); err != nil || journal != mode {
			t.Fatalf("journal mode %s: %v", journal, err)
		}
		if err := s.Bootstrap(t.Context()); err != nil {
			t.Fatal(err)
		}
		var id, target string
		var version int
		if err := s.DB.QueryRow("SELECT id,version,json_extract(data,'$.host') FROM incidents WHERE w=?", Demo).Scan(&id, &version, &target); err != nil {
			t.Fatal(err)
		}
		req := obj{"case_id": id, "version": version}
		post := func(op string, when time.Time, denied bool) localBrief {
			t.Helper()
			req["op"] = op
			var result any
			err := s.transaction(t.Context(), func(tx *sql.Tx) error {
				r := httptest.NewRequest("POST", "/api/v1/assist", strings.NewReader(encode(req)))
				var err error
				result, err = assistAt(tx, Demo, r, when)
				return err
			})
			if denied {
				if err == nil || !strings.Contains(err.Error(), "human approval required") {
					t.Fatalf("expected approval refusal, got %v", err)
				}
				return localBrief{}
			}
			if err != nil {
				t.Fatalf("%s: %v", op, err)
			}
			brief, ok := result.(localBrief)
			if !ok || (op != "inspect" && brief.Run == nil) {
				t.Fatalf("unexpected response to %s", op)
			}
			return brief
		}
		check := func(status string, replays int, expected *localRun) localRun {
			t.Helper()
			var saved localRun
			if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
				saved = checkCrashJournal(t, tx, status, replays)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if expected != nil && encode(saved) != encode(expected) {
				t.Fatal("saved simulation differs from its original result")
			}
			return saved
		}
		brief := post("inspect", at, false)
		req["id"], req["snapshot"], req["target"] = crashRunID, brief.Snapshot, target
		req["condition"], req["action"] = "linked", "launch_review"
		req["plan"] = []playNode{"trigger", "condition:linked", "condition:contrast", "enrichment:context", "draft:launch_review", "approval", "simulation"}
		pending := post("prepare", at, false).Run
		req["revision"] = pending.Revision
		post("simulate", at, true)
		check("pending", 0, pending)
		approved := post("approve", at, false).Run
		check("approved", 0, approved)
		if err := s.DB.Close(); err != nil {
			t.Fatal(err)
		}
		req["op"] = "simulate"
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, selector, "--", phase)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(encode(req))
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "BLUE_SOC_ASSIST_CRASH_CHILD=1"}
		out, err := cmd.CombinedOutput()
		wantExit := beforeCommit
		if phase == "after" {
			wantExit = afterCommit
		}
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != wantExit {
			t.Fatalf("expected child exit %d, got %v: %s", wantExit, err, out)
		}

		s = open(Seed{})
		if err := s.DB.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != mode {
			t.Fatalf("recovered journal mode %s, want %s: %v", journal, mode, err)
		}
		var committed *localRun
		replays := 0
		if phase == "before" {
			check("approved", 0, approved)
		} else {
			saved := check("simulated", 0, nil)
			committed, replays = &saved, 1
		}
		first := post("simulate", at.Add(2*time.Second), false).Run
		if committed != nil && encode(first) != encode(committed) {
			t.Fatal("lost response caused a second execution")
		}
		check("simulated", replays, first)
		if first.Revision != pending.Revision || first.Snapshot != brief.Snapshot ||
			!slices.Equal(first.Audit[:len(approved.Audit)], approved.Audit) {
			t.Fatal("simulation changed the evidence or the approved revision")
		}
		again := post("simulate", at.Add(3*time.Second), false).Run
		if encode(again) != encode(first) {
			t.Fatal("replay changed the saved result")
		}
		check("simulated", replays+1, first)
	}
	for _, mode := range []string{"delete", "wal"} {
		for _, phase := range []string{"before", "after"} {
			t.Run(mode+"/"+phase, func(t *testing.T) { runCase(t, mode, phase) })
		}
	}
}
