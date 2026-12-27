//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

const capacityHome = "/site-capacity/trial"

type readerState struct {
	ID, Status, Reason                       string
	Accepted, Invalid, Conflicts, Duplicates int
	Last                                     string `json:"last_at"`
	Checked                                  string `json:"checked_at"`
}

func (x *trial) readers() map[string]readerState {
	x.t.Helper()
	var detail struct {
		Service struct{ Sources []readerState }
	}
	x.check(json.Unmarshal(x.service("/site", nil), &detail) == nil, "missing site readers")
	readers := map[string]readerState{}
	for _, source := range detail.Service.Sources {
		x.check(source.ID != "" && readers[source.ID].ID == "", "missing or duplicate source")
		readers[source.ID] = source
	}
	return readers
}

func (x *trial) group(n int) {
	x.t.Helper()
	id := fmt.Sprintf("%032x", n)
	x.send("nginx", "edge-"+id, object{"method": "GET", "route": "/api/orders", "status": 200, "request_time": 0.025, "request_id": id})
	x.send("app", "app-"+id, object{"method": "GET", "route": "/api/orders", "status": 200, "latency_ms": 20, "request_id": id})
	x.send("linux", "node-"+id, object{"kind": "heartbeat"})
}

func (x *trial) awaitReaders(status, reason string, accepted int) map[string]readerState {
	x.t.Helper()
	var got map[string]readerState
	x.until("three "+status+" readers", func() bool {
		got = x.readers()
		x.check(len(got) == 3, "unexpected source count")
		for _, id := range []string{"edge", "backend", "node"} {
			s := got[id]
			x.check(s.Accepted <= accepted && s.Invalid+s.Conflicts+s.Duplicates == 0, "source replayed or rejected an observation")
			if s.Status != status || s.Reason != reason || s.Accepted != accepted {
				return false
			}
		}
		return true
	})
	return got
}

func capacityFree(t *testing.T) uint64 {
	t.Helper()
	var fs syscall.Statfs_t
	if syscall.Statfs(capacityHome, &fs) != nil || fs.Type != 0x01021994 || fs.Bsize <= 0 ||
		fs.Blocks*uint64(fs.Bsize) != 536<<20 {
		t.Fatal("capacity exercise needs the dedicated 536 MiB guest tmpfs")
	}
	return fs.Bavail * uint64(fs.Bsize)
}

// Cross only the product's existing evidence reserve in a dedicated tmpfs.
// Never fill the filesystem or allocate against the host's data directory.
func belowReserve(t *testing.T) func() {
	t.Helper()
	before := capacityFree(t)
	if before < 516<<20 || before > 536<<20 {
		t.Fatal("unexpected guest storage budget")
	}
	name := capacityHome + "/synthetic-reservation"
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("cannot reserve test space")
	}
	info, err := file.Stat()
	size := int64(before - (510 << 20))
	if err != nil || syscall.Fallocate(int(file.Fd()), 0, 0, size) != nil || file.Sync() != nil || file.Close() != nil {
		t.Fatal("failed to set the test capacity")
	}
	after := capacityFree(t)
	if after < 508<<20 || after >= 512<<20 {
		t.Fatal("expected a small deficit below the reserve")
	}
	t.Logf("guest storage available %d, reserved %d, available during exercise %d bytes", before, size, after)
	return func() {
		current, err := os.Lstat(name)
		if err != nil || !os.SameFile(info, current) || os.Remove(name) != nil || capacityFree(t) <= 512<<20 {
			t.Fatal("cannot release the guest reservation")
		}
	}
}

func TestStoragePauseAndRestart(t *testing.T) {
	x := newTrial(t, "capacity", 8143)
	x.root = capacityHome + "/site"
	x.init("--port", "8143")
	stopped := x.call(true, "diagnose")
	x.check(strings.Contains(stopped, "panel=stopped") && !strings.Contains(stopped, "services_url="), "diagnostics advertised a stopped panel")
	x.start("start")
	x.register()
	x.check(os.Remove(x.root+"/owner.token") == nil, "cannot retire the transfer file")
	x.group(1)
	prefix := x.events(3)
	before := x.awaitReaders("healthy", "", 1)
	release := belowReserve(t)
	x.group(2)
	checkPaused := func() {
		t.Helper()
		paused := x.awaitReaders("offline", "storage_limit", 1)
		for id, reader := range paused {
			x.check(reader.Last == before[id].Last && reader.Last != "", "latest receipt advanced below the reserve")
		}
		x.check(x.events(3) == prefix, "storage pressure changed committed evidence")
	}
	checkPaused()
	x.check(strings.HasPrefix(x.call(true, "status"), "ready "), "lost the panel during storage pressure")
	warning := x.call(false, "diagnose")
	x.check(strings.Contains(warning, "panel=ready") && strings.Contains(warning, "storage=below_reserve") &&
		strings.Contains(warning, "reserve_bytes=536870912") && strings.Count(warning, "file_bytes=") == 3 &&
		!strings.Contains(warning, x.approval) && !strings.Contains(warning, x.root), "missing or unsafe low storage advice")
	t.Log("panel ready while all three readers report storage_limit, prior evidence unchanged")
	x.interrupt()
	checkPaused()
	x.start("restart")
	checkPaused()
	x.group(3)
	exports := map[string][]byte{}
	for _, name := range []string{"nginx", "app", "linux"} {
		path := "inputs/" + name + ".jsonl"
		exports[path] = x.private(path)
	}
	release()
	x.awaitReaders("healthy", "", 3)
	recovered := x.call(true, "diagnose")
	x.check(strings.Contains(recovered, "storage=reserve_present"), "storage warning did not clear")
	x.check(strings.Count(recovered, "services_url=") == 1 &&
		strings.Contains(recovered, "\nservices_url=http://127.0.0.1:8143/#services?workspace=svc-site\n"), "missing Services link on the configured port")
	after := x.events(9)
	var page struct{ Events []json.RawMessage }
	x.check(json.Unmarshal(x.service("/site/events", nil), &page) == nil && len(page.Events) == 9 &&
		digestRows(page.Events[6:]) == prefix, "recovery changed the original ordered prefix")
	for name, data := range exports {
		x.check(bytes.Equal(data, x.private(name)), "an input changed while recovering the queue")
	}
	x.start("restart")
	x.check(x.events(9) == after, "post-recovery restart changed the journal")
	x.awaitReaders("healthy", "", 3)
	x.call(true, "stop")
	t.Log("forced exit and normal restart at low space, unchanged prefix, 6 queued rows recovered once, 9 total")
}

func TestPartialLineAndReviewAfterRotation(t *testing.T) {
	x := newTrial(t, "rotation", 8145)
	x.init("--port", "8145")
	x.start("start")
	x.service("", object{"id": "site", "name": "Private shop", "environment": "production", "routes": []string{"/api/orders"}})
	x.service("/site/sources", object{"id": "backend", "format": "app", "resource": "app-vps", "mode": "live"})
	x.send("app", "first", object{"kind": "deploy"})
	first := x.events(1)
	checked := x.readers()["backend"].Checked
	partial, err := json.Marshal(object{"id": "partial", "kind": "deploy", "ts": time.Now().UTC().Format(time.RFC3339Nano)})
	x.check(err == nil, "cannot encode partial input")
	path := x.root + "/inputs/app.jsonl"
	appendBytes := func(data []byte) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		x.check(err == nil, "cannot open the private input")
		_, err = f.Write(data)
		x.check(f.Close() == nil && err == nil, "cannot write a fragment")
	}
	appendBytes(partial)
	x.start("restart")
	x.until("a check of the partial line", func() bool { return x.readers()["backend"].Checked != checked })
	x.check(x.events(1) == first, "a partial record changed prior evidence")
	appendBytes([]byte{'\n'})
	x.events(2)
	original := x.private("inputs/app.jsonl")
	x.check(os.Rename(path, path+".saved") == nil && os.WriteFile(path, nil, 0600) == nil, "cannot stage a reviewed rotation")
	x.send("app", "after-rotation", object{"kind": "deploy"})
	changed := func() bool {
		r := x.readers()["backend"]
		return r.Status == "error" && r.Reason == "file_changed" && r.Accepted == 2 && r.Invalid+r.Conflicts+r.Duplicates == 0
	}
	x.until("reader to request a new baseline", changed)
	x.check(strings.Contains(x.call(false, "diagnose"), "approval=changed"), "local checks missed a changed file identity")
	x.call(false, "restart", "--approve", x.approval)
	x.check(changed(), "outdated consent affected the active panel")
	x.review()
	x.start("restart")
	x.check(!strings.Contains(x.call(true, "diagnose"), "approval=changed"), "new operator consent did not persist")
	x.check(changed(), "restarting silently approved a new file baseline")
	x.service("/site/sources/backend/restart-file", object{})
	x.until("authorized replacement to catch up", func() bool {
		r := x.readers()["backend"]
		return r.Status == "healthy" && r.Reason == "" && r.Accepted == 3 && r.Duplicates+r.Invalid+r.Conflicts == 0
	})
	digest := x.events(5)
	x.start("restart")
	x.check(x.events(5) == digest && bytes.Equal(original, x.private("inputs/app.jsonl.saved")), "rotated file or journal changed")
	x.call(true, "stop")
	t.Log("partial row retained across restart, rotation needed reapproval and baseline review, 3 observations plus 2 transitions")
}
