package serviceinbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"bluesoc/internal/privatefs"
)

const (
	maxStateBytes = 2 << 20
	stateName     = "inbox.json"
)

type stored struct {
	Entry
	Digest string `json:"digest"`
}

type receipt struct {
	ID        string    `json:"delivery_id"`
	Digest    string    `json:"digest"`
	RotatedAt time.Time `json:"rotated_at"`
}

type journal struct {
	size     int       // size of the validated file, excluded from the serialized journal
	Version  int       `json:"version"`
	Target   Target    `json:"target"`
	Entries  []stored  `json:"entries"`
	Receipts []receipt `json:"receipts"`
	Expired  uint64    `json:"expired_receipts"`
	Checksum string    `json:"checksum,omitempty"`
}

type Inbox struct {
	dir       string
	target    Target
	now       func() time.Time
	available func(string) (uint64, error)
}

func validPath(dir string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) == dir && filepath.Dir(dir) != dir
}

// Init is one-shot. It never adopts, resets or overwrites an existing inbox.
// Move the entire private directory as one unit when migrating this recipient.
func Init(dir string, t Target) error {
	if !validPath(dir) || !validTarget(t) {
		return ErrConfig
	}
	if os.MkdirAll(filepath.Dir(dir), 0700) != nil {
		return ErrConfig
	}
	free, err := availableBytes(filepath.Dir(dir))
	if err := spaceCheck(free, err, receiveFloor); err != nil {
		return err
	}
	if privatefs.Mkdir(dir) != nil {
		return ErrConfig
	}
	j := journal{Version: 1, Target: t, Entries: []stored{}, Receipts: []receipt{}}
	return j.save(dir)
}

func inboxDirectory(dir string) (string, error) {
	if !validPath(dir) || privatefs.CheckDir(dir) != nil {
		return "", ErrConfig
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || privatefs.CheckDir(resolved) != nil {
		return "", ErrConfig
	}
	return resolved, nil
}

func Open(dir string) (*Inbox, error) {
	resolved, err := inboxDirectory(dir)
	if err != nil {
		return nil, err
	}
	b := &Inbox{dir: resolved, now: time.Now, available: availableBytes}
	err = b.access(false, func(j *journal) (bool, error) {
		b.target = j.Target
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Inbox) Target() Target { return b.target }

// The checksum detects torn or changed local state. It is not an identity
// check. Recipient configuration and the private directory remain trusted.
func (j journal) data() ([]byte, error) {
	j.Checksum = ""
	body, err := json.Marshal(j)
	if err != nil {
		return nil, ErrState
	}
	j.Checksum = fingerprint(body)
	return json.Marshal(j)
}

func (j *journal) save(dir string) error {
	data, err := j.data()
	if err != nil {
		return ErrState
	}
	if len(data) > maxStateBytes {
		return ErrFull
	}
	// Synchronize the new file, rename and synchronize the directory before
	// confirming any notification or checkout to the caller.
	if privatefs.WriteFile(filepath.Join(dir, stateName), data) != nil {
		return ErrWrite
	}
	return nil
}

func (j *journal) valid() bool {
	if j.Version != 1 || !validTarget(j.Target) || j.Entries == nil || j.Receipts == nil ||
		len(j.Entries) > MaxEntries || len(j.Receipts) > MaxReceipts {
		return false
	}
	seen := map[string]bool{}
	for _, m := range j.Entries {
		if !validDigest(m.ID) || !validDigest(m.Digest) || seen[m.ID] || m.ReceivedAt.IsZero() || m.CreatedAt.IsZero() ||
			m.Text == "" || (m.CheckedAt != nil && m.CheckedAt.IsZero()) {
			return false
		}
		seen[m.ID] = true
	}
	for _, r := range j.Receipts {
		if !validDigest(r.ID) || !validDigest(r.Digest) || seen[r.ID] || r.RotatedAt.IsZero() {
			return false
		}
		seen[r.ID] = true
	}
	return true
}

// Callers coordinate access to this bounded, atomically replaced file.
func readJournal(dir string) (*journal, error) {
	raw, err := privatefs.ReadFile(filepath.Join(dir, stateName), maxStateBytes)
	var j journal
	if err != nil || json.Unmarshal(raw, &j) != nil || !j.valid() {
		return nil, ErrState
	}
	expected, err := j.data()
	if err != nil || !bytes.Equal(raw, expected) {
		return nil, ErrState
	}
	j.size = len(raw)
	return &j, nil
}

func (b *Inbox) access(write bool, fn func(*journal) (bool, error)) error {
	lock := privatefs.TryLockShared
	if write {
		lock = privatefs.TryLock
	}
	f, err := lock(filepath.Join(b.dir, "state.lock"))
	if errors.Is(err, privatefs.ErrLockBusy) {
		return ErrBusy
	}
	if err != nil {
		return ErrState
	}
	defer f.Close()
	j, err := readJournal(b.dir)
	if err != nil || (b.target != (Target{}) && j.Target != b.target) {
		return ErrState
	}
	changed, err := fn(j)
	if err != nil || !changed {
		return err
	}
	if !write {
		return ErrState
	}
	return j.save(b.dir)
}

// Keep unread messages until the local operator checks them out. Only a
// checked item can be rotated. Its ID and content digest survive rotation
// for at least another 30 days. Backpressure beats discarding unread data.
func (j *journal) insert(row stored, now time.Time) (bool, error) {
	for _, m := range j.Entries {
		if m.ID == row.ID {
			if m.Digest != row.Digest {
				return false, ErrConflict
			}
			return false, nil
		}
	}
	for _, r := range j.Receipts {
		if r.ID == row.ID {
			if r.Digest != row.Digest {
				return false, ErrConflict
			}
			return false, nil
		}
	}
	n := len(j.Receipts)
	j.Receipts = slices.DeleteFunc(j.Receipts, func(r receipt) bool {
		return !r.RotatedAt.Add(ReceiptLifetime).After(now)
	})
	j.Expired += uint64(n - len(j.Receipts))
	if len(j.Entries) >= MaxEntries {
		i := slices.IndexFunc(j.Entries, func(m stored) bool { return m.CheckedAt != nil })
		if i < 0 {
			return false, ErrUnreadLimit
		}
		if len(j.Receipts) >= MaxReceipts {
			return false, ErrReceiptLimit
		}
		m := j.Entries[i]
		j.Receipts = append(j.Receipts, receipt{m.ID, m.Digest, now})
		j.Entries = slices.Delete(j.Entries, i, i+1)
	}
	row.ReceivedAt = now
	j.Entries = append(j.Entries, row)
	return true, nil
}

func (b *Inbox) Accept(key string, data []byte) (bool, error) {
	m, err := delivery(data, key, b.target)
	if err != nil {
		return false, err
	}
	created := false
	err = b.access(true, func(j *journal) (bool, error) {
		var insertErr error
		created, insertErr = j.insert(m, b.now().UTC())
		if insertErr == nil && created {
			insertErr = b.enoughSpace(receiveFloor)
		}
		return created, insertErr
	})
	return created && err == nil, err
}

type Status struct {
	Storage      Storage `json:"storage"`
	Target       Target  `json:"target"`
	Unread       int     `json:"unread"`
	Retained     int     `json:"retained"`
	Rotated      int     `json:"rotated_receipts"`
	Expired      uint64  `json:"expired_receipts"`
	EntryLimit   int     `json:"entry_limit"`
	ReceiptLimit int     `json:"receipt_limit"`
}

// List returns newest first. Limit zero requests the counters alone.
func (b *Inbox) List(limit int, includeRead bool) (Status, []Entry, error) {
	var result Status
	entries := []Entry{}
	if limit < 0 || limit > MaxEntries {
		return result, nil, ErrConfig
	}
	err := b.access(false, func(j *journal) (bool, error) {
		result = Status{Target: j.Target, Retained: len(j.Entries), Rotated: len(j.Receipts), Expired: j.Expired,
			EntryLimit: MaxEntries, ReceiptLimit: MaxReceipts}
		for i := len(j.Entries) - 1; i >= 0; i-- {
			record := j.Entries[i].Entry
			if record.CheckedAt == nil {
				result.Unread++
			} else if !includeRead {
				continue
			}
			if len(entries) < limit {
				entries = append(entries, record)
			}
		}
		result.Storage = b.storage(j, result.Unread)
		return false, nil
	})
	return result, entries, err
}

// Checkout changes only the local mailbox. It has no connection to the
// panel, analyst identity, notification acknowledgement or case workflow.
func (b *Inbox) Checkout(id string) (Entry, error) {
	entries, err := b.CheckoutMany([]string{id})
	if err != nil {
		return Entry{}, err
	}
	return entries[0], nil
}

const MaxCheckout = 20

var ErrSelection = errors.New("select one to twenty distinct retained delivery IDs")

// CheckoutMany checks every ID under one lock. A missing item, an invalid
// selection or insufficient space leaves the entire selection unchanged.
// Replay preserves previous marks, even when storage admits no new writes.
func (b *Inbox) CheckoutMany(ids []string) ([]Entry, error) {
	if len(ids) == 0 || len(ids) > MaxCheckout {
		return nil, ErrSelection
	}
	selected := make(map[string]int, len(ids))
	for i, id := range ids {
		if !validDigest(id) {
			return nil, ErrUnknown
		}
		if _, duplicate := selected[id]; duplicate {
			return nil, ErrSelection
		}
		selected[id] = i
	}
	result := make([]Entry, len(ids))
	err := b.access(true, func(j *journal) (bool, error) {
		items := make([]*Entry, len(ids))
		fresh := false
		for i := range j.Entries {
			item := &j.Entries[i].Entry
			if pos, ok := selected[item.ID]; ok {
				items[pos] = item
				fresh = fresh || item.CheckedAt == nil
			}
		}
		if slices.Contains(items, nil) {
			return false, ErrUnknown
		}
		if fresh {
			if err := b.enoughSpace(checkoutFloor); err != nil {
				return false, err
			}
		}
		at := b.now().UTC()
		for pos, item := range items {
			if item.CheckedAt == nil {
				stamp := at
				item.CheckedAt = &stamp
			}
			result[pos] = *item
		}
		return fresh, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
