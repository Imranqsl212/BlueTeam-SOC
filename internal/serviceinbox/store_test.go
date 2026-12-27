package serviceinbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
)

var epoch = time.Date(2026, 1, 2, 3, 4, 5, 654321000, time.UTC)

func configured() Target {
	return Target{Workspace: "svc-site", Service: "site", ID: "duty", Port: 18410, Channel: "webhook"}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) *Inbox {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inbox")
	must(t, Init(path, configured()))
	b, err := Open(path)
	must(t, err)
	b.now = func() time.Time { return epoch }
	return b
}

func key(n int) string { return fmt.Sprintf("%064x", n) }

func body(n int) []byte {
	data, _ := json.Marshal(map[string]any{
		"version": 1, "delivery_id": key(n), "workspace": "svc-site", "service": "site", "receiver": "duty",
		"kind": "test", "severity": "low", "case_id": "", "rule": "", "route": "",
		"created_at": epoch.Add(-time.Minute).Format(time.RFC3339Nano),
		"summary":    "Blue SOC notification channel test. No incident or action was created.",
	})
	return data
}

func TestPrivateInboxRestartCheckoutAndReplay(t *testing.T) {
	b := fixture(t)
	if err := Init(b.dir, configured()); !errors.Is(err, ErrConfig) {
		t.Fatal("existing mailbox reused", err)
	}
	for i := 1; i <= 3; i++ {
		fresh, err := b.Accept(key(i), body(i))
		if !fresh || err != nil {
			t.Fatal(i, fresh, err)
		}
	}
	if err := privatefs.CheckFile(filepath.Join(b.dir, stateName)); err != nil {
		t.Fatal(err)
	}
	box, err := Open(b.dir)
	must(t, err)
	if box.Target() != configured() {
		t.Fatal("binding changed")
	}
	fresh, err := box.Accept(key(2), body(2))
	if fresh || err != nil {
		t.Fatal(fresh, err)
	}
	status, notes, err := box.List(2, false)
	must(t, err)
	if status.Unread != 3 || status.Retained != 3 || len(notes) != 2 || notes[0].ID != key(3) || notes[1].ID != key(2) ||
		!notes[0].ReceivedAt.Equal(epoch) || notes[0].CheckedAt != nil {
		t.Fatal(status, notes)
	}
	entry, err := b.Checkout(key(2))
	must(t, err)
	if entry.CheckedAt == nil || !entry.CheckedAt.Equal(epoch) {
		t.Fatal(entry)
	}
	repeated, err := box.Checkout(key(2))
	must(t, err)
	if repeated.CheckedAt == nil || !repeated.CheckedAt.Equal(*entry.CheckedAt) {
		t.Fatal("checkout time changed")
	}
	status, notes, err = box.List(MaxEntries, false)
	must(t, err)
	if status.Unread != 2 || len(notes) != 2 || notes[1].ID != key(1) {
		t.Fatal(status, notes)
	}
	if _, notes, err = box.List(MaxEntries, true); err != nil || len(notes) != 3 {
		t.Fatal(notes, err)
	}
	if _, err = box.Checkout(key(99)); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
}

func TestBindingBodyAndIdentityMustAgree(t *testing.T) {
	b := fixture(t)
	for _, change := range [][2]string{{"svc-site", "svc-other"}, {`:"site"`, `:"other"`}, {"duty", "backup"}} {
		raw := bytes.Replace(body(1), []byte(change[0]), []byte(change[1]), 1)
		if fresh, err := b.Accept(key(1), raw); fresh || !errors.Is(err, ErrRecipient) {
			t.Fatal(change, err)
		}
	}
	raw := body(1)
	for _, bad := range [][]byte{
		body(2), nil, bytes.Repeat([]byte{'x'}, maxMessage+1),
		append([]byte(`{"kind":"test",`), raw[1:]...),
		append([]byte(`{"received_at":"2026-01-01T00:00:00Z",`), raw[1:]...),
		bytes.Replace(raw, []byte("notification channel test"), []byte("recipient note"), 1),
		bytes.Replace(raw, []byte(`"route":""`), []byte(`"route":null`), 1),
	} {
		if fresh, err := b.Accept(key(1), bad); fresh || !errors.Is(err, ErrMessage) {
			t.Fatal(err)
		}
	}
	stats, _, err := b.List(0, false)
	must(t, err)
	if stats.Retained != 0 {
		t.Fatal(stats)
	}
	_, err = b.Accept(key(1), raw)
	must(t, err)
	edited := bytes.Replace(raw, []byte("2026-01-02"), []byte("2026-01-03"), 1)
	if fresh, err := b.Accept(key(1), edited); fresh || !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestFullInboxProtectsUnreadAndRetainsReceiptsAcrossRotation(t *testing.T) {
	b := fixture(t)
	must(t, b.access(true, func(j *journal) (bool, error) {
		for n := 1; n <= MaxEntries; n++ {
			entry, err := delivery(body(n), key(n), j.Target)
			must(t, err)
			fresh, err := j.insert(entry, epoch)
			if !fresh || err != nil {
				t.Fatal(n, fresh, err)
			}
		}
		return true, nil
	}))
	old, err := os.ReadFile(filepath.Join(b.dir, stateName))
	must(t, err)
	add := MaxEntries + 1
	if fresh, err := b.Accept(key(add), body(add)); fresh || !errors.Is(err, ErrFull) {
		t.Fatal(fresh, err)
	}
	current, err := os.ReadFile(filepath.Join(b.dir, stateName))
	must(t, err)
	if !bytes.Equal(old, current) {
		t.Fatal("overflow changed retained messages")
	}
	if _, err = b.Checkout(key(12)); err != nil {
		t.Fatal(err)
	}
	if fresh, err := b.Accept(key(add), body(add)); !fresh || err != nil {
		t.Fatal(fresh, err)
	}
	b, err = Open(b.dir)
	must(t, err)
	b.now = func() time.Time { return epoch.Add(24 * time.Hour) }
	if fresh, err := b.Accept(key(12), body(12)); fresh || err != nil {
		t.Fatal("rotated receipt duplicated", fresh, err)
	}
	edited := bytes.Replace(body(12), []byte("2026-01-02"), []byte("2026-01-03"), 1)
	if _, err = b.Accept(key(12), edited); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	stats, all, err := b.List(MaxEntries, true)
	must(t, err)
	if stats.Rotated != 1 || stats.Unread != MaxEntries || stats.Expired != 0 || len(all) != MaxEntries ||
		all[len(all)-1].ID != key(1) || all[0].ID != key(add) {
		t.Fatal(stats)
	}
	if _, err = b.Checkout(key(12)); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if _, err = b.CheckoutMany([]string{key(3), key(12)}); !errors.Is(err, ErrUnknown) {
		t.Fatal("rotated receipt cannot be checked again")
	}
	status, _, err := b.List(0, false)
	must(t, err)
	if status.Unread != MaxEntries {
		t.Fatal("rotated selection partially changed unread items")
	}
	b.now = func() time.Time { return epoch.Add(ReceiptLifetime) }
	_, err = b.Checkout(key(1))
	must(t, err)
	_, err = b.Accept(key(add+1), body(add+1))
	must(t, err)
	stats, _, err = b.List(0, false)
	must(t, err)
	if stats.Expired != 1 || stats.Rotated != 1 || stats.Unread != MaxEntries {
		t.Fatal(stats)
	}
}

func TestReceiptCapAndSnapshotLimit(t *testing.T) {
	j := journal{Version: 1, Target: configured(), Receipts: []receipt{}, Entries: []stored{}}
	for n := 0; n < MaxReceipts; n++ {
		j.Receipts = append(j.Receipts, receipt{key(n), key(0), epoch})
	}
	for n := 0; n < MaxEntries; n++ {
		m := stored{Digest: key(1), Entry: Entry{ID: key(MaxReceipts + n), Text: strings.Repeat("a", 640), ReceivedAt: epoch, CreatedAt: epoch, CheckedAt: &epoch}}
		j.Entries = append(j.Entries, m)
	}
	raw, err := j.data()
	must(t, err)
	if len(raw) >= maxStateBytes || !j.valid() {
		t.Fatal("maximum journal does not fit", len(raw))
	}
	t.Logf("capacity fixture %d bytes, %d entries, %d retained delivery IDs", len(raw), len(j.Entries), len(j.Receipts))
	n := MaxEntries + MaxReceipts
	next, err := delivery(body(n), key(n), j.Target)
	must(t, err)
	if _, err = j.insert(next, epoch); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	if _, err = j.insert(next, epoch.Add(ReceiptLifetime)); err != nil {
		t.Fatal(err)
	}
	if j.Expired != MaxReceipts || len(j.Receipts) != 1 || len(j.Entries) != MaxEntries {
		t.Fatal("receipt pruning")
	}
}

func TestInterruptedWriteAndBadStateAreVisible(t *testing.T) {
	b := fixture(t)
	lock, err := privatefs.TryLock(filepath.Join(b.dir, "state.lock"))
	must(t, err)
	if _, err = b.Accept(key(1), body(1)); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	must(t, lock.Close())
	_, err = b.Accept(key(1), body(1))
	must(t, err)
	path := filepath.Join(b.dir, stateName)
	old, err := os.ReadFile(path)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(b.dir, ".pending-interrupted"), old[:len(old)/2], 0600))
	restarted, err := Open(b.dir)
	must(t, err)
	if fresh, err := restarted.Accept(key(1), body(1)); err != nil || fresh {
		t.Fatal("ignored committed file", err)
	}
	for _, damaged := range [][]byte{old[:len(old)/2], bytes.Replace(old, []byte("duty"), []byte("backup"), 1)} {
		must(t, os.WriteFile(path, damaged, 0600))
		if _, err := Open(b.dir); !errors.Is(err, ErrState) {
			t.Fatal(err)
		}
		if _, err = b.Accept(key(2), body(2)); !errors.Is(err, ErrState) {
			t.Fatal(err)
		}
		current, err := os.ReadFile(path)
		must(t, err)
		if !bytes.Equal(damaged, current) {
			t.Fatal("unexpected state replacement")
		}
	}
}
