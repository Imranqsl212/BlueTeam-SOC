package team

import (
	"slices"
	"testing"
)

func TestReconcileGrantSnapshotMatchesHistory(t *testing.T) {
	grants := []Grant{{Actor: "alice", Workspace: "blue", Role: "analyst"}}
	journal := []GrantAuditRecord{
		{ID: "1", Actor: "alice", Workspace: "blue", Action: "seed", New: "viewer"},
		{ID: "2", Actor: "alice", Workspace: "blue", Action: "change", Old: "viewer", New: "analyst"},
	}
	r := ReconcileGrantSnapshot(2, grants, journal)
	if r.Completeness != "complete" || len(r.Findings) != 0 {
		t.Fatalf("expected consistent report, got %+v", r)
	}
}

func TestReconcileGrantSnapshotFindsMissingAndConflictingRows(t *testing.T) {
	grants := []Grant{
		{Actor: "alice", Workspace: "blue", Role: "admin"},
		{Actor: "bob", Workspace: "blue", Role: "viewer"},
	}
	journal := []GrantAuditRecord{
		{ID: "1", Actor: "alice", Workspace: "blue", Action: "seed", New: "analyst"},
		{ID: "2", Actor: "gone", Workspace: "blue", Action: "seed", New: "viewer"},
		{ID: "3", Actor: "revoked", Workspace: "blue", Action: "seed", New: "viewer"},
		{ID: "4", Actor: "revoked", Workspace: "blue", Action: "revoke", Old: "viewer"},
	}
	r := ReconcileGrantSnapshot(2, grants, journal)
	if r.Completeness != "inconsistent" {
		t.Fatalf("expected inconsistent, got %+v", r)
	}
	kinds := map[string]int{}
	for _, f := range r.Findings {
		kinds[f.Kind]++
	}
	if kinds["conflicting_state"] != 1 || kinds["missing_grant"] != 1 || kinds["missing_journal"] != 1 {
		t.Fatalf("missed mismatch classes: %+v", r.Findings)
	}
}

func TestReconcileGrantSnapshotTreatsLegacyAsIncomplete(t *testing.T) {
	r := ReconcileGrantSnapshot(1, []Grant{{Actor: "old", Workspace: "blue", Role: "viewer"}}, nil)
	if r.Completeness != "legacy_incomplete" || len(r.Findings) != 1 || r.Findings[0].Kind != "baseline_unavailable" {
		t.Fatalf("legacy history must be marked incomplete without fabricating a baseline: %+v", r)
	}
}

func TestReconcileGrantSnapshotRejectsImpossibleAndDuplicateHistory(t *testing.T) {
	journal := []GrantAuditRecord{
		{ID: "1", Actor: "alice", Workspace: "blue", Action: "change", Old: "viewer", New: "admin"},
		{ID: "1", Actor: "alice", Workspace: "blue", Action: "revoke", Old: "admin"},
		{ID: "2", Actor: "alice", Workspace: "blue", Action: "mystery", New: "admin"},
	}
	r := ReconcileGrantSnapshot(2, []Grant{{Actor: "alice", Workspace: "blue", Role: "viewer"}}, journal)
	if r.Completeness != "inconsistent" {
		t.Fatalf("expected invalid history to be surfaced: %+v", r)
	}
	if len(r.Findings) < 3 {
		t.Fatalf("expected duplicate, impossible transition, and state findings: %+v", r.Findings)
	}
}

func TestReconcileGrantSnapshotDoesNotInferGrantForMissingSubject(t *testing.T) {
	r := ReconcileGrantSnapshot(2, nil, []GrantAuditRecord{{
		ID: "9", Actor: "former", Workspace: "blue", Action: "seed", New: "admin",
	}})
	if len(r.Findings) != 1 || r.Findings[0].Kind != "missing_grant" || r.Findings[0].GrantRole != "" {
		t.Fatalf("must report missing row without synthesizing effective access: %+v", r)
	}
}

func TestReconcileGrantSnapshotRejectsUnknownVersionAndEmptyV2(t *testing.T) {
	for _, version := range []int{0, 3} {
		unknown := ReconcileGrantSnapshot(version, nil, nil)
		if unknown.Completeness != "invalid" || len(unknown.Findings) != 1 || unknown.Findings[0].Kind != "unsupported_schema" {
			t.Fatalf("schema %d must not be interpreted as legacy: %+v", version, unknown)
		}
	}
	empty := ReconcileGrantSnapshot(2, nil, nil)
	if empty.Completeness != "inconsistent" || len(empty.Findings) != 1 || empty.Findings[0].Kind != "missing_journal" {
		t.Fatalf("empty initialized Team store must be reported: %+v", empty)
	}
}

func TestReconcileGrantSnapshotFindingsHaveStableOrder(t *testing.T) {
	grants := []Grant{
		{Actor: "zara", Workspace: "amber", Role: "viewer"},
		{Actor: "alice", Workspace: "blue", Role: "analyst"},
	}
	journal := []GrantAuditRecord{
		{ID: "9", Actor: "morgan", Workspace: "blue", Action: "seed", New: "viewer"},
	}
	want := ReconcileGrantSnapshot(2, grants, journal).Findings
	for i := 0; i < 100; i++ {
		got := ReconcileGrantSnapshot(2, grants, journal).Findings
		if !slices.Equal(got, want) {
			t.Fatalf("finding order changed on call %d: want %+v, got %+v", i, want, got)
		}
	}
	for i := 1; i < len(want); i++ {
		prev, next := want[i-1], want[i]
		ordered := prev.Workspace < next.Workspace ||
			prev.Workspace == next.Workspace && (prev.Actor < next.Actor ||
				prev.Actor == next.Actor && (prev.Kind < next.Kind ||
					prev.Kind == next.Kind && prev.AuditID <= next.AuditID))
		if !ordered {
			t.Fatalf("findings are not in the documented stable order: %+v", want)
		}
	}
}
