//go:build linux && bluesoc_service_lab

// Execute only inside the clean, networkless guest created by verify-agent.py.
package serviceinput_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/readers"
)

const (
	setup     = "./kit/bluesoc-setup"
	service   = "./kit/bluesoc-service"
	consent   = "--allow-health"
	workspace = "node-exercise"
)

// This receiver uses the product mTLS handler and endpoint decoder. Only
// the final storage callback is replaced with a bounded in-memory oracle.
type receiver struct {
	sync.Mutex
	offline                   bool
	device, profile, unit     string
	lastChange                string
	accepted, pending         map[uint64][32]byte
	health, replayed, changes int
	invalid                   bool
}

func (r *receiver) deliver(_ context.Context, d fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
	r.Lock()
	defer r.Unlock()
	bad := func() (fleet.Receipt, error) {
		r.invalid = true
		return fleet.Receipt{}, fleet.ErrInvalid
	}
	if d.Workspace != workspace || d.OS != "linux" || d.Arch != runtime.GOARCH || d.Profile != r.profile ||
		(r.device != "" && d.ID != r.device) || len(r.accepted)+len(r.pending) > 256 {
		return bad()
	}
	r.device = d.ID
	var receipt fleet.Receipt
	for _, raw := range rows {
		var row struct {
			Device   string `json:"device_id"`
			Sequence uint64
			Kind     string
			Service  string
			Change   string
			Profile  string `json:"collection_profile"`
			Process  string `json:"process_visibility"`
			Metrics  string `json:"metrics_visibility"`
			Network  string `json:"network_visibility"`
			Source   string `json:"security_event_visibility"`
		}
		if _, err := readers.Convert("endpoint", string(raw)+"\n"); err != nil || json.Unmarshal(raw, &row) != nil || row.Device != d.ID {
			return bad()
		}
		switch row.Kind {
		case "endpoint_registration", "connection_test":
		case "endpoint_health":
			source := "disabled"
			if r.profile == "custom" {
				source = "polling"
			}
			if row.Profile != r.profile || row.Process != "disabled" || row.Metrics != "disabled" ||
				row.Network != "disabled" || row.Source != source {
				return bad()
			}
		case "service_change":
			if r.profile != "custom" || row.Service != r.unit ||
				(row.Change != "started" && row.Change != "stopped") || bytes.Contains(raw, []byte("OMIT")) {
				return bad()
			}
		default:
			return bad()
		}
		digest := sha256.Sum256(raw)
		if old, ok := r.pending[row.Sequence]; ok && old != digest {
			return bad()
		}
		if r.offline {
			r.pending[row.Sequence] = digest
			continue
		}
		if old, ok := r.accepted[row.Sequence]; ok {
			if old != digest {
				return bad()
			}
			receipt.Duplicates++
			continue
		}
		if _, ok := r.pending[row.Sequence]; ok {
			delete(r.pending, row.Sequence)
			r.replayed++
		}
		r.accepted[row.Sequence] = digest
		receipt.Accepted++
		if row.Kind == "endpoint_health" {
			r.health++
		} else if row.Kind == "service_change" {
			r.changes++
			r.lastChange = row.Change
		}
	}
	if r.offline {
		return fleet.Receipt{}, fleet.ErrUnavailable
	}
	return receipt, nil
}

func (r *receiver) outage(active bool) {
	r.Lock()
	defer r.Unlock()
	r.offline = active
}

type counts struct{ accepted, pending, replayed, health, changes int }

func (r *receiver) counts(t *testing.T) counts {
	t.Helper()
	r.Lock()
	defer r.Unlock()
	if r.invalid {
		t.Fatal("the receiver rejected a record or saw a changed retry")
	}
	return counts{len(r.accepted), len(r.pending), r.replayed, r.health, r.changes}
}

type trial struct {
	t            *testing.T
	r            *receiver
	manager      *fleet.Manager
	url          string
	tools, state string
}

func requireGuest(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 12000 || os.Getenv("BLUESOC_SERVICE_LAB") != "isolated" ||
		os.Getenv("HOME") != "/tmp/authorized" || os.Getenv("GUEST_ARCH") != runtime.GOARCH {
		t.Fatal("use the networkless Linux service exercise")
	}
}

func isolated(t *testing.T, tools, state, profile string) *trial {
	t.Helper()
	return isolatedUnit(t, tools, state, profile, "exercise.service")
}

func isolatedUnit(t *testing.T, tools, state, profile, unit string) *trial {
	t.Helper()
	requireGuest(t)
	r := &receiver{profile: profile, unit: unit, accepted: make(map[uint64][32]byte), pending: make(map[uint64][32]byte)}
	m, err := fleet.Open(filepath.Join(t.TempDir(), "receiver"), []string{"127.0.0.1", "::1"}, r.deliver)
	if err != nil {
		t.Fatal("cannot create a disposable receiver")
	}
	s := httptest.NewUnstartedServer(m.Handler())
	if !s.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		s.Listener.Close()
		t.Fatal("loopback required")
	}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = m.TLSConfig()
	s.StartTLS()
	t.Cleanup(s.Close)
	return &trial{t, r, m, s.URL, tools, state}
}

func (x *trial) command(success bool, exe string, args ...string) []byte {
	x.t.Helper()
	ctx, stop := context.WithTimeout(x.t.Context(), 18*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != success {
		// Never print child output. It may contain private enrollment data.
		x.t.Fatalf("unexpected result for %s %s (expected success %v): %v", filepath.Base(exe), args[0], success, err)
	}
	return output
}

func (x *trial) must(ok bool, reason string) {
	x.t.Helper()
	if !ok {
		x.t.Fatal(reason)
	}
}

func (x *trial) until(reason string, check func() bool) {
	x.t.Helper()
	stop := time.Now().Add(18 * time.Second)
	for time.Now().Before(stop) {
		if check() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	x.t.Fatal("timed out waiting for " + reason)
}

func (x *trial) agent() string { return x.tools + "/bluesoc-agent" }

func (x *trial) checkPair() {
	x.t.Helper()
	x.command(true, setup, "verify", "-dir", x.tools)
	var info struct {
		Hashes map[string]string `json:"embedded_sha256"`
	}
	data, err := os.ReadFile("./kit/manifest.json")
	x.must(err == nil && json.Unmarshal(data, &info) == nil && len(info.Hashes) == 2, "missing package manifest")
	for _, name := range []string{"bluesoc-endpoint", "bluesoc-agent"} {
		raw, err := os.ReadFile(x.tools + "/" + name)
		x.must(err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == info.Hashes[name], "installed bytes differ from the manifest")
	}
}

func (x *trial) enroll() {
	x.t.Helper()
	x.enrollDevice(workspace, x.r.profile)
	c := x.r.counts(x.t)
	x.must(c.accepted == 2 && c.health == 0, "enrollment must not start health collection")
}

func (x *trial) writeGrant(space, profile, file string) string {
	x.t.Helper()
	spec := fleet.Spec{Alias: "sample-node", OS: "linux", Arch: runtime.GOARCH, Profile: profile}
	grant, err := x.manager.Grant(space, spec)
	x.must(err == nil, "could not issue a test grant")
	doc, err := json.Marshal(map[string]string{"origin": x.url, "ca_pem": x.manager.CAPEM(), "token": grant.Token,
		"expires_at": grant.ExpiresAt, "os": spec.OS, "arch": spec.Arch, "profile": spec.Profile, "alias": spec.Alias})
	x.must(err == nil, "cannot prepare test enrollment")
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	x.must(err == nil, "test grant already exists")
	_, err = f.Write(doc)
	x.must(f.Close() == nil && err == nil, "cannot write private grant")
	return grant.Token
}

func (x *trial) enrollDevice(space, profile string) fleet.Device {
	x.t.Helper()
	const file = "./enroll.json"
	token := x.writeGrant(space, profile, file)
	checked := x.command(true, x.agent(), "check", "-grant", file)
	x.must(!bytes.Contains(checked, []byte(token)) && len(x.manager.Devices(space)) == 0, "check consumed or exposed the grant")
	enrolled := x.command(true, x.agent(), "enroll", "-state", x.state, "-grant", file)
	x.must(!bytes.Contains(enrolled, []byte(token)) && os.Remove(file) == nil, "enrollment cleanup failed")
	x.command(true, x.agent(), "verify", "-state", x.state)
	devices := x.manager.Devices(space)
	x.must(len(devices) == 1 && devices[0].Version == "0.2.0", "receiver did not confirm the expected version")
	return devices[0]
}

type queue struct {
	Pending             int `json:"pending_records"`
	Approximate, Paused bool
	Ack                 uint64 `json:"acknowledged_through"`
}

func (x *trial) queue() queue {
	x.t.Helper()
	var q queue
	x.must(json.Unmarshal(x.command(true, x.agent(), "queue", "-state", x.state), &q) == nil, "bad queue response")
	return q
}

func (x *trial) active() bool {
	x.t.Helper()
	status := x.command(true, service, "status", x.tools, x.state)
	x.must(bytes.HasPrefix(status, []byte("supervisor=")), "missing supervisor status")
	return bytes.HasPrefix(status, []byte("supervisor=active\n"))
}

func (x *trial) start(action string) {
	x.t.Helper()
	before := x.r.counts(x.t).health
	x.command(true, service, action, x.tools, x.state, consent)
	x.until("a fresh mTLS health receipt", func() bool { return x.r.counts(x.t).health > before })
	x.must(x.active(), "service not active after fresh health")
}

func (x *trial) pauseAndDrain() {
	x.t.Helper()
	x.command(true, service, "pause", x.tools, x.state)
	paused := x.queue()
	x.must(!x.active() && !paused.Approximate && paused.Paused, "pause failed to stop both writers")
	x.command(false, service, "start", x.tools, x.state, consent)
	x.command(true, service, "foreground", x.tools, x.state, consent)
	x.must(x.queue() == paused, "service manager restarted collection during a local pause")
	x.command(true, service, "resume", x.tools, x.state)
	x.must(!x.active() && !x.queue().Approximate, "resume started a worker")
	x.command(true, x.agent(), "flush", "-state", x.state)
	q := x.queue()
	x.must(q.Pending == 0 && !q.Approximate && !q.Paused && q.Ack > 0, "queue did not drain")
}

func (x *trial) snapshot() map[string][32]byte {
	x.t.Helper()
	result := make(map[string][32]byte)
	for _, file := range []string{"identity.json", "collector/spool.jsonl", "collector/sequence", "collector/ack"} {
		data, err := os.ReadFile(x.state + "/" + file)
		x.must(err == nil, "missing enrollment or queue file")
		result[file] = sha256.Sum256(data)
	}
	return result
}

// Scope the crash exercise to the sole enrolled worker in this disposable
// guest. Never signal the collector, an unrelated process or the host.
func (x *trial) worker() int {
	x.t.Helper()
	location, err := filepath.Abs(x.agent())
	x.must(err == nil, "missing agent path")
	state, err := filepath.Abs(x.state)
	x.must(err == nil, "missing state path")
	needle := []byte(location + "\x00run\x00-state\x00" + state + "\x00")
	entries, err := os.ReadDir("/proc")
	x.must(err == nil, "guest procfs unavailable")
	pid := 0
	for _, entry := range entries {
		id, err := strconv.Atoi(entry.Name())
		if err != nil || id <= 1 || id == os.Getpid() {
			continue
		}
		args, err := os.ReadFile("/proc/" + entry.Name() + "/cmdline")
		if err != nil || !bytes.Contains(args, needle) {
			continue
		}
		x.must(pid == 0, "multiple service workers")
		pid = id
	}
	return pid
}

func (x *trial) recoverWorker() {
	x.t.Helper()
	x.r.outage(true)
	x.command(true, service, "start", x.tools, x.state, consent)
	x.until("a queued health record", func() bool { return x.r.counts(x.t).pending > 0 && x.queue().Pending > 0 })
	pid := x.worker()
	x.must(pid > 1 && syscall.Kill(pid, syscall.SIGKILL) == nil, "could not interrupt the isolated health worker")
	x.until("automatic restart", func() bool {
		newPID := x.worker()
		return newPID > 1 && newPID != pid && x.queue().Pending >= 2
	})
	x.r.outage(false)
	x.until("byte-identical queued delivery", func() bool {
		c := x.r.counts(x.t)
		return c.replayed > 0 && c.pending == 0 && x.queue().Pending == 0
	})
}

func (x *trial) upgrade(next string) {
	x.t.Helper()
	before := x.snapshot()
	for _, action := range []string{"update", "recover"} {
		x.command(true, setup, action, "-from", x.tools, "-dir", next)
	}
	x.tools = next
	x.checkPair()
	x.must(maps.Equal(before, x.snapshot()), "upgrade changed the enrolled identity or queue")
}

func (x *trial) revokeAndRemove(original, old string) {
	x.t.Helper()
	devices := x.manager.Devices(workspace)
	x.must(len(devices) == 1 && x.manager.Revoke(workspace, devices[0].ID) == nil, "revocation failed")
	x.until("receiver refusal and service stop", func() bool { return !x.active() && !x.queue().Approximate })
	before := x.snapshot()
	denied := x.command(false, x.agent(), "flush", "-state", x.state)
	x.must(bytes.Contains(denied, []byte(fleet.ErrRevoked.Error())), "missing explicit receiver rejection")
	x.command(true, setup, "remove", "-dir", x.tools)
	x.command(true, original, "remove", "-dir", old)
	for _, dir := range []string{x.tools, old} {
		_, err := os.Stat(dir)
		x.must(os.IsNotExist(err), "installed tools survived removal")
	}
	x.must(maps.Equal(before, x.snapshot()), "removal changed device data")
	c := x.r.counts(x.t)
	x.must(c.pending == 0, "unreconciled outage records")
	x.t.Logf("verified health=%d unique=%d replayed=%d unresolved_retries=%d, device and queue bytes retained", c.health, c.accepted, c.replayed, c.pending)
}

func TestCleanNodeService(t *testing.T) {
	x := isolated(t, "./tools", "./device", "minimal")
	version := x.command(true, setup, "version")
	x.must(strings.Contains(string(version), "0.2.0 linux/"+runtime.GOARCH), "incorrect installer target")
	x.command(true, setup, "install", "-dir", x.tools)
	x.checkPair()
	_, err := os.Stat(x.state)
	x.must(os.IsNotExist(err), "the installer created device state")
	x.enroll()
	preview := x.command(true, service, "review", x.tools, x.state)
	x.must(bytes.Contains(preview, []byte("No process inventory.")), "review did not describe the selected profile")
	x.command(false, service, "start", x.tools, x.state)
	export := filepath.Join(t.TempDir(), "custom.log")
	x.must(os.WriteFile(export, []byte("systemd[1]: Started exercise.service\n"), 0600) == nil, "cannot create control export")
	x.command(false, service, "review", x.tools, x.state, "--system-export", export)
	x.command(false, service, "start", x.tools, x.state, "--allow-system-export", export)
	x.must(!x.active() && x.r.counts(t).health == 0, "collection started without consent")
	t.Log("clean install, checked payload digests, grant, profile and consent gate")
	x.start("start")
	old := x.worker()
	x.command(false, service, "start", x.tools, x.state, consent)
	x.command(false, service, "restart", x.tools, x.state, "--allow-system-export", export)
	x.must(old > 1 && x.worker() == old, "a Minimal worker was replaced by a different collection scope")
	x.start("restart")
	next := x.worker()
	x.must(old > 1 && next > 1 && next != old, "the service worker did not change after restart")
	x.pauseAndDrain()
	t.Log("independent health receipts after start and restart, duplicate start refused, pause and resume checked")
	x.recoverWorker()
	x.pauseAndDrain()
	t.Log("unexpected worker termination during receiver outage recovered with an unchanged pending record")
	before := x.snapshot()
	x.command(true, x.agent(), "rotate", "-state", x.state)
	x.must(before["identity.json"] != x.snapshot()["identity.json"], "certificate rotation did not replace the credential")
	t.Log("rotated the certificate before updating the installed pair")
	x.upgrade("./next")
	x.start("start")
	x.revokeAndRemove(setup, "./tools")
}

func TestPreviousSetup(t *testing.T) {
	x := isolated(t, "./previous-tools", "./previous-device", "minimal")
	const previous = "/tmp/authorized/previous"
	if _, err := os.Stat(previous); os.IsNotExist(err) {
		t.Skip("supply the previous verified setup to check replacement")
	}
	x.command(true, previous, "install", "-dir", x.tools)
	x.command(true, previous, "verify", "-dir", x.tools)
	x.enroll()
	x.r.outage(true)
	x.command(false, x.agent(), "verify", "-state", x.state)
	x.must(x.queue().Pending == 1, "prior agent did not retain its pending marker")
	x.upgrade("./replacement")
	x.r.outage(false)
	x.command(true, x.agent(), "flush", "-state", x.state)
	x.must(x.r.counts(t).replayed == 1 && x.queue().Pending == 0, "replacement did not replay the exact pending record")
	x.start("start")
	x.revokeAndRemove(previous, "./previous-tools")
}

func TestCustomServiceSelection(t *testing.T) {
	x := isolated(t, "./custom-tools", "./custom-device", "custom")
	x.command(true, setup, "install", "-dir", x.tools)
	x.checkPair()
	x.enroll()
	denied := x.command(false, service, "start", x.tools, x.state, consent)
	x.must(bytes.Contains(denied, []byte("supports Minimal only")) && !x.active() && x.r.counts(t).health == 0,
		"the service selected a profile outside its authorized scope")
	dir := t.TempDir()
	export := filepath.Join(dir, "approved.log")
	other := filepath.Join(dir, "different.log")
	x.must(os.WriteFile(export, []byte("systemd[1]: Started exercise.service - OMIT\n"), 0600) == nil, "could not create synthetic export")
	x.must(os.WriteFile(other, []byte("systemd[1]: Started different.service\n"), 0600) == nil, "could not create control export")
	review := x.command(true, service, "review", x.tools, x.state, "--system-export", export)
	x.must(bytes.Contains(review, []byte("Profile custom on linux.")) && bytes.Contains(review, []byte("source IPs")) &&
		!bytes.Contains(review, []byte(export)) && !x.active(), "review did not describe and limit collection")
	x.command(false, service, "start", x.tools, x.state, "--system-export", export)
	x.command(false, service, "start", x.tools, x.state, "--allow-system-export", export, "--allow-single-process", "all")
	x.command(true, service, "start", x.tools, x.state, "--allow-system-export", export)
	x.until("approved service export", func() bool { return x.r.counts(t).changes == 1 })
	old := x.worker()
	x.command(false, service, "restart", x.tools, x.state, "--allow-system-export", other)
	x.command(false, service, "restart", x.tools, x.state, consent)
	x.must(old > 1 && old == x.worker(), "a changed selection stopped the earlier worker")
	x.command(true, service, "restart", x.tools, x.state, "--allow-system-export", export)
	x.until("health after Custom restart", func() bool { return x.r.counts(t).health >= 2 })
	x.must(x.r.counts(t).changes == 1, "restart reimported the first line")
	file, err := os.OpenFile(export, os.O_APPEND|os.O_WRONLY, 0)
	x.must(err == nil, "cannot append to the synthetic export")
	_, err = file.WriteString("systemd[1]: Stopped exercise.service.\n")
	x.must(file.Close() == nil && err == nil, "cannot finish the synthetic export")
	x.until("fresh service change", func() bool { return x.r.counts(t).changes == 2 })
	x.command(true, service, "pause", x.tools, x.state)
	x.must(!x.active() && x.queue().Paused, "Custom service did not stop")
	x.command(true, service, "resume", x.tools, x.state)
	x.command(true, x.agent(), "flush", "-state", x.state)
	x.must(x.queue().Pending == 0, "unacknowledged Custom queue")
	x.must(os.Rename(other, export) == nil, "could not simulate a replacement export")
	x.command(false, service, "start", x.tools, x.state, "--allow-system-export", export)
	x.must(!x.active(), "a replaced export started collection")
	t.Log("explicit Custom review, pinned file, two service changes across restart and mismatched selections refused")
	devices := x.manager.Devices(workspace)
	x.must(len(devices) == 1 && x.manager.Revoke(workspace, devices[0].ID) == nil, "could not revoke custom test profile")
	x.command(true, setup, "remove", "-dir", x.tools)
}
