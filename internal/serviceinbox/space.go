package serviceinbox

import (
	"errors"
	"fmt"
	"time"
)

// A replacement journal can temporarily coexist with the committed file.
// Reserve room for one more full checkout after admitting a new message.
// This is a free-space check, never a guarantee against concurrent writers.
const (
	checkoutFloor = maxStateBytes + 64*1024
	receiveFloor  = 2 * checkoutFloor
)

var (
	ErrNoSpace      = errors.New("insufficient free space for a durable inbox update")
	ErrSpaceCheck   = errors.New("cannot measure free space for the private inbox")
	ErrUnreadLimit  = fmt.Errorf("%w (all items are unread)", ErrFull)
	ErrReceiptLimit = fmt.Errorf("%w (rotated receipt history is full)", ErrFull)
	errNoDiskStats  = errors.New("disk counters unsupported on this platform")
)

type Storage struct {
	JournalBytes  int        `json:"journal_bytes"`
	JournalLimit  int        `json:"journal_limit_bytes"`
	Available     *uint64    `json:"available_bytes"`
	ReceiveFloor  uint64     `json:"receive_floor_bytes"`
	CheckoutFloor uint64     `json:"checkout_floor_bytes"`
	ReceiveBlock  string     `json:"receive_block,omitempty"`
	CheckoutBlock string     `json:"checkout_block,omitempty"`
	NextExpiry    *time.Time `json:"next_receipt_expiry,omitempty"`
}

func spaceCheck(free uint64, err error, required uint64) error {
	switch {
	case errors.Is(err, errNoDiskStats):
		return nil
	case err != nil:
		return ErrSpaceCheck
	case free < required:
		return ErrNoSpace
	default:
		return nil
	}
}

func (b *Inbox) enoughSpace(required uint64) error {
	free, err := b.available(b.dir)
	return spaceCheck(free, err, required)
}

func storageReason(err error) string {
	switch err {
	case nil:
		return ""
	case ErrNoSpace:
		return "insufficient_space"
	case ErrSpaceCheck:
		return "space_check_failed"
	case ErrUnreadLimit:
		return "unread_limit"
	case ErrReceiptLimit:
		return "receipt_limit"
	case ErrFull:
		return "journal_limit"
	case ErrWrite:
		return "write_unconfirmed"
	default:
		return "storage_unavailable"
	}
}

func (b *Inbox) storage(j *journal, unread int) Storage {
	s := Storage{JournalBytes: j.size, JournalLimit: maxStateBytes, ReceiveFloor: receiveFloor, CheckoutFloor: checkoutFloor}
	available, err := b.available(b.dir)
	if err == nil {
		s.Available = &available
	}
	s.CheckoutBlock = storageReason(spaceCheck(available, err, checkoutFloor))
	s.ReceiveBlock = storageReason(spaceCheck(available, err, receiveFloor))
	for _, r := range j.Receipts {
		at := r.RotatedAt.Add(ReceiptLifetime)
		if s.NextExpiry == nil || at.Before(*s.NextExpiry) {
			s.NextExpiry = &at
		}
	}
	if s.ReceiveBlock == "" && len(j.Entries) >= MaxEntries {
		switch {
		case unread >= MaxEntries:
			s.ReceiveBlock = storageReason(ErrUnreadLimit)
		case len(j.Receipts) >= MaxReceipts && s.NextExpiry != nil && s.NextExpiry.After(b.now()):
			s.ReceiveBlock = storageReason(ErrReceiptLimit)
		}
	}
	return s
}
