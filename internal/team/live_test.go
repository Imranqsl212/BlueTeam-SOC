package team

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

const (
	liveTestWorkspace  = "fleet-first"
	liveOtherWorkspace = "fleet-second"
	liveTestDevice     = "10101010101010101010101010101010"
	liveOtherDevice    = "20202020202020202020202020202020"
	liveTestAuthority  = liveTestDevice + liveTestDevice
	liveTestRules      = liveOtherDevice + liveOtherDevice
)

// Use the same converted bytes as the authenticated endpoint receiver.
func liveEvent(t *testing.T, device string, seq, ms int) LiveRow {
	t.Helper()
	converted, err := readers.Convert("endpoint", fmt.Sprintf(
		`{"schema":1,"sequence":%d,"device_id":"%s","host_alias":"lab-first","kind":"connection_test","observed_unix_ms":%d}`, seq, device, ms))
	check(t, err)
	return LiveRow{ID: fmt.Sprintf("%s:%d", device, seq), Raw: []byte(strings.TrimSuffix(converted, "\n"))}
}

func liveTestClients(t *testing.T) (context.Context, *sql.DB, *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	a, b := clients(t, ctx)
	check(t, Migrate(ctx, a))
	check(t, Seed(ctx, a, []Grant{
		{"first", "analyst", liveTestWorkspace}, {"second", "admin", liveTestWorkspace},
		{"guest", "viewer", liveTestWorkspace}, {"other", "admin", liveOtherWorkspace},
	}))
	return ctx, a, b
}

func TestLiveBatchValidation(t *testing.T) {
	ctx := t.Context()
	good := liveEvent(t, liveTestDevice, 1, 1000)
	if !good.valid(liveTestDevice) || good.valid(liveOtherDevice) {
		t.Fatal("invalid device boundary")
	}
	for _, bad := range []LiveRow{
		{"", good.Raw}, {good.ID, nil}, {good.ID, []byte("null")}, {good.ID, append(bytes.Clone(good.Raw), '\n')},
		{good.ID + "0", good.Raw}, {good.ID, bytes.Replace(good.Raw, []byte(`"sequence":1`), []byte(`"sequence":2`), 1)},
		{good.ID, bytes.Repeat([]byte{'a'}, (256<<10)+1)},
	} {
		if _, err := AppendLive(ctx, nil, liveTestWorkspace, liveTestDevice, []LiveRow{bad}); err != ErrInvalid {
			t.Fatal("invalid record accepted")
		}
	}
	for _, batch := range [][]LiveRow{nil, make([]LiveRow, 257), {liveEvent(t, liveOtherDevice, 1, 1)}} {
		if _, err := AppendLive(ctx, nil, liveTestWorkspace, liveTestDevice, batch); err != ErrInvalid {
			t.Fatal("invalid batch")
		}
	}
	if _, err := AppendLive(ctx, nil, liveTestWorkspace, liveTestDevice, []LiveRow{good, liveEvent(t, liveTestDevice, 1, 1001)}); err != ErrStale {
		t.Fatal("conflicting repeat within batch")
	}
	for _, bad := range [][3]string{{"demo", liveTestAuthority, liveTestRules}, {liveTestWorkspace, "short", liveTestRules}, {liveTestWorkspace, liveTestAuthority, strings.Repeat("z", 64)}} {
		if BindLive(ctx, nil, bad[0], bad[1], bad[2]) != ErrInvalid {
			t.Fatal("invalid live binding")
		}
	}
	if _, err := LivePage(ctx, nil, liveTestWorkspace, -1, 1); err != ErrInvalid {
		t.Fatal("negative position")
	}
	if _, err := LivePage(ctx, nil, liveTestWorkspace, 1, 257); err != ErrInvalid {
		t.Fatal("unbounded page")
	}
}

func TestLiveBindings(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	check(t, BindEvidence(ctx, a, liveOtherWorkspace, liveTestAuthority))
	if err := BindLive(ctx, b, liveOtherWorkspace, liveTestAuthority, liveTestRules); err != ErrStale {
		t.Fatal("live stole fixed snapshot")
	}
	start := make(chan error, 2)
	for _, db := range []*sql.DB{a, b} {
		go func() { start <- BindLive(ctx, db, liveTestWorkspace, liveTestAuthority, liveTestRules) }()
	}
	check(t, <-start)
	check(t, <-start)
	for _, pair := range [][2]string{{liveTestRules, liveTestRules}, {liveTestAuthority, liveTestAuthority}} {
		if err := BindLive(ctx, b, liveTestWorkspace, pair[0], pair[1]); err != ErrStale {
			t.Fatal("changed live ownership")
		}
	}
	var pin string
	check(t, a.QueryRowContext(ctx, `SELECT encode(digest,'hex') FROM bluesoc_team.evidence WHERE workspace=$1`, liveTestWorkspace).Scan(&pin))
	if BindEvidence(ctx, a, liveTestWorkspace, pin) != ErrStale {
		t.Fatal("live pin accepted as fixed evidence")
	}
	check(t, BindEvidence(ctx, b, liveOtherWorkspace, liveTestAuthority))
	fixed := fixture()
	fixed.Workspace = liveOtherWorkspace
	if _, err := Read(ctx, b, "other", fixed); err != nil {
		t.Fatal("existing snapshots stopped working", err)
	}
	if _, err := LiveReads(ctx, b, "other", []model.Case{fixed}); err != ErrStale {
		t.Fatal("fixed case entered live context")
	}
	check(t, Migrate(ctx, b))
	// A restore missing the live schema must not bootstrap a new stream.
	_, err := a.ExecContext(ctx, `DROP SCHEMA bluesoc_live CASCADE`)
	check(t, err)
	if BindLive(ctx, b, liveTestWorkspace, liveTestAuthority, liveTestRules) != ErrStale {
		t.Fatal("incomplete restore accepted")
	}
}

func TestLiveLedger(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	w, d := liveTestWorkspace, liveTestDevice
	check(t, BindLive(ctx, a, w, liveTestAuthority, liveTestRules))
	check(t, BindLive(ctx, b, liveOtherWorkspace, liveTestAuthority, liveTestRules))
	first, late, third := liveEvent(t, d, 1, 3000), liveEvent(t, d, 2, 2000), liveEvent(t, d, 3, 4000)
	got, err := AppendLive(ctx, a, w, d, []LiveRow{first, first, late})
	check(t, err)
	if got != (LiveReceipt{2, 1, 2}) {
		t.Fatalf("receipt %+v", got)
	}
	got, err = AppendLive(ctx, b, w, d, []LiveRow{late, first})
	check(t, err)
	if got != (LiveReceipt{0, 2, 2}) {
		t.Fatal("replay moved head")
	}
	if _, err = AppendLive(ctx, b, w, d, []LiveRow{third, liveEvent(t, d, 1, 9000)}); err != ErrStale {
		t.Fatal("accepted changed bytes")
	}
	head, err := LiveHead(ctx, b, w)
	check(t, err)
	if head != 2 {
		t.Fatal("conflicting event advanced head")
	}
	page, err := LivePage(ctx, b, w, 0, 1)
	check(t, err)
	tail, err := LivePage(ctx, b, w, 1, 256)
	check(t, err)
	if len(page) != 1 || len(tail) != 1 {
		t.Fatal("paging skipped a position")
	}
	for i, r := range append(page, tail...) {
		want := []LiveRow{first, late}[i]
		if r.ID != want.ID || r.Position != int64(i+1) || r.Device != d || !bytes.Equal(r.Raw, want.Raw) {
			t.Fatal("out-of-order or modified evidence")
		}
		parsed, err := time.Parse(time.RFC3339Nano, r.Ingested)
		check(t, err)
		if r.Ingested != parsed.UTC().Format(time.RFC3339Nano) {
			t.Fatal("noncanonical ingestion time")
		}
	}
	other, err := LivePage(ctx, b, liveOtherWorkspace, 0, 1)
	check(t, err)
	if len(other) != 0 {
		t.Fatal("cross-workspace row")
	}
	if _, err := LivePage(ctx, b, w, 3, 1); err != ErrStale {
		t.Fatal("cursor beyond head")
	}
	_, err = a.ExecContext(ctx, `ALTER TABLE bluesoc_live.workspaces ADD CONSTRAINT stop_head CHECK(head<=2)`)
	check(t, err)
	if _, err = AppendLive(ctx, b, w, d, []LiveRow{third}); err != ErrStore {
		t.Fatal("failed head write")
	}
	_, err = a.ExecContext(ctx, `ALTER TABLE bluesoc_live.workspaces DROP CONSTRAINT stop_head`)
	check(t, err)
	b.SetMaxIdleConns(0)
	check(t, BindLive(ctx, b, w, liveTestAuthority, liveTestRules))
	got, err = AppendLive(ctx, b, w, d, []LiveRow{third, late})
	check(t, err)
	if got != (LiveReceipt{1, 1, 3}) {
		t.Fatal("partial ledger survived rollback or reconnect lost history")
	}
	got, err = AppendLive(ctx, b, liveOtherWorkspace, d, []LiveRow{first})
	check(t, err)
	if got != (LiveReceipt{1, 0, 1}) {
		t.Fatal("workspace does not own its own identity scope")
	}
	_, err = a.ExecContext(ctx, `DELETE FROM bluesoc_live.events WHERE workspace=$1 AND position=2`, w)
	check(t, err)
	if err = BindLive(ctx, b, w, liveTestAuthority, liveTestRules); err != ErrStale {
		t.Fatal("restored ledger with a missing middle position was accepted")
	}
	if _, err = LivePage(ctx, b, w, 0, 3); err != ErrStore {
		t.Fatal("projection silently skipped missing position")
	}
}

func TestLiveConcurrentReceipt(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	check(t, BindLive(ctx, a, liveTestWorkspace, liveTestAuthority, liveTestRules))
	type result struct {
		receipt LiveReceipt
		err     error
	}
	ch := make(chan result, 4)
	for _, device := range []string{liveTestDevice, liveOtherDevice} {
		batch := []LiveRow{liveEvent(t, device, 1, 9000), liveEvent(t, device, 2, 1000)}
		for _, db := range []*sql.DB{a, b} {
			go func() {
				r, err := AppendLive(ctx, db, liveTestWorkspace, device, batch)
				ch <- result{r, err}
			}()
		}
	}
	var accepted, duplicates int
	for range 4 {
		r := <-ch
		check(t, r.err)
		accepted += r.receipt.Accepted
		duplicates += r.receipt.Duplicates
	}
	if accepted != 4 || duplicates != 4 {
		t.Fatal("concurrent replay counted incorrectly")
	}
	rows, err := LivePage(ctx, b, liveTestWorkspace, 0, 4)
	check(t, err)
	if len(rows) != 4 || rows[0].Device != rows[1].Device || rows[2].Device != rows[3].Device || rows[0].Device == rows[2].Device {
		t.Fatal("overlapping or split device batches")
	}
}

func liveVersionedCase(t *testing.T, ctx context.Context, a *sql.DB) (model.Case, model.Case) {
	t.Helper()
	w, d := liveTestWorkspace, liveTestDevice
	check(t, BindLive(ctx, a, w, liveTestAuthority, liveTestRules))
	first, late := liveEvent(t, d, 1, 3000), liveEvent(t, d, 2, 2000)
	_, err := AppendLive(ctx, a, w, d, []LiveRow{first})
	check(t, err)
	c := fixture()
	c.Workspace, c.Source, c.Host = w, liveSource, "lab-first"
	c.Start, c.End = "1970-01-01T00:00:00Z", "1970-01-01T00:05:00Z"
	c.EventIDs = []string{first.ID}
	c.Alerts[0].EventID = first.ID
	extended := c
	extended.EventIDs = []string{late.ID, first.ID}
	if err := PublishLive(ctx, a, w, 1, []model.Case{extended}); err != ErrStale {
		t.Fatal("published a missing event")
	}
	check(t, PublishLive(ctx, a, w, 1, []model.Case{c}))
	check(t, PublishLive(ctx, a, w, 1, []model.Case{c}))
	if err := PublishLive(ctx, a, w, 1, nil); err != ErrStale {
		t.Fatal("dropped a published case")
	}
	if _, err := Update(ctx, a, "first", c, Patch{Version: 1, Note: ptr("ignored")}); err != ErrStale {
		t.Fatal("snapshot update over live evidence")
	}
	if _, err := Read(ctx, a, "guest", c); err != ErrStale {
		t.Fatal("snapshot read over live evidence")
	}
	base, err := LiveReads(ctx, a, "guest", []model.Case{c})
	check(t, err)
	if len(base) != 1 || base[0].Version != 1 || len(base[0].Notes) != 0 || base[0].Owner != "" {
		t.Fatal("projection supplied decisions")
	}
	change, err := LiveUpdate(ctx, a, "first", c, Patch{Version: 1, Note: ptr("first review"), Owner: ptr("first")})
	check(t, err)
	if change.Version != 2 {
		t.Fatal("missing revision")
	}
	_, err = AppendLive(ctx, a, w, d, []LiveRow{late})
	check(t, err)
	if _, err = LiveReads(ctx, a, "first", []model.Case{c}); err != ErrStale {
		t.Fatal("partially projected head read as complete")
	}
	if _, err = LiveUpdate(ctx, a, "first", c, Patch{Version: 2, Note: ptr("stale")}); err != ErrStale {
		t.Fatal("saved against unpublished evidence")
	}
	if err = PublishLive(ctx, a, w, 1, []model.Case{c}); err != ErrStale {
		t.Fatal("published an old position")
	}
	check(t, PublishLive(ctx, a, w, 2, []model.Case{extended}))
	check(t, PublishLive(ctx, a, w, 2, []model.Case{extended}))
	if err = PublishLive(ctx, a, w, 2, []model.Case{c}); err != ErrStale {
		t.Fatal("overwrote an existing version")
	}
	return c, extended
}

func TestLiveDecisionHistory(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	original, current := liveVersionedCase(t, ctx, a)
	w := current.Workspace
	if _, err := LiveUpdate(ctx, b, "guest", current, Patch{Version: 3, Note: ptr("denied")}); err != ErrDenied {
		t.Fatal("viewer wrote a decision")
	}
	if _, err := LiveReads(ctx, b, "other", []model.Case{current}); err != ErrDenied {
		t.Fatal("cross-workspace disclosure")
	}
	if _, err := LiveUpdate(ctx, b, "second", original, Patch{Version: 3, Note: ptr("stale")}); err != ErrStale {
		t.Fatal("old evidence accepted")
	}
	if _, err := LiveUpdate(ctx, b, "second", current, Patch{Version: 2, Note: ptr("stale")}); err != ErrStale {
		t.Fatal("old decision revision accepted")
	}
	cases, err := LiveReads(ctx, b, "guest", []model.Case{current})
	check(t, err)
	if len(cases) != 1 || cases[0].Version != 3 || cases[0].Owner != "first" || !slices.Equal(cases[0].Notes, []string{"first review"}) {
		t.Fatal("late event discarded decision or advanced twice")
	}
	writes := make(chan error, 2)
	for actor, db := range map[string]*sql.DB{"first": a, "second": b} {
		go func() {
			_, err := LiveUpdate(ctx, db, actor, current, Patch{Version: 3, Note: ptr("second review")})
			writes <- err
		}()
	}
	if first, second := <-writes, <-writes; !(first == nil && second == ErrStale || second == nil && first == ErrStale) {
		t.Fatal("optimistic conflict missing")
	}
	_, err = AppendLive(ctx, a, w, liveOtherDevice, []LiveRow{liveEvent(t, liveOtherDevice, 1, 3000)})
	check(t, err)
	check(t, PublishLive(ctx, a, w, 3, []model.Case{current}))
	verifyLiveHistory(t, ctx, b, original, current)
	_, err = a.ExecContext(ctx, `DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor='guest'`, w)
	check(t, err)
	if _, _, err = LiveEvidence(ctx, b, "guest", w, current.ID, 2); err != ErrDenied {
		t.Fatal("revoked reader accessed old evidence")
	}
	if _, err = LiveReads(ctx, b, "guest", []model.Case{current}); err != ErrDenied {
		t.Fatal("revoked reader accessed current decision")
	}
	verifyLiveHistory(t, ctx, b, original, current)
}

func TestLivePublishRollback(t *testing.T) {
	ctx, a, b := liveTestClients(t)
	_, current := liveVersionedCase(t, ctx, a)
	w := current.Workspace
	third := liveEvent(t, liveTestDevice, 3, 4000)
	_, err := AppendLive(ctx, a, w, liveTestDevice, []LiveRow{third})
	check(t, err)
	current.EventIDs = append(current.EventIDs, third.ID)
	_, err = a.ExecContext(ctx, `ALTER TABLE bluesoc_live.workspaces ADD CONSTRAINT stop_publish CHECK(published<3)`)
	check(t, err)
	if err = PublishLive(ctx, a, w, 3, []model.Case{current}); err != ErrStore {
		t.Fatal("publication failure not returned")
	}
	if _, _, err = LiveEvidence(ctx, b, "guest", w, current.ID, 4); err != ErrStale {
		t.Fatal("failed publication advanced the decision")
	}
	_, err = a.ExecContext(ctx, `ALTER TABLE bluesoc_live.workspaces DROP CONSTRAINT stop_publish`)
	check(t, err)
	check(t, PublishLive(ctx, b, w, 3, []model.Case{current}))
	snapshot, pos, err := LiveEvidence(ctx, a, "guest", w, current.ID, 0)
	check(t, err)
	if pos != 3 || snapshot.Version != 4 || !slices.Equal(snapshot.EventIDs, current.EventIDs) {
		t.Fatal("publication retry did not advance exactly once")
	}
}

func verifyLiveHistory(t *testing.T, ctx context.Context, db *sql.DB, original, current model.Case) {
	t.Helper()
	w, id := current.Workspace, current.ID
	h, err := History(ctx, db, "first", w, id)
	check(t, err)
	changes := h.([]Change)
	if len(changes) != 2 || changes[0].Version != 2 || changes[1].Version != 4 ||
		changes[0].EvidenceVersion != 1 || changes[1].EvidenceVersion != 3 ||
		changes[0].EvidencePosition != 1 || changes[1].EvidencePosition != 2 {
		t.Fatal("decision did not preserve the original reviewed revision")
	}
	for _, want := range []struct {
		decision, revision int
		position           int64
		original           model.Case
	}{
		{1, 1, 1, original}, {2, 1, 1, original}, {3, 3, 2, current}, {4, 3, 2, current}, {0, 3, 2, current},
	} {
		got, pos, err := LiveEvidence(ctx, db, "first", w, id, want.decision)
		check(t, err)
		if pos != want.position || got.Version != want.revision || fingerprint(got) != fingerprint(want.original) || got.Owner != "" || len(got.Notes) != 0 {
			t.Fatal("evidence drift")
		}
	}
	if _, _, err := LiveEvidence(ctx, db, "first", w, id, 5); err != ErrStale {
		t.Fatal("future revision")
	}
	cases, err := LiveReads(ctx, db, "first", []model.Case{current})
	check(t, err)
	if len(cases) != 1 || cases[0].Version != 4 || !slices.Equal(cases[0].Notes, []string{"first review", "second review"}) {
		t.Fatal("decision or note lost")
	}
}
