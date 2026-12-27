//go:build linux && bluesoc_site_lab

// Exercise two separately verified kits, the real Fleet API and the installed
// agent. The only endpoint and synthetic system export belong to this guest.
package servicevps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

const (
	nodeTools   = home + "/installed-agent"
	nodeAgent   = nodeTools + "/bluesoc-agent"
	nodeService = home + "/node-kit/bluesoc-service"
	nodeSetup   = home + "/node-kit/bluesoc-setup"
)

type localNode struct {
	*trial
	state  string
	status []byte
	device fleet.Device
}

func (x *trial) runKit(success bool, input []byte, exe string, args ...string) []byte {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil || cmd.ProcessState == nil || success != (err == nil) {
		x.t.Fatalf("unexpected %s result, want success %v: %v", args[0], success, err)
	}
	x.check(!bytes.Contains(out, []byte(x.token)) && !bytes.Contains(out, []byte("PRIVATE KEY")), "credential in command output")
	return out
}

func (n *localNode) supervisor(action string, extra ...string) []byte {
	n.t.Helper()
	return n.runKit(true, nil, nodeService, append([]string{action, nodeTools, n.state}, extra...)...)
}

func (n *localNode) active() bool {
	n.t.Helper()
	out := n.supervisor("status")
	n.check(bytes.HasPrefix(out, []byte("supervisor=")), "unconfirmed supervisor status")
	return bytes.HasPrefix(out, []byte("supervisor=active\n"))
}

func (n *localNode) rotate() {
	n.t.Helper()
	fingerprint := func() [32]byte {
		data, err := privatefs.ReadFile(n.state+"/identity.json", 64<<10)
		n.check(err == nil, "missing synthetic credential")
		return sha256.Sum256(data)
	}
	id, prior := n.device.ID, fingerprint()
	n.runKit(true, nil, nodeAgent, "rotate", "-state", n.state)
	n.runKit(true, nil, nodeAgent, "verify", "-state", n.state)
	n.status = n.runKit(true, nil, nodeAgent, "status", "-state", n.state)
	n.check(json.Unmarshal(n.status, &n.device) == nil && n.device.ID == id && prior != fingerprint() && !n.active(),
		"rotation did not preserve the device with a fresh credential")
}

func (n *localNode) pending() int {
	n.t.Helper()
	var q struct {
		Pending int `json:"pending_records"`
	}
	n.check(json.Unmarshal(n.runKit(true, nil, nodeAgent, "queue", "-state", n.state), &q) == nil, "queue is unavailable")
	return q.Pending
}

func (x *trial) enrollNode(profile string) *localNode {
	x.t.Helper()
	n := &localNode{trial: x, state: home + "/device-" + profile}
	raw := x.fleet("/grants", object{"alias": "local-one", "os": "linux", "arch": runtime.GOARCH, "profile": profile})
	var grant struct{ Token, Origin string }
	x.check(json.Unmarshal(raw, &grant) == nil && grant.Token != "" && grant.Origin == "https://127.0.0.1:18447", "invalid private grant")
	path := home + "/grant-" + profile + ".json"
	x.check(os.WriteFile(path, raw, 0600) == nil, "cannot stage private one-time grant")
	preview := x.runKit(true, nil, nodeAgent, "check", "-grant", path)
	enrolled := x.runKit(true, nil, nodeAgent, "enroll", "-state", n.state, "-grant", path)
	x.check(!bytes.Contains(preview, []byte(grant.Token)) && !bytes.Contains(enrolled, []byte(grant.Token)) &&
		os.Remove(path) == nil, "one-time grant was exposed or left behind")
	x.runKit(true, nil, nodeAgent, "verify", "-state", n.state)
	n.status = x.runKit(true, nil, nodeAgent, "status", "-state", n.state)
	x.check(json.Unmarshal(n.status, &n.device) == nil && n.device.ID != "" && n.device.Profile == profile &&
		n.device.Workspace == receiverSpace && !n.active() && n.pending() == 0, "wrong enrollment or unintended collection")
	return n
}

func (n *localNode) bind(ok bool, source string, extra ...string) {
	n.t.Helper()
	before := n.private("service-inputs.json")
	args := append([]string{"bind-agent", n.root, source}, extra...)
	n.runKit(ok, n.status, n.kit+"/bluesoc-vps", args...)
	after := n.private("service-inputs.json")
	if !ok {
		n.check(bytes.Equal(before, after), "denied binding changed the input list")
		return
	}
	n.check(!n.active() && n.call(true, "status") == "stopped" && bytes.Contains(after, []byte(n.device.ID)) &&
		!bytes.Contains(after, []byte(n.state)) && !bytes.Contains(after, []byte("token")), "binding selected the wrong data or started a process")
	n.call(false, "start", "--approve", n.approval)
	n.review()
	n.start("start")
	n.service("/site/sources", object{"id": source, "format": "linux", "resource": n.device.Alias, "mode": "live"})
	n.check(n.readers()[source].Accepted == 0 && n.count(source, "heartbeat") == 0 && !n.active(), "registration copied earlier data or started the agent")
}

func (n *localNode) count(source, kind string) int {
	n.t.Helper()
	raw := n.service("/site/events?source_id="+source+"&kind="+kind, nil)
	var page struct{ Events []json.RawMessage }
	n.check(json.Unmarshal(raw, &page) == nil, "invalid service response")
	for _, omit := range []string{"OMIT", "192.0.2.17", "/tmp/authorized", n.device.ID, "other.service"} {
		n.check(!bytes.Contains(raw, []byte(omit)), "service evidence contained data outside its selection")
	}
	return len(page.Events)
}

func TestLocalAgentOnVPS(t *testing.T) {
	if os.Getenv("CHECK_NODE") != "yes" {
		t.Skip("pass --node-kit and --node-sha256 for the combined exercise")
	}
	x := newTrial(t, "combined-site", 8147)
	profile := []string{"--port", "8147", "--local-agent", "18447"}
	x.init(profile...)
	x.runKit(true, nil, nodeSetup, "install", "-dir", nodeTools)
	x.runKit(true, nil, nodeSetup, "verify", "-dir", nodeTools)
	x.start("start")
	x.freshReceiver(18447)
	x.service("", object{"id": "site", "name": "Private node", "environment": "production", "routes": []string{"/"}})
	minimal := x.enrollNode("minimal")
	const first, second = "linux-health", "linux-selected"
	minimal.bind(false, first)
	x.call(true, "stop")
	x.call(false, "bind-agent", first)
	x.runKit(false, []byte("{}\n"), x.kit+"/bluesoc-vps", "bind-agent", x.root, first)
	minimal.bind(false, "node")
	minimal.bind(false, first, "--unit", "shop.service")
	minimal.bind(true, first)
	x.check(strings.Contains(string(minimal.supervisor("review")), "Profile minimal") && !minimal.active(), "review started collection")
	minimal.supervisor("start", "--allow-health")
	x.until("the first live Minimal heartbeat", func() bool { return minimal.count(first, "heartbeat") > 0 })
	t.Log("fresh packages, grant, explicit Minimal consent, approved local receiver and first service receipt")
	// This is an outage of only this test's own loopback server.
	x.call(true, "stop")
	x.until("a reading queued during the private outage", func() bool { return minimal.pending() > 0 })
	x.start("start")
	x.until("the same identity after panel restart", func() bool {
		r := x.readers()[first]
		x.check(r.Invalid+r.Conflicts+r.Duplicates == 0, "duplicate or invalid Minimal record")
		return minimal.pending() == 0 && r.Accepted >= 2 && minimal.count(first, "heartbeat") >= 2
	})
	minimal.supervisor("pause")
	x.check(!minimal.active(), "Minimal collection did not pause")
	x.service("/site/sources/"+first+"/revoke", object{})
	x.fleet("/revoke", object{"id": minimal.device.ID})
	minimal.supervisor("resume")
	x.runKit(false, nil, nodeAgent, "verify", "-state", minimal.state)
	x.check(minimal.pending() > 0 && !minimal.active(), "revoked device discarded an unconfirmed test")
	t.Log("live outage queued locally, reconciliation after restart, explicit revocation preserved an unconfirmed write")
	custom := x.enrollNode("custom")
	x.check(custom.device.ID != minimal.device.ID, "replacement reused the original identity")
	custom.rotate()
	x.call(true, "stop")
	// An operator can configure a check alongside the enrolled device.
	// No source approval is given for this synthetic application.
	app := x.localApplication()
	x.call(false, "bind-check", "site-check", "--port", "18447")
	x.call(false, "bind-check", first, "--port", app.port)
	x.call(true, "bind-check", "site-check", "--port", app.port)
	custom.bind(false, "site-check", "--unit", "shop.service")
	minimal.bind(false, second)
	custom.bind(false, first, "--unit", "shop.service")
	custom.bind(false, second)
	custom.bind(false, second, "--unit", "unsupported")
	custom.bind(true, second, "--unit", "shop.service", "--login-outcomes")
	x.check(bytes.Contains(x.private("service-inputs.json"), []byte("local_check")), "device registration lost the approved endpoint selection")
	x.call(false, "replace-source", "linux", second)
	logfile := home + "/selected.log"
	const synthetic = "systemd[1]: Started shop.service - OMIT\nsystemd[1]: Started other.service - OMIT\n" +
		"sshd[10]: Accepted publickey for OMIT from 192.0.2.17 port 62000 ssh2\n"
	x.check(os.WriteFile(logfile, []byte(synthetic), 0600) == nil, "cannot stage a selected synthetic export")
	x.check(strings.Contains(string(custom.supervisor("review", "--system-export", logfile)), "Profile custom") && !custom.active(), "wrong Custom review")
	custom.supervisor("start", "--allow-system-export", logfile)
	x.until("the selected Custom records", func() bool {
		return custom.count(second, "service_start") == 1 && custom.count(second, "login") == 1 && custom.count(second, "heartbeat") > 0
	})
	custom.supervisor("pause")
	x.check(custom.pending() == 0 && !custom.active(), "Custom queue did not settle")
	prior := custom.count(second, "heartbeat")
	x.call(true, "stop")
	x.call(false, "replace-source", "linux", second)
	const snapshot = home + "/node-backup"
	sum := x.backupPair(snapshot)
	x.check(os.Remove(x.root+"/owner.token") == nil, "cannot retire transfer copy")
	t.Log("new identity for the same alias, client certificate rotated, separate Custom approval, one unit and one login outcome")
	y := newTrial(t, "recovered-node", 8147)
	y.init(profile...)
	y.call(true, "bind-check", "site-check", "--port", app.port)
	y.call(false, "restore-site", snapshot, "--sha256", sum)
	y.unused()
	y.call(true, "unbind-check", "site-check")
	y.call(true, "restore-site", snapshot, "--sha256", sum)
	y.check(!bytes.Contains(y.private("service-inputs.json"), []byte("local_check")) && app.hits.Load() == 0,
		"the unregistered application was contacted or its port survived recovery")
	y.call(false, "start", "--approve", y.approval)
	y.review()
	y.start("start")
	y.request(api, space, x.token, nil, 401)
	custom.trial = y
	minimal.trial = y
	var receivers struct{ Devices []fleet.Device }
	y.check(json.Unmarshal(y.fleet("", nil), &receivers) == nil && len(receivers.Devices) == 2 &&
		slices.ContainsFunc(receivers.Devices, func(d fleet.Device) bool { return d.ID == minimal.device.ID && d.Revoked }) &&
		slices.ContainsFunc(receivers.Devices, func(d fleet.Device) bool { return d.ID == custom.device.ID && !d.Revoked }),
		"restored receiver lost a prior revocation or active identity")
	y.check(!custom.active() && custom.count(second, "heartbeat") == prior && minimal.count(first, "heartbeat") >= 2,
		"paired restore lost evidence or started collection")
	y.runKit(false, nil, nodeAgent, "flush", "-state", minimal.state)
	custom.supervisor("resume")
	y.runKit(true, nil, nodeAgent, "verify", "-state", custom.state)
	f, err := os.OpenFile(logfile, os.O_WRONLY|os.O_APPEND, 0)
	y.check(err == nil, "cannot append selected service change")
	_, err = f.WriteString("systemd[1]: shop.service: Failed with result 'exit-code'.\n")
	y.check(err == nil && f.Close() == nil, "cannot finish selected service change")
	custom.supervisor("start", "--allow-system-export", logfile)
	y.until("a post-restore receipt without re-enrollment", func() bool {
		return custom.count(second, "service_failed") == 1 && custom.count(second, "heartbeat") > prior
	})
	custom.supervisor("pause")
	y.check(custom.count(second, "service_start") == 1 && custom.count(second, "login") == 1 && custom.pending() == 0 &&
		minimal.pending() > 0, "resumed records were lost or duplicated")
	y.call(true, "stop")
	t.Log("paired restore preserved the old revocation and evidence, new owner access, same active certificate and exactly one fresh service failure")
}
