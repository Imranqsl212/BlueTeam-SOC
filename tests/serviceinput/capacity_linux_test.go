//go:build linux && bluesoc_service_lab

package serviceinput_test

import (
	"bytes"
	"maps"
	"os"
	"syscall"
	"testing"
)

const nodeCapacityHome = "/node-capacity/trial"

// Only the state of this one test lives on the tiny, separate tmpfs. The
// receiver, temporary credentials and other agents have independent storage.
func nodeFree(t *testing.T) uint64 {
	t.Helper()
	var fs syscall.Statfs_t
	if syscall.Statfs(nodeCapacityHome, &fs) != nil || fs.Type != 0x01021994 || fs.Bsize <= 0 ||
		fs.Blocks*uint64(fs.Bsize) != 2<<20 {
		t.Fatal("capacity test requires the dedicated 2 MiB tmpfs inside the Linux guest")
	}
	return fs.Bavail * uint64(fs.Bsize)
}

func TestFullDeviceAfterReceiverCommit(t *testing.T) {
	x := isolated(t, "./capacity-tools", nodeCapacityHome+"/device", "minimal")
	x.command(true, setup, "install", "-dir", x.tools)
	x.checkPair()
	x.enroll()
	x.r.outage(true)
	x.command(false, x.agent(), "verify", "-state", x.state)
	pending := x.queue()
	initial := x.r.counts(t)
	x.must(initial.pending == 1 && pending.Pending == 1 && !pending.Approximate, "expected one retained verification")
	before := x.snapshot()
	x.r.outage(false)

	name := nodeCapacityHome + "/synthetic-reservation"
	size := nodeFree(t)
	x.must(size > 0 && size <= 2<<20, "unexpected test storage")
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	x.must(err == nil, "cannot reserve test storage")
	info, err := file.Stat()
	x.must(err == nil && syscall.Fallocate(int(file.Fd()), 0, 0, int64(size)) == nil &&
		file.Sync() == nil && file.Close() == nil && nodeFree(t) == 0, "cannot exhaust just the tiny test volume")
	status := x.command(true, service, "status", x.tools, x.state)
	x.must(bytes.Contains(status, []byte(`"pressure":"normal"`)), "a small pending suffix filled the logical queue")
	x.must(bytes.Contains(status, []byte("storage=full")) && !bytes.Contains(status, []byte(nodeCapacityHome)),
		"missing or unsafe local storage warning")
	start := x.command(false, service, "start", x.tools, x.state, consent)
	x.must(bytes.Contains(start, []byte("storage=full")) && !x.active(), "the service tried to collect without receipt space")
	t.Logf("device tmpfs reserved=%d free=0, logical queue pressure normal, storage warning and start refusal confirmed", size)
	x.command(false, x.agent(), "flush", "-state", x.state)
	committed := x.r.counts(t)
	x.must(committed.accepted == initial.accepted+1 && committed.pending == 0 &&
		committed.replayed == 1, "receiver did not commit the original queued record")
	x.must(x.queue() == pending && maps.Equal(before, x.snapshot()), "an incomplete local receipt advanced or damaged device state")

	got, err := os.Lstat(name)
	x.must(err == nil && os.SameFile(info, got) && os.Remove(name) == nil && nodeFree(t) > 0, "cannot release the test reservation")
	x.must(!bytes.Contains(x.command(true, service, "status", x.tools, x.state), []byte("storage=full")), "storage warning did not clear")
	reply := x.command(true, x.agent(), "flush", "-state", x.state)
	current := x.queue()
	x.must(bytes.Contains(reply, []byte("0 new, 1 duplicates")) && current.Pending == 0 &&
		current.Ack == pending.Ack+1 && x.r.counts(t).accepted == committed.accepted, "retry failed to reconcile the exact queued row")
	x.start("start")
	x.pauseAndDrain()
	x.command(true, setup, "remove", "-dir", x.tools)
	t.Log("confirmed receiver commit, unchanged local queue after failed receipt, one duplicate acknowledged, first fresh health received")
}
