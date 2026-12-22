package team

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/ingesttrace"
)

func TestLivePageThroughBounds(t *testing.T) {
	const w = liveTestWorkspace
	for _, test := range []struct {
		workspace   string
		after, head int64
		limit       int
		want        error
	}{
		{"demo", 0, 0, 1, ErrInvalid},
		{w, -1, 1, 1, ErrInvalid},
		{w, 0, -1, 1, ErrInvalid},
		{w, 0, 1, 0, ErrInvalid},
		{w, 0, 1, 257, ErrInvalid},
		{w, 2, 1, 1, ErrStale},
	} {
		if _, err := LivePageThrough(t.Context(), nil, test.workspace, test.after, test.head, test.limit); err != test.want {
			t.Errorf("bounds %+v returned %v", test, err)
		}
	}
	empty, err := LivePageThrough(t.Context(), nil, w, 1, 1, 256)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatal("expected an empty page at the committed position", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := LivePageThrough(ctx, nil, w, 0, 1, 1); err != context.Canceled {
		t.Fatal("canceled read returned", err)
	}
}

func TestLivePageThroughCommittedPrefix(t *testing.T) {
	ctx, writer, reader := liveTestClients(t)
	reader.SetMaxOpenConns(1)
	const w, d = liveTestWorkspace, liveTestDevice
	check(t, BindLive(ctx, writer, w, liveTestAuthority, liveTestRules))
	rows := make([]LiveRow, 258)
	for i := range rows {
		rows[i] = liveEvent(t, d, i+1, 1000+i)
	}
	_, err := AppendLive(ctx, writer, w, d, rows[:256])
	check(t, err)
	receipt, err := AppendLive(ctx, writer, w, d, rows[256:257])
	check(t, err)
	trace := new(liveTrace)
	ctx = ingesttrace.With(ctx, trace)
	verify := func(want ...ingesttrace.Phase) {
		t.Helper()
		if trace.unbalanced || len(trace.open) != 0 || !slices.Equal(trace.starts, want) || reader.Stats().InUse != 0 {
			t.Fatalf("got phases %v, open %v, connections %d", trace.starts, trace.open, reader.Stats().InUse)
		}
		*trace = liveTrace{}
	}
	first, err := LivePageThrough(ctx, reader, w, 0, receipt.Position, 256)
	check(t, err)
	verify(ingesttrace.PageCheckout, ingesttrace.PageQuery)
	if len(first) != 256 {
		t.Fatal("incomplete first page")
	}
	for i, r := range first {
		if r.Position != int64(i+1) || r.Device != d || r.ID != rows[i].ID || !bytes.Equal(r.Raw, rows[i].Raw) {
			t.Fatalf("wrong record at position %d", i+1)
		}
	}
	// A second client appends between pages. Only an unpinned read may
	// include its extra row, even though both reads request 256 rows.
	_, err = AppendLive(t.Context(), writer, w, d, rows[257:])
	check(t, err)
	tail, err := LivePageThrough(ctx, reader, w, 256, receipt.Position, 256)
	check(t, err)
	verify(ingesttrace.PageCheckout, ingesttrace.PageQuery)
	current, err := LivePage(ctx, reader, w, 256, 256)
	check(t, err)
	verify(ingesttrace.PageHeadCheckout, ingesttrace.PageHeadQuery, ingesttrace.PageCheckout, ingesttrace.PageQuery)
	if len(tail) != 1 || len(current) != 2 || !reflect.DeepEqual(tail[0], current[0]) ||
		tail[0].ID != rows[256].ID || current[1].ID != rows[257].ID {
		t.Fatal("page crossed its committed position or lost evidence")
	}
}

func TestLivePageThroughRejectsDamagedPrefix(t *testing.T) {
	ctx, writer, reader := liveTestClients(t)
	const w, d = liveTestWorkspace, liveTestDevice
	// Model a damaged restore in the disposable database. The reader must
	// detect a bad digest independently of the normal table constraint.
	_, err := writer.ExecContext(ctx, strings.Replace(liveSchema, " CHECK (digest=sha256(raw))", "", 1))
	check(t, err)
	check(t, BindLive(ctx, writer, w, liveTestAuthority, liveTestRules))
	receipt, err := AppendLive(ctx, writer, w, d, []LiveRow{liveEvent(t, d, 1, 1000), liveEvent(t, d, 2, 2000)})
	check(t, err)
	for _, statement := range []string{
		"UPDATE bluesoc_live.events SET digest=sha256('damaged'::bytea) WHERE workspace=$1 AND position=2",
		"DELETE FROM bluesoc_live.events WHERE workspace=$1 AND position=2",
	} {
		_, err = writer.ExecContext(ctx, statement, w)
		check(t, err)
		if got, err := LivePageThrough(ctx, reader, w, 0, receipt.Position, 256); err != ErrStore || got != nil {
			t.Fatalf("damaged prefix returned %d records and %v", len(got), err)
		}
	}
}
