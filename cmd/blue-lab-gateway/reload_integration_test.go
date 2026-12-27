//go:build unix

package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// Only the acknowledgement of the first return signal is simulated. All
// validation, observations, applications and reloads run on local Nginx.
type missedReturn struct {
	*process
	attempts int
}

func (r *missedReturn) reload() error {
	r.attempts++
	if r.attempts == 2 {
		return nil // the return signal never reached the guard
	}
	return r.process.reload()
}

func fixturePorts(t *testing.T) ports {
	t.Helper()
	app := func() int {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || (r.URL.Path != "/api/login" && r.URL.Path != "/api/orders") {
				http.Error(w, "unexpected control", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().(*net.TCPAddr).Port
	}
	p := ports{ShopUpstream: app(), SecondUpstream: app()}
	for _, ptr := range []*int{&p.Shop, &p.Second} {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		*ptr = listener.Addr().(*net.TCPAddr).Port
	}
	return p
}

func TestNginxLostReturnSignal(t *testing.T) {
	exe, binary := os.Getenv("BLUE_TEST_GATEWAY"), os.Getenv("BLUE_TEST_NGINX")
	if exe == "" && binary == "" {
		t.Skip("set BLUE_TEST_GATEWAY and BLUE_TEST_NGINX for a private Nginx test")
	}
	if !filepath.IsAbs(exe) || !filepath.IsAbs(binary) || os.Geteuid() == 0 {
		t.Fatal("use unprivileged private gateway and Nginx binaries at absolute paths")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepare(dir); err != nil {
		t.Fatal(err)
	}
	p := fixturePorts(t)
	r := &missedReturn{process: &process{dir: dir, binary: binary}}
	e := &engine{proc: r, observer: newObserver(p), dir: dir, ports: p, now: time.Now}
	if err := e.open(); err != nil {
		t.Fatal(err)
	}
	// Invoke the lab's real child guard instead of this Go test executable.
	cmd := exec.Command(exe, "guard", "-lab", dir, binary)
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		pipe.Close()
		t.Fatal(err)
	}
	r.pipe, r.done = pipe, make(chan error, 1)
	go func() { r.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if err := r.stop(); err != nil {
			t.Error("private guard failed to stop", err)
		}
	})
	initial := e.verify(true)
	if !initial.Verified || initial.Mode != gw.Observe {
		t.Fatal(initial)
	}
	applied := e.execute(gw.Command{Action: "apply", Request: gw.Request{
		OperationID: "missed_return", ExpectedVersion: initial.Version,
	}})
	active := applied.State
	if applied.Error != "" || !active.Verified || active.Mode != gw.Active || active.Controls.Login != 429 {
		t.Fatal(applied)
	}
	begin := time.Now()
	unknown := e.execute(gw.Command{Action: "rollback", Request: gw.Request{OperationID: active.OperationID}})
	if unknown.Error != "unconfirmed" || unknown.State.Reason != "revision_unobserved" ||
		unknown.State.Verified || r.attempts != 2 || !e.observer.live(active, true) {
		t.Fatal("missed return was not detected", unknown)
	}
	controls, ok := e.observer.controls(active)
	if !ok || controls.Login != 429 || controls.SecondVersion != active.Controls.SecondVersion {
		t.Fatal("previous revision was not enforcing", controls)
	}
	name := filepath.Join(dir, configName)
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(e.review.next))
	e.expire() // same path as the autonomous ticker, no status command
	ended := e.j.State
	after, err := os.Stat(name)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || r.attempts != 3 ||
		ended.Version != unknown.State.Version || !ended.Verified || ended.OperationID != active.OperationID ||
		ended.EndReason != "manual" || ended.Mode != gw.Observe || ended.EndedAt.IsZero() ||
		!ended.ExpiresAt.Equal(active.ExpiresAt) || ended.Controls.SecondVersion != active.Controls.SecondVersion {
		t.Fatal("return did not converge on the existing observation revision", err, r.attempts, ended)
	}
	elapsed := time.Since(begin)
	controls, ok = e.observer.controls(ended)
	if !ok || controls.Login != 200 || controls.Decision != "REJECTED_DRY_RUN" || controls.Orders != 200 || controls.Second != 200 {
		t.Fatal("return controls failed", controls)
	}
	e.expire()
	if r.attempts != 3 {
		t.Fatal("confirmation did not stop retries")
	}
	t.Logf("lost rollback signal to verified return %v, single retry, same file and expiry, login=200 orders=200 second=200", elapsed)
}
