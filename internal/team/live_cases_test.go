package team

import (
	"bluesoc/internal/model"
	"slices"
	"testing"
)

func TestLiveUnchangedBoundaries(t *testing.T) {
	for _, x := range []struct {
		workspace string
		from, to  int64
	}{
		{"demo", 0, 1}, {liveTestWorkspace, -1, 1}, {liveTestWorkspace, 1, 1}, {liveTestWorkspace, 2, 1},
	} {
		if advanced, err := AdvanceUnchangedLive(t.Context(), nil, x.workspace, x.from, x.to); advanced || err != ErrInvalid {
			t.Fatalf("accepted invalid interval %+v", x)
		}
	}
}

func TestLiveUnchangedPublication(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	_, current := liveVersionedCase(t, ctx, a)
	w := current.Workspace
	// A decision can advance independently of the version of its evidence.
	edit, err := LiveUpdate(ctx, b, "second", current, Patch{Version: 3, Note: ptr("retained review")})
	check(t, err)
	row := liveEvent(t, liveOtherDevice, 1, 6000)
	_, err = AppendLive(ctx, a, w, liveOtherDevice, []LiveRow{row})
	check(t, err)
	attempt := func(workspace string, from, to int64, want bool) {
		t.Helper()
		advanced, err := AdvanceUnchangedLive(ctx, b, workspace, from, to)
		check(t, err)
		if advanced != want {
			t.Fatalf("publication %d to %d returned %t", from, to, advanced)
		}
	}
	attempt(liveOtherWorkspace, 2, 3, false)
	attempt(w, 1, 3, false)
	attempt(w, 2, 4, false)
	if _, err := LiveReads(ctx, a, "first", []model.Case{current}); err != ErrStale {
		t.Fatal("advanced a stale interval", err)
	}
	attempt(w, 2, 3, true)
	attempt(w, 2, 3, false)
	got, err := LiveReads(ctx, a, "first", []model.Case{current})
	check(t, err)
	if len(got) != 1 || got[0].Version != edit.Version || !slices.Equal(got[0].Notes, edit.Notes) {
		t.Fatal("passive batch changed the shared decision")
	}
	snapshot, pos, err := LiveEvidence(ctx, b, "guest", w, current.ID, 0)
	check(t, err)
	if pos != 2 || !slices.Equal(snapshot.EventIDs, current.EventIDs) {
		t.Fatal("passive batch replaced evidence")
	}
	// Inconsistent shared evidence must also block the shortcut.
	_, err = AppendLive(ctx, a, w, liveOtherDevice, []LiveRow{liveEvent(t, liveOtherDevice, 2, 7000)})
	check(t, err)
	_, err = a.ExecContext(ctx, `UPDATE bluesoc_team.decisions SET evidence=sha256('mismatch'::bytea) WHERE workspace=$1`, w)
	check(t, err)
	attempt(w, 3, 4, false)
	if err := PublishLive(ctx, b, w, 4, []model.Case{current}); err != ErrStore {
		t.Fatal("full validation accepted a mismatched digest", err)
	}
	if _, err := LiveReads(ctx, a, "first", []model.Case{current}); err != ErrStale {
		t.Fatal("inconsistent head published", err)
	}
}
