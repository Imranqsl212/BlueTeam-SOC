//go:build unix

package serviceinbox

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"bluesoc/internal/privatefs"
)

var (
	ErrReceiptID = errors.New("use one complete 64-character lowercase hexadecimal delivery ID")
	ErrNoReceipt = errors.New("delivery unconfirmed, no retained entry or rotation record for this ID here. Check the original inbox and sender before repeating")
)

// ReceiptStatus describes evidence still present in one local journal. It
// cannot establish that a sender received an HTTP reply or a person read it.
type ReceiptStatus struct {
	ID             string     `json:"delivery_id"`
	State          string     `json:"state"`
	ReceivedAt     *time.Time `json:"received_at,omitempty"`
	CheckedAt      *time.Time `json:"checked_at,omitempty"`
	RotatedAt      *time.Time `json:"rotated_at,omitempty"`
	EarliestExpiry *time.Time `json:"earliest_expiry,omitempty"`
}

// LookupReceipt does not open the inbox for normal operation. Even its
// shared lock must use an existing read-only descriptor. It never creates
// a lock file, removes an expired entry or contacts a listener.
func LookupReceipt(dir, id string) (ReceiptStatus, error) {
	if !validDigest(id) {
		return ReceiptStatus{}, ErrReceiptID
	}
	resolved, err := inboxDirectory(dir)
	if err != nil {
		return ReceiptStatus{}, err
	}
	j, err := receiptSnapshot(resolved)
	if err != nil {
		return ReceiptStatus{}, err
	}
	for _, m := range j.Entries {
		if m.ID == id {
			return ReceiptStatus{ID: id, State: "retained", ReceivedAt: &m.ReceivedAt, CheckedAt: m.CheckedAt}, nil
		}
	}
	for _, r := range j.Receipts {
		if r.ID == id {
			expiry := r.RotatedAt.Add(ReceiptLifetime)
			return ReceiptStatus{ID: id, State: "rotated", RotatedAt: &r.RotatedAt, EarliestExpiry: &expiry}, nil
		}
	}
	return ReceiptStatus{}, ErrNoReceipt
}

func receiptSnapshot(dir string) (*journal, error) {
	path := filepath.Join(dir, "state.lock")
	f, err := privatefs.OpenRead(path)
	if os.IsNotExist(err) {
		// A fresh init has a complete journal and no lock. If a normal
		// reader or writer just opened it, ask for a fresh lookup.
		j, err := readJournal(dir)
		if err != nil {
			return nil, err
		}
		if !os.IsNotExist(privatefs.CheckFile(path)) {
			return nil, ErrBusy
		}
		return j, nil
	}
	if err != nil {
		return nil, ErrState
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, privatefs.ErrLockBusy) {
			return nil, ErrBusy
		}
		return nil, ErrState
	}
	return readJournal(dir)
}
