package serviceinbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/servicenotify"
)

func TestCheckoutRequiresTheWholeSelectedBatch(t *testing.T) {
	box := fixture(t)
	ids := make([]string, MaxCheckout+1)
	for i := range ids {
		ids[i] = key(i + 1)
		if fresh, err := box.Accept(ids[i], body(i+1)); !fresh || err != nil {
			t.Fatal("could not seed inbox", err)
		}
	}
	one, err := box.Checkout(ids[0])
	must(t, err)
	if one.CheckedAt == nil {
		t.Fatal("missing initial read")
	}
	box.now = func() time.Time { return epoch.Add(time.Hour) }
	committed := func() []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(box.dir, stateName))
		must(t, err)
		return data
	}
	before := committed()
	for _, tt := range []struct {
		selection []string
		want      error
	}{
		{nil, ErrSelection},
		{ids, ErrSelection},
		{[]string{ids[1], ids[1]}, ErrSelection},
		{[]string{ids[1], "other"}, ErrUnknown},
		{[]string{ids[1], key(99)}, ErrUnknown},
		{[]string{ids[1], ids[0], ""}, ErrUnknown},
	} {
		if data, err := box.CheckoutMany(tt.selection); !errors.Is(err, tt.want) || data != nil {
			t.Fatal("invalid selection returned success", err)
		}
		if !bytes.Equal(before, committed()) {
			t.Fatal("invalid selection changed an entry")
		}
	}
	selection := slices.Clone(ids[:MaxCheckout])
	slices.Reverse(selection)
	box.available = func(string) (uint64, error) { return checkoutFloor - 1, nil }
	if result, err := box.CheckoutMany(selection); !errors.Is(err, ErrNoSpace) || result != nil || !bytes.Equal(before, committed()) {
		t.Fatal("pressure changed a partial selection", err)
	}
	path := filepath.Join(box.dir, "state.lock")
	lock, err := privatefs.TryLock(path)
	must(t, err)
	if _, err := box.CheckoutMany(selection); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	must(t, lock.Close())
	if !bytes.Equal(before, committed()) {
		t.Fatal("busy checkout changed state")
	}
	measurements := 0
	box.available = func(string) (uint64, error) { measurements++; return checkoutFloor, nil }
	entries, err := box.CheckoutMany(selection)
	must(t, err)
	if len(entries) != MaxCheckout || measurements != 1 {
		t.Fatal("expected one batch and one capacity check")
	}
	for i, r := range entries {
		want := epoch.Add(time.Hour)
		if r.ID == one.ID {
			want = *one.CheckedAt
		}
		if r.ID != selection[i] || r.CheckedAt == nil || !r.CheckedAt.Equal(want) {
			t.Fatal("order, existing time or shared checkout time changed", i)
		}
	}
	// The returned timestamps are independent values.
	*entries[0].CheckedAt = epoch
	if entries[1].CheckedAt.Equal(epoch) {
		t.Fatal("timestamps share caller-owned storage")
	}
	after := committed()
	if bytes.Equal(before, after) {
		t.Fatal("new marks were not committed")
	}
	box, err = Open(box.dir)
	must(t, err)
	box.available = func(string) (uint64, error) { return 0, nil }
	again, err := box.CheckoutMany(selection)
	must(t, err)
	if !bytes.Equal(after, committed()) || len(again) != len(entries) || !again[0].CheckedAt.Equal(epoch.Add(time.Hour)) {
		t.Fatal("replay rewrote checked entries")
	}
	status, unread, err := box.List(MaxEntries, false)
	must(t, err)
	if status.Unread != 1 || len(unread) != 1 || unread[0].ID != ids[MaxCheckout] {
		t.Fatal("unselected receipt was checked")
	}
}

func TestReceiverCheckRequiresItsOwnJournalAndRunningListener(t *testing.T) {
	b := fixture(t)
	path := filepath.Join(b.dir, "serve.lock")
	if _, err := b.SendTest(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("check created a listener lock")
	}
	f, err := privatefs.TryLock(path)
	must(t, err)
	must(t, f.Close())
	if _, err := b.SendTest(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.SendTest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	id, raw, err := servicenotify.NewLocalCheck(b.Target())
	must(t, err)
	if _, err = b.verifyCheck(id, raw); !errors.Is(err, ErrUnconfirmed) {
		t.Fatal("accepted a missing local receipt")
	}
	if fresh, err := b.Accept(id, raw); !fresh || err != nil {
		t.Fatal(err)
	}
	if _, err = b.verifyCheck(id, append(raw, ' ')); !errors.Is(err, ErrUnconfirmed) {
		t.Fatal("accepted different bytes")
	}
	entry, err := b.verifyCheck(id, raw)
	must(t, err)
	if entry.ID != id || entry.Kind != "test" || entry.Severity != "low" || entry.CaseID != "" || entry.CheckedAt != nil ||
		!strings.Contains(entry.Text, "No incident or action was created.") {
		t.Fatal("unexpected local receipt")
	}
}

func TestCheckRepliesExplainRefusalsWithoutServerText(t *testing.T) {
	for _, tt := range []struct {
		status int
		reason string
		want   error
	}{
		{202, "", nil},
		{200, "", ErrUnconfirmed},
		{503, "busy", ErrBusy},
		{507, "insufficient_space", ErrNoSpace},
		{507, "space_check_failed", ErrSpaceCheck},
		{507, "unread_limit", ErrUnreadLimit},
		{507, "receipt_limit", ErrReceiptLimit},
		{507, "journal_limit", ErrFull},
		{507, "write_unconfirmed", ErrWrite},
		{507, "different implementation", ErrWrite},
		{409, "delivery_conflict", ErrUnconfirmed},
	} {
		w := httptest.NewRecorder()
		respond(w, tt.status, tt.reason)
		resp := w.Result()
		got := checkReply(resp)
		resp.Body.Close()
		if got != tt.want {
			t.Fatalf("status %d returned %v, expected %v", tt.status, got, tt.want)
		}
	}
	for _, raw := range []string{"", "{}", strings.Repeat(" ", 1024) + "{\"accepted\":true}"} {
		response := http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(raw))}
		if err := checkReply(&response); !errors.Is(err, ErrUnconfirmed) {
			t.Fatal("unusable receipt confirmed")
		}
	}
}
