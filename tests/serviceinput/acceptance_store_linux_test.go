//go:build linux && bluesoc_service_lab && cgo

// A stronger A13 check when the developer has a Linux CGO cross compiler.
// Both the complete product Store and the installed pair run in one guest.
package serviceinput_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

func installedJournal(t *testing.T, name, receiverSpace string) (*trial, *app.Store, string) {
	t.Helper()
	requireGuest(t)
	dir := t.TempDir()
	var fs syscall.Statfs_t
	if syscall.Statfs(dir, &fs) != nil || fs.Bavail*uint64(fs.Bsize) < 544<<20 {
		t.Fatal("the guest needs the 512 MiB evidence reserve plus free space for this exercise")
	}
	s, err := app.Open(filepath.Join(dir, "service.db"), app.Seed{}, false)
	if err != nil {
		t.Fatal("cannot create disposable evidence store")
	}
	t.Cleanup(func() { s.DB.Close() })
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	if !server.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		t.Fatal("loopback required")
	}
	origin := "https://" + server.Listener.Addr().String()
	manager, err := s.EnableFleet(t.Context(), filepath.Join(dir, "receiver"), receiverSpace, "127.0.0.1", origin, "")
	if err != nil {
		t.Fatal("cannot initialize Fleet")
	}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.Config.Handler, server.TLS = manager.Handler(), manager.TLSConfig()
	server.StartTLS()
	x := &trial{t: t, manager: manager, url: server.URL, tools: "./" + name + "-tools", state: "./" + name + "-device"}
	x.command(true, setup, "install", "-dir", x.tools)
	x.checkPair()
	return x, s, dir
}

func TestCustomServiceToJournal(t *testing.T) {
	const receiverSpace, serviceSpace = "fleet-exercise", "svc-exercise"
	x, s, dir := installedJournal(t, "connected", receiverSpace)
	device := x.enrollDevice(receiverSpace, "custom")
	type object = map[string]any
	config, err := json.Marshal(object{"workspaces": []string{serviceSpace}, "inputs": []object{{
		"service": "shop", "workspace": serviceSpace, "environment": "lab", "source": "approved", "format": "linux",
		"resource": device.Alias, "expected_processes": []string{"sleep"},
		"fleet": object{"workspace": receiverSpace, "device_id": device.ID, "units": []string{"shop.service"}, "login_outcomes": true},
	}}})
	conf := filepath.Join(dir, "private-config.json")
	x.must(err == nil && os.WriteFile(conf, config, 0600) == nil, "cannot configure the authorized test source")
	x.must(s.ConfigureServices(t.Context(), conf, "lite", false, nil) == nil, "service setup failed")
	handler := s.Handler("127.0.0.1", http.NotFoundHandler())
	call := func(path string, input object) []byte {
		t.Helper()
		method := "POST"
		if input == nil {
			method = "GET"
		}
		body, err := json.Marshal(input)
		x.must(err == nil, "cannot create fixture request")
		r := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1/api/v1/"+path, bytes.NewReader(body))
		r.Header.Set("X-Workspace", serviceSpace)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, r)
		if reply.Code != 200 {
			t.Fatalf("local service request %s returned %d", path, reply.Code)
		}
		return reply.Body.Bytes()
	}
	call("services", object{"id": "shop", "environment": "lab", "name": "Example shop", "routes": []string{"/"}})
	call("services/shop/sources", object{"id": "approved", "resource": device.Alias, "format": "linux", "mode": "live"})
	stop := s.StartServiceWorkers(t.Context())
	defer stop()
	// The process is a known child of this test, never a host or user PID.
	child := exec.CommandContext(t.Context(), "/bin/sleep", "120")
	x.must(child.Start() == nil, "cannot start the permitted process")
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	pid := strconv.Itoa(child.Process.Pid)
	file := filepath.Join(dir, "fixture.log")
	const synthetic = "systemd[1]: Started shop.service - OMIT\n" +
		"systemd[1]: Started other.service - OMIT\n" +
		"sshd[10]: Accepted publickey for OMIT from 192.0.2.17 port 62000 ssh2\n"
	x.must(os.WriteFile(file, []byte(synthetic), 0600) == nil, "cannot write the synthetic service log")
	review := x.command(true, service, "review", x.tools, x.state, "--system-export", file, "--single-process", pid)
	x.must(bytes.Contains(review, []byte("single:"+pid)) && !x.active(), "incorrect local process selection or automatic start")
	start := func(action string) {
		x.command(true, service, action, x.tools, x.state, "--allow-system-export", file, "--allow-single-process", pid)
	}
	start("start")
	count := func(kind string) int {
		var n int
		x.must(s.DB.QueryRow("SELECT count(*) FROM events WHERE w=? AND json_extract(data,'$.kind')=?", serviceSpace, kind).Scan(&n) == nil,
			"cannot inspect minimized evidence")
		return n
	}
	defer func() {
		if t.Failed() {
			var status, reason string
			_ = s.DB.QueryRow("SELECT json_extract(stats,'$.status'),json_extract(stats,'$.reason') FROM service_inputs WHERE w=?", serviceSpace).Scan(&status, &reason)
			t.Logf("reader=%s reason=%s heartbeat=%d unit=%d process=%d login=%d", status, reason,
				count("heartbeat"), count("service_start"), count("process_observed"), count("login"))
		}
	}()
	x.until("service, heartbeat, process and login in the SQLite journal", func() bool {
		return count("heartbeat") >= 1 && count("service_start") == 1 && count("process_observed") == 1 && count("login") == 1
	})
	before := count("heartbeat")
	start("restart")
	x.until("the explicit Custom restart", func() bool { return count("heartbeat") > before })
	x.must(count("login") == 1 && count("service_start") == 1, "restarted collector reimported the log")
	appendFile, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	x.must(err == nil, "cannot append approved unit change")
	_, err = appendFile.WriteString("systemd[1]: shop.service: Failed with result 'exit-code'.\n")
	x.must(appendFile.Close() == nil && err == nil, "cannot finish approved unit change")
	x.until("new evidence without the browser", func() bool { return count("service_failed") == 1 })
	var page struct{ Events []model.Event }
	data := call("services/shop/events", nil)
	x.must(json.Unmarshal(data, &page) == nil && len(page.Events) >= 6, "missing events in the service API")
	var originals string
	x.must(s.DB.QueryRow("SELECT group_concat(raw) FROM originals WHERE w=?", serviceSpace).Scan(&originals) == nil,
		"cannot inspect stored originals")
	for _, private := range []string{"other.service", "192.0.2.17", "OMIT", device.ID, "device_id", "process_start_marker", "src_ip", "host_alias", "pid", "original_sha256", file} {
		x.must(!strings.Contains(string(data)+originals, private), "non-minimal service evidence")
	}
	for _, query := range []string{"auth=success", "kind=service_failed", "process=sleep"} {
		x.must(json.Unmarshal(call("services/shop/events?"+query, nil), &page) == nil && len(page.Events) > 0, "missing approved event in search")
	}
	worker := x.worker()
	x.must(worker > 1 && syscall.Kill(worker, syscall.SIGKILL) == nil, "cannot interrupt the test's own service worker")
	x.until("stop for fresh PID consent", func() bool { return !x.active() && !x.queue().Approximate })
	x.must(x.worker() == 0, "a PID selection was automatically reused")
	x.command(true, x.agent(), "flush", "-state", x.state)
	x.must(x.queue().Pending == 0, "unacknowledged connected queue")
	x.must(x.manager.Revoke(receiverSpace, device.ID) == nil, "cannot revoke the connected test device")
	x.command(true, setup, "remove", "-dir", x.tools)
	x.must(count("service_failed") == 1, "removal changed server evidence")
	t.Logf("real installed pair, mTLS, SQLite and service API: heartbeat=%d process=%d selected service start=1 failure=1 login=1, separate PID consent",
		count("heartbeat"), count("process_observed"))
}
