package team

import (
	"context"
	"errors"
	"slices"
	"testing"

	"bluesoc/internal/ingesttrace"
)

type liveTrace struct {
	starts     []ingesttrace.Phase
	open       []ingesttrace.Phase
	unbalanced bool
}

func (s *liveTrace) Mark(p ingesttrace.Phase, start bool) {
	if start {
		s.starts = append(s.starts, p)
		s.open = append(s.open, p)
	} else if len(s.open) == 0 || s.open[len(s.open)-1] != p {
		s.unbalanced = true
	} else {
		s.open = s.open[:len(s.open)-1]
	}
}

func TestLivePostgresCheckoutAndStatementBoundaries(t *testing.T) {
	ctx, db, _ := liveTestClients(t)
	db.SetMaxOpenConns(1)
	const w = liveTestWorkspace
	check(t, BindLive(ctx, db, w, liveTestAuthority, liveTestRules))
	o := new(liveTrace)
	ctx = ingesttrace.With(ctx, o)
	verify := func(phases ...ingesttrace.Phase) {
		t.Helper()
		if o.unbalanced || len(o.open) != 0 || !slices.Equal(o.starts, phases) || db.Stats().InUse != 0 {
			t.Fatalf("unexpected phases %v, open %v, connections %d", o.starts, o.open, db.Stats().InUse)
		}
		*o = liveTrace{}
	}
	_, err := AppendLive(ctx, db, w, liveTestDevice, []LiveRow{liveEvent(t, liveTestDevice, 1, 1000)})
	check(t, err)
	verify(ingesttrace.SharedCheckout, ingesttrace.SharedBegin, ingesttrace.HeadLock, ingesttrace.PriorRows, ingesttrace.InsertRows, ingesttrace.UpdateHead, ingesttrace.SharedCommit)
	rows, err := LivePage(ctx, db, w, 0, 1)
	check(t, err)
	if len(rows) != 1 || rows[0].Position != 1 {
		t.Fatal("wrong page")
	}
	verify(ingesttrace.PageHeadCheckout, ingesttrace.PageHeadQuery, ingesttrace.PageCheckout, ingesttrace.PageQuery)
	advanced, err := AdvanceUnchangedLive(ctx, db, w, 0, 1)
	check(t, err)
	if !advanced {
		t.Fatal("did not advance")
	}
	verify(ingesttrace.AdvanceCheckout, ingesttrace.AdvanceQuery)
	if _, err = LivePage(ctx, db, w, 2, 1); err != ErrStale {
		t.Fatal("stale page accepted")
	}
	verify(ingesttrace.PageHeadCheckout, ingesttrace.PageHeadQuery)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = LivePage(cancelled, db, w, 0, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("unreported checkout cancellation")
	}
	verify(ingesttrace.PageHeadCheckout)
	if _, err = AdvanceUnchangedLive(cancelled, db, w, 0, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("unreported publication cancellation")
	}
	verify(ingesttrace.AdvanceCheckout)
}

func TestStandaloneRoleWaitsForGrantChange(t *testing.T) {
	ctx, admin, reader := liveTestClients(t)
	reader.SetMaxOpenConns(1)
	// A plain snapshot read would disclose the old role during the pending deletion.
	_, err := reader.ExecContext(ctx, "SET lock_timeout = '100ms'")
	check(t, err)
	tx, err := admin.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "DELETE FROM bluesoc_team.grants WHERE actor='guest' AND workspace=$1", liveTestWorkspace)
	check(t, err)
	if role, err := Role(ctx, reader, "guest", liveTestWorkspace); role != "" || err != ErrStore {
		t.Fatalf("pending grant change returned %q, %v", role, err)
	}
	check(t, tx.Commit())
	if role, err := Role(ctx, reader, "guest", liveTestWorkspace); role != "" || err != ErrDenied {
		t.Fatalf("revoked grant returned %q, %v", role, err)
	}
}
