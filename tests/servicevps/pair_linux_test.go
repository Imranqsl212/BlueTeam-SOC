//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
)

const (
	receiverSpace = "fleet-site"
	fleetAPI      = "/api/v1/fleet"
)

func (x *trial) fleet(path string, body object) []byte {
	x.t.Helper()
	return x.request(fleetAPI+path, receiverSpace, x.token, body, 200)
}

func (x *trial) freshReceiver(port int) {
	x.t.Helper()
	var data struct {
		Origin, Workspace string
		Devices           []json.RawMessage
	}
	x.check(json.Unmarshal(x.fleet("", nil), &data) == nil &&
		data.Origin == fmt.Sprintf("https://127.0.0.1:%d", port) &&
		data.Workspace == receiverSpace && len(data.Devices) == 0, "unexpected Fleet receiver")
	x.request(fleetAPI, "fleet-other", x.token, nil, 403)
}

func (x *trial) backupPair(dst string) string {
	x.t.Helper()
	message := x.call(true, "backup-site", dst)
	found := regexp.MustCompile("(?m)^sha256 ([0-9a-f]{64})$").FindStringSubmatch(message)
	x.check(len(found) == 2, "paired backup has no independent digest")
	data, err := os.ReadFile(dst + "/snapshot.json")
	x.check(err == nil && fmt.Sprintf("%x", sha256.Sum256(data)) == found[1] &&
		!bytes.Contains(data, []byte(x.token)) && !bytes.Contains(data, []byte(x.root)), "invalid or overly broad backup manifest")
	for _, name := range []string{"owner.token", "access.json", "inputs", "session.json", "service-inputs.json"} {
		_, err := os.Lstat(dst + "/" + name)
		x.check(os.IsNotExist(err), "snapshot copied more than evidence and the Fleet pair")
	}
	for _, name := range []string{"authority.pem", "registry.json", "links.json"} {
		data, err := privatefs.ReadFile(dst+"/receiver/"+name, 16<<20)
		x.check(err == nil && bytes.Equal(data, x.private("receiver/"+name)), "receiver snapshot differs")
	}
	x.call(false, "backup-site", dst)
	return found[1]
}

func (x *trial) unused() {
	x.t.Helper()
	for _, name := range []string{"evidence/site.db", "receiver/authority.pem", "receiver/registry.json", "receiver/links.json", "restore.pending"} {
		_, err := os.Lstat(x.root + "/" + name)
		x.check(os.IsNotExist(err), "failed validation wrote part of the destination")
	}
}

// Exchange only test copies. Keep the two original private snapshots intact.
func (x *trial) mixedPair(a, b, name, expected string) {
	x.t.Helper()
	dst := home + "/mixed-" + filepath.Base(name)
	x.check(os.Mkdir(dst, 0700) == nil && os.Mkdir(dst+"/receiver", 0700) == nil, "cannot create mismatch exercise")
	for _, part := range []string{"snapshot.json", "site.db", "receiver/authority.pem", "receiver/registry.json", "receiver/links.json"} {
		src := a
		if part == name {
			src = b
		}
		data, err := os.ReadFile(src + "/" + part)
		x.check(err == nil && os.WriteFile(dst+"/"+part, data, 0600) == nil, "cannot make a private copy")
	}
	x.call(false, "restore-site", dst, "--sha256", expected)
	x.unused()
}

func TestFirstLocalReceiverPortBusy(t *testing.T) {
	owned := newTrial(t, "held-by-this-test", 18449)
	owned.init("--port", "18449")
	owned.start("start")
	retry := newTrial(t, "retry-first-start", 8149)
	retry.init("--port", "8149", "--local-agent", "18449")
	wrongPort := newTrial(t, "busy-management", 18449)
	wrongPort.init("--port", "18449", "--local-agent", "18450")
	for _, candidate := range []*trial{retry, wrongPort} {
		for _, action := range []string{"start", "run"} {
			message := candidate.call(false, action, "--approve", candidate.approval)
			candidate.check(strings.Contains(message, "port is unavailable") && strings.Contains(message, "--approve"),
				"missing first-start recovery instructions")
			candidate.unused()
		}
		candidate.check(candidate.call(true, "status") == "stopped", "failed first start left an active profile")
	}
	owned.check(strings.HasPrefix(owned.call(true, "status"), "ready "), "other loopback service was disturbed")
	owned.call(true, "stop")
	previous := retry.approval
	retry.review()
	retry.check(retry.approval == previous, "failed start changed the approved scope")
	retry.call(false, "start")
	retry.call(false, "start", "--approve", strings.Repeat("0", 64))
	retry.unused()
	retry.start("start")
	retry.freshReceiver(18449)
	retry.call(true, "stop")

	// A previously created evidence store must never qualify for first
	// initialization just because all receiver state is absent.
	evidence := owned.private("evidence/site.db")
	wrongPort.check(os.WriteFile(wrongPort.root+"/evidence/site.db", evidence, 0600) == nil, "cannot stage an unpaired store")
	wrongPort.check(strings.Contains(wrongPort.call(false, "review"), "without a Fleet registry"), "missing incomplete-pair diagnostic")
	wrongPort.call(false, "start", "--approve", wrongPort.approval)
	wrongPort.check(bytes.Equal(evidence, wrongPort.private("evidence/site.db")), "unpaired evidence changed")
	files, err := os.ReadDir(wrongPort.root + "/receiver")
	wrongPort.check(err == nil && len(files) == 0, "an authority was created without a matching store")
	t.Log("both busy ports refused before creating data, explicit retry after release succeeded, unrelated evidence preserved")
}

func TestLocalReceiverAndPairedRestore(t *testing.T) {
	x := newTrial(t, "pair-site", 8145)
	for _, port := range []string{"0", "1", "-1", "8145", "65536", "19120"} {
		x.call(false, "init", "--port", "8145", "--inbox", "--local-agent", port)
	}
	profile := []string{"--port", "8145", "--inbox", "--local-agent", "18445"}
	x.init(profile...)
	x.unused()
	x.check(strings.Contains(x.call(true, "review"), "https://127.0.0.1:18445") &&
		!bytes.Contains(x.private("service-inputs.json"), []byte("fleet")), "receiver implicitly selected a device")
	const a, b = home + "/pair-a", home + "/pair-b"
	x.call(false, "backup-site", a)
	x.call(false, "backup", home+"/unpaired.db")
	x.start("start")
	x.freshReceiver(18445)
	x.call(false, "backup-site", a)
	x.service("", object{"id": "site", "name": "Pair shop", "environment": "production", "routes": []string{"/"}})
	x.service("/site/sources", object{"id": "backend", "format": "app", "resource": "app-vps", "mode": "live"})
	x.send("app", "deployment", object{"kind": "deploy"})
	x.events(1)
	deploy := x.service("/site/events?kind=deploy", nil)
	x.call(true, "stop")
	x.call(false, "backup", home+"/unpaired.db")
	x.call(true, "replace-source", "nginx", "revised-edge")
	for _, name := range []string{"receiver.lock", "registry.lock"} {
		held, err := privatefs.TryLock(x.root + "/receiver/" + name)
		x.check(err == nil, "cannot reserve test lock")
		x.call(false, "backup-site", a)
		x.check(held.Close() == nil, "cannot release test lock")
	}
	sum := x.backupPair(a)
	y := newTrial(t, "other-pair", 8145)
	y.init(profile...)
	y.start("start")
	y.freshReceiver(18445)
	y.call(true, "stop")
	otherSum := y.backupPair(b)
	y.call(false, "restore-site", a, "--sha256", sum)

	// The receiver and SQLite store recheck the relationship at startup,
	// independently of the transport checks on a backup. Keep both original
	// snapshots unchanged and use a disposable copy for this exercise.
	split := newTrial(t, "wrong-store", 8145)
	split.init(profile...)
	split.call(true, "restore-site", b, "--sha256", otherSum)
	split.call(false, "start", "--approve", split.approval)
	split.review()
	originalDB := split.root + "/evidence/site.db"
	unrelated, err := privatefs.ReadFile(a+"/site.db", 16<<20)
	split.check(err == nil && os.Rename(originalDB, originalDB+".kept") == nil &&
		os.WriteFile(originalDB, unrelated, 0600) == nil, "cannot set up an independent synthetic pair")
	split.review()
	split.call(false, "start", "--approve", split.approval)
	split.check(split.call(true, "status") == "stopped" &&
		bytes.Equal(split.private("receiver/authority.pem"), y.private("receiver/authority.pem")),
		"receiver accepted an unrelated database or replaced its authority")
	links := split.root + "/receiver/links.json"
	split.check(os.Rename(links, links+".kept") == nil, "cannot stage a missing link")
	split.call(false, "review")
	split.call(false, "backup-site", home+"/missing-part")
	t.Log("unchanged input names still required fresh consent, native Fleet pairing rejected an unrelated evidence store")

	other := newTrial(t, "wrong-receiver", 8145)
	other.init("--port", "8145", "--inbox", "--local-agent", "18446")
	other.call(false, "restore-site", a, "--sha256", sum)
	other.unused()
	ordinary := newTrial(t, "plain-profile", 8145)
	ordinary.init("--port", "8145")
	ordinary.call(false, "restore-site", a, "--sha256", sum)
	ordinary.call(false, "restore", a+"/site.db")
	ordinary.call(false, "backup-site", home+"/ordinary-snapshot")
	ordinary.unused()
	x.check(!bytes.Contains(ordinary.private("access.json"), []byte(receiverSpace)) &&
		strings.Contains(ordinary.call(true, "review"), "No Fleet listener"), "default profile changed")
	aborted := newTrial(t, "aborted-restore", 8145)
	aborted.init(profile...)
	aborted.check(os.WriteFile(aborted.root+"/restore.pending", []byte("test"), 0600) == nil, "cannot stage interrupted restore")
	aborted.call(false, "start", "--approve", aborted.approval)
	aborted.call(false, "review")

	recovered := newTrial(t, "pair-restored", 8145)
	recovered.init(profile...)
	recovered.call(false, "restore", a+"/site.db")
	recovered.call(false, "restore-site", a)
	recovered.call(false, "restore-site", a, "--sha256", strings.Repeat("0", 64))
	recovered.unused()
	for _, part := range []string{"site.db", "receiver/registry.json", "receiver/authority.pem", "receiver/links.json", "snapshot.json"} {
		recovered.mixedPair(a, b, part, sum)
	}
	recovered.call(true, "restore-site", a, "--sha256", sum)
	recovered.call(false, "restore-site", a, "--sha256", sum)
	recovered.check(len(recovered.private("inputs/replacement-revised-edge.jsonl")) == 0 &&
		recovered.call(true, "status") == "stopped" && recovered.token != x.token, "restore unexpectedly started or retained an owner")
	recovered.call(false, "start", "--approve", recovered.approval)
	recovered.review()
	recovered.start("start")
	recovered.request(api, space, x.token, nil, 401)
	recovered.freshReceiver(18445)
	recovered.check(bytes.Equal(recovered.service("/site/events?kind=deploy", nil), deploy), "paired recovery changed the original observation")
	recovered.call(true, "stop")
	// An isolated restore rehearsal must leave the original snapshot usable
	// for a second independent recovery, with no new SQLite sidecars.
	entries, err := os.ReadDir(a)
	recovered.check(err == nil && len(entries) == 3, "restore changed the original snapshot directory")
	repeated := newTrial(t, "second-recovery", 8145)
	repeated.init(profile...)
	repeated.call(true, "restore-site", a, "--sha256", sum)
	repeated.check(repeated.call(true, "status") == "stopped" && repeated.token != recovered.token,
		"repeat restore reused the prior owner or started without review")
	t.Log("separate offline locks, five mismatched copies and wrong profiles rejected, paired restore kept the prior event and required fresh access")
}
