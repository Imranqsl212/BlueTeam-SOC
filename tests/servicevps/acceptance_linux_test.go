//go:build linux && bluesoc_site_lab

// Run only in the read-only, networkless Linux guest created by verify-site.py.
package servicevps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	home  = "/tmp/authorized"
	space = "svc-site"
	api   = "/api/v1/services"
)

type object = map[string]any

type trial struct {
	t                 *testing.T
	kit, root, origin string
	token, approval   string
	client            http.Client
}

func newTrial(t *testing.T, folder string, port int) *trial {
	t.Helper()
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 12000 || os.Getenv("HOME") != home ||
		os.Getenv("GUEST_ARCH") != runtime.GOARCH || os.Getenv("BLUESOC_SITE_LAB") != "isolated" {
		t.Fatal("use the isolated site guest")
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(home, &fs) != nil || fs.Bavail*uint64(fs.Bsize) < 544<<20 {
		t.Fatal("the guest needs the 512 MiB evidence reserve plus free test space")
	}
	return &trial{t: t, kit: home + "/bluesoc-vps", root: home + "/" + folder, origin: fmt.Sprintf("http://127.0.0.1:%d", port),
		client: http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 4 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (x *trial) check(ok bool, reason string) {
	x.t.Helper()
	if !ok {
		x.t.Fatal(reason)
	}
}

func (x *trial) call(ok bool, action string, extra ...string) string {
	x.t.Helper()
	ctx, stop := context.WithTimeout(x.t.Context(), 45*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, x.kit+"/bluesoc-vps", append([]string{action, x.root}, extra...)...)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	// Do not echo child diagnostics, which could contain local paths.
	if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != ok {
		x.t.Fatalf("%s returned unexpected status, want success %v: %v", action, ok, err)
	}
	if x.token != "" {
		x.check(!bytes.Contains(output, []byte(x.token)), "a command exposed the access credential")
	}
	return strings.TrimSpace(string(output))
}

func (x *trial) private(name string) []byte {
	x.t.Helper()
	path := filepath.Join(x.root, name)
	file, err := os.Lstat(path)
	x.check(err == nil && file.Mode().IsRegular() && file.Mode().Perm() == 0600, "expected an owner-only regular file")
	data, err := os.ReadFile(path)
	x.check(err == nil, "cannot read a private test fixture")
	return data
}

func (x *trial) init(extra ...string) {
	x.t.Helper()
	message := x.call(true, "init", extra...)
	x.token = strings.TrimSpace(string(x.private("owner.token")))
	x.check(len(x.token) == 64 && !strings.Contains(message, x.token), "missing or exposed owner credential")
	x.check(!bytes.Contains(x.private("access.json"), []byte(x.token)), "policy included a reusable credential")
	x.call(false, "init", extra...)
	x.check(x.call(true, "status") == "stopped", "initialization started a service")
	x.review()
	for _, file := range []string{"nginx", "app", "linux"} {
		x.check(len(x.private("inputs/"+file+".jsonl")) == 0, "non-empty source in a fresh profile")
	}
	x.call(false, "start")
	x.call(false, "start", "--approve", strings.Repeat("0", 64))
	_, err := os.Lstat(x.root + "/evidence/site.db")
	x.check(os.IsNotExist(err), "a database was created without approval")
}

func (x *trial) review() {
	x.t.Helper()
	message := x.call(true, "review")
	match := regexp.MustCompile(`(?m)^approval ([0-9a-f]{64})$`).FindStringSubmatch(message)
	x.check(len(match) == 2 && strings.Contains(message, x.origin), "incomplete consent details")
	x.approval = match[1]
}

func (x *trial) start(action string) {
	x.t.Helper()
	want := "ready " + x.origin + " " + space
	x.check(x.call(true, action, "--approve", x.approval) == want && x.call(true, "status") == want, "site readiness not confirmed")
}

func (x *trial) request(path, w, token string, body object, want int) []byte {
	x.t.Helper()
	method := "GET"
	var data []byte
	if body != nil {
		method = "POST"
		data, _ = json.Marshal(body)
	}
	r, err := http.NewRequestWithContext(x.t.Context(), method, x.origin+path, bytes.NewReader(data))
	x.check(err == nil, "cannot construct the loopback request")
	r.Header.Set("Origin", x.origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Workspace", w)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := x.client.Do(r)
	x.check(err == nil, "private site unavailable")
	defer res.Body.Close()
	if res.StatusCode != want {
		x.t.Fatalf("site %s %s returned %d, expected %d", method, path, res.StatusCode, want)
	}
	out, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	x.check(err == nil && !bytes.Contains(out, []byte(x.token)), "invalid or confidential response")
	return out
}

func (x *trial) service(path string, body object) []byte {
	x.t.Helper()
	return x.request(api+path, space, x.token, body, http.StatusOK)
}

func (x *trial) register() {
	x.t.Helper()
	x.service("", object{"id": "site", "name": "Private shop", "environment": "production", "routes": []string{"/api/orders"}})
	for _, item := range []struct{ format, id, resource string }{
		{"nginx", "edge", "edge-vps"}, {"app", "backend", "app-vps"}, {"linux", "node", "linux-vps"},
	} {
		x.service("/site/sources", object{"id": item.id, "format": item.format,
			"resource": item.resource, "mode": "live", "trusted_request_id": item.format != "linux"})
	}
}

func (x *trial) send(format, id string, fields object) {
	x.t.Helper()
	fields["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	fields["id"] = id
	data, err := json.Marshal(fields)
	x.check(err == nil, "cannot encode a synthetic record")
	f, err := os.OpenFile(x.root+"/inputs/"+format+".jsonl", os.O_WRONLY|os.O_APPEND, 0)
	x.check(err == nil, "cannot append to a synthetic input")
	_, err = f.Write(append(data, '\n'))
	x.check(f.Close() == nil && err == nil, "cannot finish synthetic input")
}

func (x *trial) until(reason string, fn func() bool) {
	x.t.Helper()
	limit := time.Now().Add(20 * time.Second)
	for time.Now().Before(limit) {
		if fn() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	x.t.Fatal("timed out waiting for " + reason)
}

func (x *trial) events(n int) [32]byte {
	x.t.Helper()
	var page struct{ Events []json.RawMessage }
	var raw []byte
	x.until(fmt.Sprintf("%d service records", n), func() bool {
		raw = x.service("/site/events", nil)
		x.check(json.Unmarshal(raw, &page) == nil && len(page.Events) <= n, "invalid page or unexpected extra records")
		return len(page.Events) == n
	})
	return digestRows(page.Events)
}

func digestRows(events []json.RawMessage) [32]byte {
	var data bytes.Buffer
	for _, row := range events {
		data.Write(row)
		data.WriteByte('\n')
	}
	return sha256.Sum256(data.Bytes())
}

// A restored snapshot retains the old export identities. Opening it in a
// new private profile must flag each live file mismatch without replacing
// any earlier evidence or reading the replacement files as a new stream.
func (x *trial) restored(expected [32]byte) {
	x.t.Helper()
	x.until("the two active readers to report changed export files", func() bool {
		var page struct{ Events []json.RawMessage }
		x.check(json.Unmarshal(x.service("/site/events", nil), &page) == nil, "invalid restored event page")
		var prior []json.RawMessage
		offline := map[string]bool{}
		for _, raw := range page.Events {
			var event struct {
				Kind  string
				Attrs struct {
					Source        string `json:"source_id"`
					State, Reason string
				}
			}
			x.check(json.Unmarshal(raw, &event) == nil, "invalid restored event")
			if event.Kind != "reader_status" {
				prior = append(prior, raw)
				continue
			}
			source := event.Attrs.Source
			x.check((source == "edge" || source == "backend") && !offline[source] &&
				event.Attrs.State == "offline" && event.Attrs.Reason == "file_changed",
				"unexpected transition for a restored source")
			offline[source] = true
		}
		x.check(len(prior) == 6 && digestRows(prior) == expected, "backup changed the six original observations")
		return len(offline) == 2
	})
}

func (x *trial) nodeRecords(n int) {
	x.t.Helper()
	var page struct{ Events []json.RawMessage }
	x.check(json.Unmarshal(x.service("/site/events?source_id=node", nil), &page) == nil &&
		len(page.Events) == n, "unexpected Linux source history")
}

// Only a child matching this guest's exact Lite executable and private
// control socket can participate in the abnormal-exit exercise.
func (x *trial) interrupt() {
	x.t.Helper()
	previous := x.private("session.json")
	var state struct{ Socket string }
	x.check(json.Unmarshal(previous, &state) == nil && state.Socket != "", "missing session metadata")
	list, err := os.ReadDir("/proc")
	x.check(err == nil, "guest process list unavailable")
	selected := 0
	for _, item := range list {
		pid, err := strconv.Atoi(item.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		data, err := os.ReadFile("/proc/" + item.Name() + "/cmdline")
		if err != nil || !bytes.Contains(data, []byte(x.kit+"/bluesoc-lite\x00serve\x00")) ||
			!bytes.HasSuffix(data, []byte("-control\x00"+state.Socket+"\x00")) {
			continue
		}
		x.check(selected == 0, "multiple matching workers")
		selected = pid
	}
	x.check(selected > 1 && syscall.Kill(selected, syscall.SIGKILL) == nil, "cannot interrupt this guest's private server")
	x.until("a replacement server after a forced exit", func() bool {
		after, err := os.ReadFile(x.root + "/session.json")
		if err != nil || bytes.Equal(previous, after) {
			return false
		}
		resp, err := x.client.Get(x.origin + "/health")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

func TestPrivateLiteSite(t *testing.T) {
	x := newTrial(t, "bluesoc-data", 8123)
	x.init()
	x.start("start")
	x.call(false, "start", "--approve", x.approval)
	x.call(false, "restart", "--approve", strings.Repeat("0", 64))
	index := x.request("/", "", "", nil, 200)
	x.check(bytes.Contains(index, []byte("app.js")), "embedded client missing")
	x.request(api, space, "", nil, 401)
	x.request(api, "demo-third-export", x.token, nil, 403)
	x.register()
	x.check(os.Remove(x.root+"/owner.token") == nil, "cannot retire the guest's transfer copy")
	t.Log("clean unprivileged setup, consent, embedded UI and scoped owner access")
	const id = "00112233445566778899aabbccddeeff"
	x.send("nginx", "edge-1", object{"method": "GET", "route": "/api/orders", "status": 200, "request_time": 0.025, "request_id": id})
	x.send("app", "app-1", object{"method": "GET", "route": "/api/orders", "status": 200, "latency_ms": 20, "request_id": id})
	x.send("linux", "node-1", object{"kind": "heartbeat"})
	x.events(3)
	var detail struct {
		Traffic struct{ Requests, Paired int }
	}
	x.check(json.Unmarshal(x.service("/site", nil), &detail) == nil && detail.Traffic.Requests == 1 &&
		detail.Traffic.Paired == 1, "request not counted exactly once")
	x.service("/site/sources/node/pause", object{})
	x.send("linux", "node-2", object{"kind": "heartbeat"})
	x.send("app", "app-2", object{"kind": "deploy"})
	x.events(4)
	x.nodeRecords(1)
	x.service("/site/sources/node/resume", object{})
	before := x.events(5)
	x.nodeRecords(2)
	previous := x.private("session.json")
	x.start("restart")
	x.check(!bytes.Equal(previous, x.private("session.json")) && x.events(5) == before, "restart lost or duplicated evidence")
	x.interrupt()
	x.check(x.events(5) == before, "evidence changed during crash recovery")
	x.service("/site/sources/node/revoke", object{})
	x.send("linux", "node-3", object{"kind": "shutdown"})
	x.send("app", "app-3", object{"kind": "deploy"})
	before = x.events(6)
	x.nodeRecords(2)
	t.Log("three real JSONL readers, paired count one, pause, catch-up, restart, process recovery and revocation")

	snapshot := home + "/bluesoc-snapshots/site.db"
	x.check(os.Mkdir(filepath.Dir(snapshot), 0700) == nil, "a fresh snapshot directory is required")
	x.call(false, "backup", snapshot)
	x.call(true, "stop")
	x.check(x.call(true, "status") == "stopped", "site did not stop")
	x.call(true, "backup", snapshot)
	x.call(false, "backup", snapshot)
	x.kit = home + "/upgrade"
	x.review()
	x.start("start")
	x.check(x.events(6) == before, "replacing the kit changed stored observations")
	x.send("app", "app-4", object{"kind": "deploy"})
	afterUpgrade := x.events(7)
	x.call(false, "replace-source", "linux", "node_two")
	x.call(true, "stop")
	oldConfig := x.private("service-inputs.json")
	oldExport := x.private("inputs/linux.jsonl")
	oldDB := sha256.Sum256(x.private("evidence/site.db"))
	for _, id := range []string{"node", "edge", "example-app", "wrong id"} {
		x.call(false, "replace-source", "linux", id)
	}
	x.check(bytes.Equal(oldConfig, x.private("service-inputs.json")), "invalid replacement changed the service inputs")
	x.call(true, "replace-source", "linux", "node_two")
	x.call(false, "replace-source", "linux", "node_two")
	x.check(bytes.Equal(oldExport, x.private("inputs/linux.jsonl")) &&
		oldDB == sha256.Sum256(x.private("evidence/site.db")) &&
		len(x.private("inputs/replacement-node_two.jsonl")) == 0,
		"preparing a replacement changed previous data or copied an earlier export")
	x.call(false, "start", "--approve", x.approval)
	x.review()
	x.start("start")
	x.check(x.events(7) == afterUpgrade, "provisioning a source changed prior service evidence")
	x.service("/site/sources", object{"id": "node_two", "format": "linux", "resource": "linux-vps", "mode": "live"})
	x.send("replacement-node_two", "fresh-heartbeat", object{"kind": "heartbeat"})
	x.events(8)
	x.nodeRecords(2)
	x.call(true, "stop")
	t.Log("stopped-only replacement, new export and approval, unchanged old file and database, one new authorized observation")

	copy := newTrial(t, "bluesoc-restore", 8134)
	copy.init("--port", "8134")
	copy.call(true, "restore", snapshot)
	copy.call(false, "restore", snapshot)
	copy.review()
	copy.start("start")
	copy.check(copy.token != x.token, "the restored site reused the live owner's access")
	copy.restored(before)
	copy.call(true, "stop")
	t.Log("same-version replacement, backup and restore matched all six observations, two changed-file markers and distinct owner access")
}

func TestReviewChangedInputAndOptionalInbox(t *testing.T) {
	x := newTrial(t, "second site", 8141)
	x.call(false, "init", "--port", "19120", "--inbox")
	x.init("--port", "8141", "--inbox")
	var cfg struct {
		Receivers []struct {
			Workspace, Service, ID, Channel string
			Port                            int
		}
	}
	x.check(json.Unmarshal(x.private("service-inputs.json"), &cfg) == nil && len(cfg.Receivers) == 1, "inbox configuration missing")
	target := cfg.Receivers[0]
	x.check(target.Workspace == space && target.Service == "site" && target.ID == "duty" &&
		target.Channel == "webhook" && target.Port == 19120, "unexpected inbox target")
	old := x.approval
	path := x.root + "/inputs/linux.jsonl"
	x.check(os.Rename(path, path+".earlier") == nil && os.WriteFile(path, nil, 0600) == nil, "cannot replace the exercise file")
	x.call(false, "start", "--approve", old)
	x.review()
	x.check(x.approval != old, "a different file reused the prior approval")
	x.call(false, "rotate-owner")
	x.check(strings.TrimSpace(string(x.private("owner.token"))) == x.token, "existing transfer credential was overwritten")
	x.start("start")
	x.service("", nil)
	x.check(os.Remove(x.root+"/owner.token") == nil, "cannot retire the temporary credential")
	x.call(false, "rotate-owner")
	x.call(true, "stop")
	old = x.token
	message := x.call(true, "rotate-owner")
	x.token = strings.TrimSpace(string(x.private("owner.token")))
	x.check(len(x.token) == 64 && x.token != old && !strings.Contains(message, x.token), "invalid or exposed replacement credential")
	x.call(false, "start", "--approve", x.approval)
	x.review()
	x.start("start")
	x.request(api, space, old, nil, 401)
	x.service("", nil)
	x.call(true, "stop")
	t.Log("stopped owner rotation, old approval and credential retired, new local access checked")
	t.Log("changed export requires reapproval, optional local recipient provisioned without sending a message")
}
