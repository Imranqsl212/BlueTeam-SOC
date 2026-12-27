//go:build unix

package serviceinbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
)

func lookup(t *testing.T, dir, id string, want error) ReceiptStatus {
	t.Helper()
	got, err := LookupReceipt(dir, id)
	if !errors.Is(err, want) || (want != nil && got != (ReceiptStatus{})) {
		t.Fatalf("expected %v, got %v, state %q", want, err, got.State)
	}
	return got
}

func checkReceiptFields(t *testing.T, info ReceiptStatus, fields map[string]string) {
	t.Helper()
	raw, err := json.Marshal(info)
	must(t, err)
	var got map[string]string
	must(t, json.Unmarshal(raw, &got))
	if !reflect.DeepEqual(got, fields) {
		t.Fatal("unexpected receipt fields or values")
	}
}

func TestReceiptLookupAcrossRotationAndExpiry(t *testing.T) {
	b := fixture(t)
	must(t, b.access(true, func(j *journal) (bool, error) {
		for n := 1; n <= MaxEntries; n++ {
			row, err := delivery(body(n), key(n), j.Target)
			must(t, err)
			_, err = j.insert(row, epoch)
			must(t, err)
		}
		return true, nil
	}))

	// The first item is outside the default list. Existing read marks and
	// even a future cleanup deadline must survive an inspection.
	id := key(1)
	fields := map[string]string{"delivery_id": id, "state": "retained", "received_at": epoch.Format(time.RFC3339Nano)}
	checkReceiptFields(t, lookup(t, b.dir, id, nil), fields)
	checked := epoch.Add(time.Hour)
	b.now = func() time.Time { return checked }
	_, err := b.Checkout(id)
	must(t, err)
	fields["checked_at"] = checked.Format(time.RFC3339Nano)
	checkReceiptFields(t, lookup(t, b.dir, id, nil), fields)
	rotated := checked.Add(2 * time.Hour)
	b.now = func() time.Time { return rotated }
	_, err = b.Accept(key(MaxEntries+1), body(MaxEntries+1))
	must(t, err)
	expires := rotated.Add(ReceiptLifetime)
	fields = map[string]string{
		"state": "rotated", "delivery_id": id, "rotated_at": rotated.Format(time.RFC3339Nano),
		"earliest_expiry": expires.Format(time.RFC3339Nano),
	}
	checkReceiptFields(t, lookup(t, b.dir, id, nil), fields)
	b, err = Open(b.dir)
	must(t, err)
	b.now = func() time.Time { return expires }
	checkReceiptFields(t, lookup(t, b.dir, id, nil), fields)
	if fresh, err := b.Accept(id, body(1)); err != nil || fresh {
		t.Fatal("inspection removed the retained duplicate check", err)
	}
	_, err = b.Checkout(key(2))
	must(t, err)
	_, err = b.Accept(key(MaxEntries+2), body(MaxEntries+2))
	must(t, err)
	lookup(t, b.dir, id, ErrNoReceipt)
	if got := lookup(t, b.dir, key(2), nil); got.State != "rotated" {
		t.Fatal("the new rotation record is absent")
	}
}

func TestReceiptDoesNotCreateState(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Inbox #1 + test")
	id := key(42)
	lookup(t, dir, id, ErrConfig)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("missing inbox was created")
	}
	must(t, Init(dir, configured()))
	onlyJournal := func() {
		t.Helper()
		items, err := os.ReadDir(dir)
		must(t, err)
		if len(items) != 1 || items[0].Name() != stateName {
			t.Fatal("receipt lookup created auxiliary files")
		}
	}
	onlyJournal()
	lookup(t, dir, id, ErrNoReceipt)
	for _, invalid := range []string{"", id[:63], id + "0", strings.Repeat("G", 64), strings.Repeat("A", 64)} {
		lookup(t, dir, invalid, ErrReceiptID)
	}
	onlyJournal()
	lookup(t, "relative", id, ErrConfig)
	lookup(t, dir+"/", id, ErrConfig)
	link := filepath.Join(root, "alternate")
	must(t, os.Symlink(dir, link))
	lookup(t, link, id, ErrConfig)
	onlyJournal()
	path := filepath.Join(dir, stateName)
	bad := []byte("{")
	must(t, os.WriteFile(path, bad, 0600))
	lookup(t, dir, id, ErrState)
	got, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(bad, got) {
		t.Fatal("lookup changed unreadable state")
	}
	onlyJournal()
	must(t, os.Remove(path))
	lookup(t, dir, id, ErrState)
	empty, err := os.ReadDir(dir)
	must(t, err)
	if len(empty) != 0 {
		t.Fatal("empty inbox directory was modified")
	}
}

func TestReceiptOnAnUnopenedJournalCopy(t *testing.T) {
	source := fixture(t)
	id := key(84)
	_, err := source.Accept(id, body(84))
	must(t, err)
	data, err := os.ReadFile(filepath.Join(source.dir, stateName))
	must(t, err)
	dir := filepath.Join(t.TempDir(), "Copy (1) #checked")
	must(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, stateName)
	must(t, os.WriteFile(path, data, 0400))
	t.Cleanup(func() { must(t, os.Chmod(dir, 0700)) })
	must(t, os.Chmod(dir, 0500))
	checkReceiptFields(t, lookup(t, dir, id, nil), map[string]string{
		"state": "retained", "delivery_id": id, "received_at": epoch.Format(time.RFC3339Nano),
	})
	after, err := os.ReadFile(path)
	must(t, err)
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 1 || files[0].Name() != stateName || !bytes.Equal(after, data) {
		t.Fatal("inspecting a restored journal created or modified state")
	}
}

func TestReceiptUsesReadOnlyHandlesAndHonorsWriters(t *testing.T) {
	b := fixture(t)
	_, err := b.Accept(key(1), body(1))
	must(t, err)
	file := filepath.Join(b.dir, stateName)
	path := filepath.Join(b.dir, "state.lock")
	lock, err := privatefs.TryLock(path)
	must(t, err)
	lookup(t, b.dir, key(1), ErrBusy)
	must(t, lock.Close())
	original, err := os.ReadFile(file)
	must(t, err)
	before, err := os.Stat(file)
	must(t, err)
	t.Cleanup(func() { must(t, os.Chmod(b.dir, 0700)) })
	must(t, os.Chmod(file, 0400))
	must(t, os.Chmod(path, 0400))
	must(t, os.Chmod(b.dir, 0500))
	checkReceiptFields(t, lookup(t, b.dir, key(1), nil), map[string]string{
		"state": "retained", "delivery_id": key(1), "received_at": epoch.Format(time.RFC3339Nano),
	})
	lookup(t, b.dir, key(2), ErrNoReceipt)
	if os.Geteuid() != 0 {
		// An inaccessible parent cannot disclose even a previously seen ID.
		must(t, os.Chmod(b.dir, 0000))
		lookup(t, b.dir, key(1), ErrState)
		must(t, os.Chmod(b.dir, 0500))
		must(t, os.Chmod(path, 0000))
		lookup(t, b.dir, key(1), ErrState)
		must(t, os.Chmod(path, 0400))
		must(t, os.Chmod(file, 0000))
		lookup(t, b.dir, key(1), ErrState)
		must(t, os.Chmod(file, 0400))
	}
	got, err := os.ReadFile(file)
	must(t, err)
	after, err := os.Stat(file)
	must(t, err)
	if !bytes.Equal(got, original) || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) ||
		after.Mode().Perm() != 0400 {
		t.Fatal("receipt lookup altered the original file")
	}
}
