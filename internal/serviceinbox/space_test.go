package serviceinbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAdmissionReservesCheckoutAndPreservesReceiptsAtZero(t *testing.T) {
	b := fixture(t)
	free := uint64(receiveFloor)
	var probeErr error
	b.available = func(dir string) (uint64, error) {
		if dir != b.dir {
			t.Fatal("wrong filesystem")
		}
		return free, probeErr
	}
	check := func(receive, checkout string) {
		t.Helper()
		s, _, err := b.List(0, false)
		must(t, err)
		d := s.Storage
		if d.ReceiveBlock != receive || d.CheckoutBlock != checkout || d.JournalBytes <= 0 ||
			d.JournalLimit != maxStateBytes || d.ReceiveFloor != 2*d.CheckoutFloor || d.CheckoutFloor <= maxStateBytes {
			t.Fatal("unexpected admission status", d)
		}
		if probeErr == nil && (d.Available == nil || *d.Available != free) || probeErr != nil && d.Available != nil {
			t.Fatal("incorrect available byte count")
		}
	}
	check("", "")
	ok, err := b.Accept(key(1), body(1))
	must(t, err)
	if !ok {
		t.Fatal("expected admission at the exact threshold")
	}
	free = receiveFloor - 1
	check("insufficient_space", "")
	if fresh, err := b.Accept(key(2), body(2)); fresh || !errors.Is(err, ErrNoSpace) {
		t.Fatal(fresh, err)
	}
	free = checkoutFloor
	checked, err := b.Checkout(key(1))
	must(t, err)
	if checked.CheckedAt == nil {
		t.Fatal("lost checkout reserve")
	}
	free = receiveFloor
	_, err = b.Accept(key(2), body(2))
	must(t, err)
	file := filepath.Join(b.dir, stateName)
	old, err := os.ReadFile(file)
	must(t, err)
	for _, left := range []uint64{checkoutFloor - 1, 0} {
		free = left
		check("insufficient_space", "insufficient_space")
		if fresh, err := b.Accept(key(3), body(3)); fresh || !errors.Is(err, ErrNoSpace) {
			t.Fatal(fresh, err)
		}
		if _, err := b.Checkout(key(2)); !errors.Is(err, ErrNoSpace) {
			t.Fatal(err)
		}
		if fresh, err := b.Accept(key(1), body(1)); fresh || err != nil {
			t.Fatal("committed receipt needs no write", fresh, err)
		}
		seen, err := b.Checkout(key(1))
		must(t, err)
		if seen.CheckedAt == nil || !seen.CheckedAt.Equal(*checked.CheckedAt) {
			t.Fatal("checkout changed")
		}
	}
	probeErr = errors.New("probe unavailable")
	check("space_check_failed", "space_check_failed")
	if _, err := b.Accept(key(3), body(3)); !errors.Is(err, ErrSpaceCheck) {
		t.Fatal(err)
	}
	if _, err := b.Checkout(key(2)); !errors.Is(err, ErrSpaceCheck) {
		t.Fatal(err)
	}
	current, err := os.ReadFile(file)
	must(t, err)
	if !bytes.Equal(old, current) {
		t.Fatal("a refused update changed committed state")
	}
	free, probeErr = receiveFloor, nil
	check("", "")
	ok, err = b.Accept(key(3), body(3))
	must(t, err)
	if !ok {
		t.Fatal("message not accepted after storage recovered")
	}
}

func TestStorageReplyNamesTheBlockWithoutLocalDetails(t *testing.T) {
	b := fixture(t)
	probe := error(nil)
	b.available = func(string) (uint64, error) { return 0, probe }
	for _, reason := range []string{"insufficient_space", "space_check_failed"} {
		r := httptest.NewRequest(http.MethodPost, "/notify", bytes.NewReader(body(1)))
		r.RemoteAddr = "127.0.0.1:12349"
		r.Host = b.address()
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key(1))
		w := httptest.NewRecorder()
		b.receive(w, r)
		var response reply
		must(t, json.Unmarshal(w.Body.Bytes(), &response))
		if w.Code != 507 || response.Accepted || response.Duplicate || response.Reason != reason ||
			bytes.Contains(w.Body.Bytes(), []byte(b.dir)) {
			t.Fatal(w.Code, response)
		}
		probe = errors.New("temporary probe error")
	}
}

func TestStatusExplainsRotationAndNextReceiptExpiry(t *testing.T) {
	b := fixture(t)
	b.available = func(string) (uint64, error) { return receiveFloor, nil }
	j := journal{Entries: make([]stored, MaxEntries), Receipts: make([]receipt, MaxReceipts)}
	for i := range j.Receipts {
		j.Receipts[i].RotatedAt = epoch.Add(24 * time.Hour)
	}
	j.Receipts[len(j.Receipts)-1].RotatedAt = epoch
	if s := b.storage(&j, MaxEntries); s.ReceiveBlock != "unread_limit" {
		t.Fatal(s)
	}
	if s := b.storage(&j, MaxEntries-1); s.ReceiveBlock != "receipt_limit" || s.NextExpiry == nil ||
		!s.NextExpiry.Equal(epoch.Add(ReceiptLifetime)) {
		t.Fatal(s)
	}
	b.now = func() time.Time { return epoch.Add(ReceiptLifetime) }
	if s := b.storage(&j, MaxEntries-1); s.ReceiveBlock != "" {
		t.Fatal("expiry is processed on the next new receipt", s)
	}
}
