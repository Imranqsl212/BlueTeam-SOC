//go:build linux && cgo && bluesoc_inbox_lab

package serviceinbox_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/serviceinbox"
	"bluesoc/internal/servicenotify"
)

// Reserve bytes only inside the offline verifier's small, dedicated tmpfs.
// In particular, never fill the volume hosting the worker or its SQLite DB.
func reduceReceiverSpace(t *testing.T, root string, left uint64) func() {
	t.Helper()
	var disk syscall.Statfs_t
	require(t, syscall.Statfs(root, &disk))
	const tmpfsMagic = 0x01021994
	if filepath.Dir(filepath.Dir(root)) != "/state" || disk.Type != tmpfsMagic ||
		disk.Bsize <= 0 || disk.Blocks*uint64(disk.Bsize) != 6<<20 || disk.Bavail > disk.Blocks {
		t.Fatal("expected a private 6 MiB temporary receiver filesystem")
	}
	free := disk.Bavail * uint64(disk.Bsize)
	if left >= free || (left != 0 && left != 3<<20) {
		t.Fatal("unexpected reservation")
	}
	path := filepath.Join(root, fmt.Sprintf("reserve-%d", left))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	require(t, err)
	defer f.Close()
	page := make([]byte, 64<<10)
	for remaining := free - left; remaining > 0; {
		n, err := f.Write(page[:min(uint64(len(page)), remaining)])
		require(t, err)
		if n == 0 {
			t.Fatal("short temporary reservation")
		}
		remaining -= uint64(n)
	}
	require(t, f.Close())
	require(t, syscall.Statfs(root, &disk))
	if disk.Bavail*uint64(disk.Bsize) != left {
		t.Fatal("unexpected remaining capacity")
	}
	return func() { require(t, os.Remove(path)) }
}

func checkQueueDatabase(t *testing.T, db *sql.DB) {
	t.Helper()
	var integrity string
	var broken int
	require(t, db.QueryRow("PRAGMA integrity_check").Scan(&integrity))
	require(t, db.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&broken))
	if integrity != "ok" || broken != 0 {
		t.Fatal("inconsistent worker database")
	}
}

func waitForStorageRetry(t *testing.T, db *sql.DB, targets []servicenotify.Target, attempts int) servicenotify.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan struct{})
	var workerErr error
	go func() { defer close(done); workerErr = servicenotify.Run(ctx, db, targets) }()
	defer func() {
		cancel()
		<-done
		require(t, workerErr)
	}()
	for {
		select {
		case <-done:
			t.Fatal("sender stopped before the two storage retries")
		case <-time.After(25 * time.Millisecond):
		}
		s := state(t, db, targets)
		if s.Total != 5 || s.Pending != 4 || s.Accepted != 1 || s.Dropped+s.Failed != 0 {
			t.Fatal("unexpected delivery counts under pressure")
		}
		matched := 0
		for _, d := range s.Deliveries {
			switch d.Kind {
			case "incident":
				if d.Attempts > attempts {
					t.Fatal("missed retry checkpoint")
				}
				if d.Status == "retrying" && d.Reason == "receiver_storage_unavailable" && d.NextAt != "" && d.Attempts == attempts {
					matched++
				}
			case "recovery":
				if d.Status != "queued" || d.Attempts != 0 {
					t.Fatal("recovery overtook the original incident")
				}
			case "test":
				if d.Status != "accepted" || d.Attempts != 1 {
					t.Fatal("original receipt changed")
				}
			default:
				t.Fatal("unknown message")
			}
		}
		if matched == 2 {
			if s.Unavailable != 2 {
				t.Fatal("storage pressure hidden from the sender")
			}
			return s
		}
	}
}

func TestLinuxInboxQueue(t *testing.T) {
	if os.Getenv("BLUE_INBOX_QUEUE") != "yes" {
		t.Skip("use the verifier's optional SQLite fixture")
	}
	binary, arch := guestBinary(t)
	root := t.TempDir()
	r := recipient{binary, filepath.Join(root, "queue-inbox")}
	// Keep the delivery queue operational while receiver storage is exhausted.
	// Both filesystems are inside the same disposable, unprivileged guest.
	var volume, programs syscall.Stat_t
	require(t, syscall.Stat(root, &volume))
	require(t, syscall.Stat("/tmp", &programs))
	if volume.Dev == programs.Dev {
		t.Fatal("worker and recipient must use separate temporary filesystems")
	}
	dir, err := os.MkdirTemp("/tmp", "queue-")
	require(t, err)
	t.Cleanup(func() { require(t, os.RemoveAll(dir)) })
	path := filepath.Join(dir, "outbox.db")
	var target servicenotify.Target
	r.command(t, &target, "init", "-workspace", workspace, "-service", service, "-receiver", "duty", "-port", "19121")
	if target != (servicenotify.Target{Workspace: workspace, Service: service, ID: "duty", Channel: "webhook", Port: 19121}) {
		t.Fatal("wrong queue target")
	}
	targets := []servicenotify.Target{target}
	db := sqlite(t, path)
	var channelID string
	update(t, db, func(tx *sql.Tx) {
		_, err := tx.Exec("CREATE TABLE services(w TEXT,sid TEXT,PRIMARY KEY(w,sid)); INSERT INTO services VALUES('svc-site','site')")
		require(t, err)
		require(t, servicenotify.Install(tx))
		require(t, servicenotify.Configure(tx, targets, workspace, service, "duty", "medium", true))
		channelID, err = servicenotify.Test(tx, targets, workspace, service, "duty")
		require(t, err)
	})
	stop := r.start(t)
	deliver(t, db, targets)
	committed := func() []byte { return read(t, filepath.Join(r.dir, "inbox.json")) }
	first := committed()

	// Replaying the same input after a restart must preserve due times, IDs
	// and attempt counts. Each recovery stays behind its original incident.
	enqueue := func() {
		update(t, db, func(tx *sql.Tx) {
			for i := 1; i <= 2; i++ {
				msg := servicenotify.Message{Key: fmt.Sprintf("%064x", i), CaseID: fmt.Sprintf("case-%024x", i),
					Kind: "incident", Rule: "service_stopped", Severity: "medium"}
				require(t, servicenotify.Enqueue(tx, targets, workspace, service, msg))
				msg.Kind, msg.Severity = "recovery", "low"
				require(t, servicenotify.Enqueue(tx, targets, workspace, service, msg))
			}
		})
	}
	enqueue()
	restoreFirst := reduceReceiverSpace(t, root, 3<<20)
	held := waitForStorageRetry(t, db, targets, 1)
	if !bytes.Equal(first, committed()) {
		t.Fatal("507 altered the committed journal")
	}
	var checked serviceinbox.Entry
	r.command(t, &checked, "checkout", "-id", channelID)
	if checked.CheckedAt == nil || checked.ID != channelID {
		t.Fatal("lost checkout reserve")
	}
	marked := committed()
	stop()
	checkQueueDatabase(t, db)
	require(t, db.Close())
	restoreLast := reduceReceiverSpace(t, root, 0)
	stop = r.start(t)
	db = sqlite(t, path)
	checkQueueDatabase(t, db)
	enqueue()
	reloaded := state(t, db, targets)
	if !slices.Equal(held.Deliveries, reloaded.Deliveries) || reloaded.Unavailable != 2 {
		t.Fatal("restart or replay changed pending messages")
	}
	var pressure serviceinbox.Status
	r.command(t, &pressure, "status")
	if pressure.Storage.Available == nil || *pressure.Storage.Available != 0 || pressure.Storage.ReceiveBlock != "insufficient_space" ||
		pressure.Storage.CheckoutBlock != "insufficient_space" || pressure.Retained != 1 || pressure.Unread != 0 {
		t.Fatal("incorrect recipient pressure state")
	}
	// Reading a known delivery needs no temporary file or write reserve.
	r.checkReceipt(t, checked)
	if !bytes.Equal(marked, committed()) {
		t.Fatal("receipt inspection changed the full receiver journal")
	}
	retried := waitForStorageRetry(t, db, targets, 2)
	if !bytes.Equal(marked, committed()) {
		t.Fatal("journal changed without space")
	}
	for i, d := range retried.Deliveries {
		earlier := held.Deliveries[i]
		if d.ID != earlier.ID || d.CreatedAt != earlier.CreatedAt {
			t.Fatal("message identity changed on retry")
		}
		if d.Kind == "incident" {
			next, err := time.Parse(time.RFC3339Nano, d.NextAt)
			require(t, err)
			prior, err := time.Parse(time.RFC3339Nano, earlier.NextAt)
			require(t, err)
			if !next.After(prior) {
				t.Fatal("missing durable retry backoff")
			}
		}
	}

	restoreLast()
	restoreFirst()
	deliver(t, db, targets)
	final := state(t, db, targets)
	if final.Pending+final.Failed+final.Dropped+final.Unavailable != 0 || final.Accepted != 5 || final.Total != 5 {
		t.Fatal("delivery did not recover")
	}
	var all []serviceinbox.Entry
	r.command(t, &all, "list", "-json", "-all")
	if len(all) != 5 || all[4].ID != channelID || all[4].CheckedAt == nil || !all[4].CheckedAt.Equal(*checked.CheckedAt) {
		t.Fatal("checkout changed across restart")
	}
	stop()
	slices.Reverse(all)
	positions := map[string]int{}
	for i, e := range all {
		if _, found := positions[e.ID]; found || (e.CheckedAt != nil) != (e.ID == channelID) {
			t.Fatal("duplicate or incorrectly checked receipt")
		}
		positions[e.ID] = i
	}
	incidents := map[string]int{}
	for i, d := range final.Deliveries {
		index, ok := positions[d.ID]
		if !ok || held.Deliveries[i].ID != d.ID || d.AcceptedAt == "" || d.AcknowledgedAt != "" || d.Reason != "" || d.RetryCount != 0 {
			t.Fatal("sender and recipient history mismatch")
		}
		e := all[index]
		if e.Kind != d.Kind || e.CaseID != d.CaseID || e.Severity != d.Severity || e.CreatedAt.Format(time.RFC3339Nano) != d.CreatedAt {
			t.Fatal("receipt contents changed")
		}
		if d.Kind == "incident" {
			if d.Attempts != 3 {
				t.Fatal("unexpected incident attempts")
			}
			incidents[d.CaseID] = index
		} else if d.Attempts != 1 {
			t.Fatal("unexpected recovery or check attempts")
		}
	}
	if len(incidents) != 2 {
		t.Fatal("missing incident")
	}
	for i, e := range all {
		if e.Kind == "recovery" {
			if prev, ok := incidents[e.CaseID]; !ok || prev >= i {
				t.Fatal("recovery delivered out of sequence")
			}
			delete(incidents, e.CaseID)
		}
	}
	if len(incidents) != 0 {
		t.Fatal("missing recovery")
	}
	require(t, db.Close())
	db = sqlite(t, path)
	checkQueueDatabase(t, db)
	enqueue()
	if !slices.Equal(state(t, db, targets).Deliveries, final.Deliveries) {
		t.Fatal("final queue state changed on restart and replay")
	}
	var status serviceinbox.Status
	r.command(t, &status, "status")
	if status.Retained != 5 || status.Unread != 4 || status.Storage.ReceiveBlock != "" || status.Storage.CheckoutBlock != "" {
		t.Fatal("inbox did not recover")
	}
	t.Logf("binary=%s queue=SQLite pressure_bytes=3145728,0 retries_507=4 accepted=5 incidents=2 recoveries=2 duplicates=0 checkouts=1 restart=1 integrity=ok receipt_zero_free=1", arch)
}
