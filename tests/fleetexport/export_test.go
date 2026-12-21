// Package fleetexport exercises a real, explicitly selected Blue SOC executable.
// It never starts an agent or collector. All client identities are ephemeral.
package fleetexport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

const workspace = "fleet-export-lab"

type lab struct {
	t      *testing.T
	root   string
	binary string
}

func TestFleetExportHelpStatesOfflineContract(t *testing.T) {
	l := newLab(t)
	cmd := l.command(t.Context(), "fleet-export", "-h")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal("fleet-export help failed")
	}
	text := string(output)
	for _, expected := range []string{"EXISTING_INDEXED_RECEIVER", "NEW_DIRECTORY", "Stop all receivers", "16 MiB", "without truncating"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("fleet-export help omitted %q", expected)
		}
	}
}

func newLab(t *testing.T) *lab {
	t.Helper()
	path := os.Getenv("BLUESOC_FLEET_EXPORT_BINARY")
	if path == "" {
		t.Skip("set BLUESOC_FLEET_EXPORT_BINARY to the built local server to exercise the CLI")
	}
	info, err := os.Lstat(path)
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Size() > 96<<20 {
		t.Fatal("expected an absolute path to a local server binary")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("cannot read server")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if pin := os.Getenv("BLUESOC_FLEET_EXPORT_SHA256"); pin != "" && hash != pin {
		t.Fatal("server digest changed")
	}
	t.Logf("server sha256=%s, disposable database, loopback receivers only", hash)
	root := t.TempDir()
	file := filepath.Join(root, filepath.Base(path))
	if err := os.WriteFile(file, data, 0700); err != nil {
		t.Fatal("cannot stage local binary")
	}
	return &lab{t, root, file}
}

func (l *lab) command(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, l.binary, args...)
	c.Dir = l.root
	c.Env = []string{"HOME=" + l.root, "TMPDIR=" + l.root, "LC_ALL=C", "PATH=" + l.root}
	return c
}

type receiver struct {
	*lab
	commandProcess *exec.Cmd
	done           chan struct{}
	err            error
	origin, tls    string
}

var endpoint = regexp.MustCompile(`https?://127\.0\.0\.1:[0-9]+`)

func (l *lab) serve(ctx context.Context, dir, db string, indexed bool) *exec.Cmd {
	args := []string{"serve", "-profile", "lite", "-port", "0", "-db", db, "-fleet-workspace", workspace, "-fleet-dir", dir, "-fleet-listen", "127.0.0.1:0"}
	if indexed {
		args = append(args, "-fleet-indexed")
	}
	return l.command(ctx, args...)
}

func (l *lab) start(dir, db string, indexed bool) *receiver {
	l.t.Helper()
	return l.ready(l.serve(context.Background(), dir, db, indexed))
}

func (l *lab) ready(cmd *exec.Cmd) *receiver {
	l.t.Helper()
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		l.t.Fatal("cannot start disposable receiver")
	}
	s := &receiver{lab: l, commandProcess: cmd, done: make(chan struct{})}
	lines := make(chan string, 2)
	go func() {
		scanner := bufio.NewScanner(stdout)
		count := 0
		for scanner.Scan() {
			if address := endpoint.FindString(scanner.Text()); address != "" && count < 2 {
				lines <- address
				count++
			}
		}
		s.err = cmd.Wait()
		close(s.done)
	}()
	l.t.Cleanup(func() {
		select {
		case <-s.done:
			return
		default:
			_ = cmd.Process.Kill()
		}
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			l.t.Error("disposable receiver did not exit")
		}
	})
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for s.origin == "" || s.tls == "" {
		select {
		case addr := <-lines:
			if strings.HasPrefix(addr, "https://") {
				s.tls = addr
			} else {
				s.origin = addr
			}
		case <-s.done:
			if strings.Contains(diagnostic.String(), "operation not permitted") {
				l.t.Fatal("receiver reported an operation denied by the test host")
			}
			l.t.Fatal("receiver exited before readiness")
		case <-timer.C:
			l.t.Fatal("receiver readiness timeout")
		}
	}
	s.devices()
	return s
}

func (s *receiver) stop(crash bool) {
	s.t.Helper()
	var err error
	if crash {
		err = s.commandProcess.Process.Kill()
	} else {
		err = s.commandProcess.Process.Signal(os.Interrupt)
	}
	if err != nil {
		s.t.Fatal("cannot stop test receiver")
	}
	select {
	case <-s.done:
		if (s.err != nil) != crash {
			s.t.Fatal("unexpected receiver exit")
		}
	case <-time.After(10 * time.Second):
		s.t.Fatal("receiver shutdown timeout")
	}
}

func (s *receiver) api(path string, body, out any) {
	s.t.Helper()
	method := http.MethodGet
	var payload []byte
	if body != nil {
		method = http.MethodPost
		payload, _ = json.Marshal(body)
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.origin+"/api/v1/fleet"+path, bytes.NewReader(payload))
	if err != nil {
		s.t.Fatal("cannot build local request")
	}
	req.Header.Set("X-Workspace", workspace)
	req.Header.Set("Origin", s.origin)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		s.t.Fatal("loopback receiver not reachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("unexpected local response for %s: %d", path, resp.StatusCode)
	}
	if out != nil && json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		s.t.Fatal("malformed local response")
	}
}

func (s *receiver) devices() []fleet.Device {
	s.t.Helper()
	var state struct {
		Devices []fleet.Device
		Origin  string
	}
	s.api("", nil, &state)
	if state.Origin != s.tls {
		s.t.Fatal("unexpected receiver origin")
	}
	return state.Devices
}

func (s *receiver) register(name string) (fleet.Identity, string) {
	s.t.Helper()
	var invitation struct {
		Origin, Token string
		CA            string `json:"ca_pem"`
		Expected      string `json:"expected_device_id"`
	}
	s.api("/grants", fleet.Spec{Alias: name, OS: "linux", Arch: "arm64", Profile: "minimal"}, &invitation)
	if invitation.Origin != s.tls {
		s.t.Fatal("unexpected grant origin")
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), 5*time.Second)
	defer cancel()
	id, err := fleet.Enroll(ctx, s.tls, invitation.CA, invitation.Token)
	if err != nil || id.Device.ID == "" || id.Device.ID != invitation.Expected {
		s.t.Fatal("synthetic enrollment failed")
	}
	return id, invitation.CA
}

func (s *receiver) checkCertificate(id fleet.Identity, ca string, revoked bool) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 5*time.Second)
	defer cancel()
	_, err := fleet.Send(ctx, s.tls, ca, id, nil, "0.2.0")
	if revoked && !errors.Is(err, fleet.ErrRevoked) || !revoked && err != nil {
		s.t.Fatal("unexpected empty heartbeat result")
	}
}

func registry(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	result := map[string][32]byte{}
	for _, name := range []string{"authority.pem", "registry.json", "registry.db", "links.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("cannot read test registry component %s", name)
		}
		result[name] = sha256.Sum256(data)
	}
	return result
}

func (l *lab) export(dir, dst string) (int, string) {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(l.t.Context(), 5*time.Second)
	defer cancel()
	cmd := l.command(ctx, "fleet-export", "-fleet-dir", dir, "-file", dst)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil || cmd.ProcessState == nil || err != nil && cmd.ProcessState.ExitCode() <= 0 {
		l.t.Fatal("export did not terminate normally")
	}
	return cmd.ProcessState.ExitCode(), strings.TrimSpace(string(out))
}

func TestLiveIndexedReceiverRefusesExport(t *testing.T) {
	l := newLab(t)
	dir := filepath.Join(l.root, "receiver")
	db := filepath.Join(l.root, "lite.db")
	s := l.start(dir, db, true)
	active, ca := s.register("retained")
	denied, _ := s.register("withdrawn")
	s.api("/revoke", map[string]string{"id": denied.Device.ID}, nil)
	s.checkCertificate(active, ca, false)
	s.checkCertificate(denied, ca, true)
	devices := s.devices()
	if len(devices) != 2 {
		t.Fatal("expected two identities")
	}
	before := registry(t, dir)
	dst := filepath.Join(l.root, "while-live")
	code, message := l.export(dir, dst)
	_, statErr := os.Lstat(dst)
	unchanged := reflect.DeepEqual(before, registry(t, dir)) && reflect.DeepEqual(devices, s.devices())
	s.checkCertificate(active, ca, false)
	s.checkCertificate(denied, ca, true)
	current := s.devices()
	s.stop(false)
	t.Logf("indexed Lite: healthy before and after, live export exit=%d, destination_exists=%t, registry_unchanged=%t, active=1 revoked=1", code, statErr == nil, unchanged)
	if code == 0 || !strings.Contains(message, "stop all receivers") || !os.IsNotExist(statErr) || !unchanged {
		t.Fatal("live registry must reject offline export without creating a destination")
	}
	before = registry(t, dir)
	if code, _ := l.export(dir, dst); code != 0 || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("stopped export failed or changed source data")
	}
	// Check the raw copy before pairing. A later pairing can also restore
	// revocations from the evidence database, masking an incomplete export.
	data, err := os.ReadFile(filepath.Join(dst, "registry.json"))
	var snapshot struct {
		Version int
		Devices map[string]fleet.Device
	}
	if err != nil || json.Unmarshal(data, &snapshot) != nil || snapshot.Version != 1 || len(snapshot.Devices) != 2 {
		t.Fatal("invalid legacy snapshot")
	}
	for _, d := range current {
		if !reflect.DeepEqual(d, snapshot.Devices[d.ID]) {
			t.Fatal("identity or revocation missing from legacy snapshot")
		}
	}
	if code, _ := l.export(dir, dst); code == 0 {
		t.Fatal("overwrote the legacy snapshot")
	}
	if again, err := os.ReadFile(filepath.Join(dst, "registry.json")); err != nil || !bytes.Equal(again, data) {
		t.Fatal("refused overwrite changed the snapshot")
	}
	legacy := l.start(dst, db, false)
	if !reflect.DeepEqual(current, legacy.devices()) {
		t.Fatal("legacy restart changed the identity set")
	}
	legacy.checkCertificate(active, ca, false)
	legacy.checkCertificate(denied, ca, true)
	legacy.stop(false)
	t.Log("graceful stop, export to v1, overwrite refusal, paired restart, active and revoked mTLS checks passed")
}

func (l *lab) expectBusy(dir, dst string) {
	l.t.Helper()
	code, message := l.export(dir, dst)
	if _, err := os.Lstat(dst); code == 0 || !strings.Contains(message, "stop all receivers") || !os.IsNotExist(err) {
		l.t.Fatal("expected immediate busy refusal without creating the destination")
	}
}

func TestAllReceiverProcessesMustStop(t *testing.T) {
	l := newLab(t)
	dir, db := filepath.Join(l.root, "receiver"), filepath.Join(l.root, "lite.db")
	dst := filepath.Join(l.root, "rollback")
	first := l.start(dir, db, true)
	id, ca := first.register("shared")
	// A relative alias in the receiver's working directory must hit the
	// same lock, while the two services may read the same identity.
	second := l.start("./receiver", db, true)
	second.checkCertificate(id, ca, false)
	l.expectBusy(dir, dst)
	first.stop(false)
	l.expectBusy("receiver", dst)
	second.checkCertificate(id, ca, false)
	second.stop(true)
	before := registry(t, dir)
	if code, _ := l.export(dir, dst); code != 0 || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("receiver crash left the registry locked or changed its contents")
	}
	t.Log("two shared receivers, two blocked exports, first graceful stop, last abrupt exit, offline export passed")
}

func (l *lab) expectStartBlocked(dir, db string, indexed bool) {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(l.t.Context(), 5*time.Second)
	defer cancel()
	cmd := l.serve(ctx, dir, db, indexed)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil || err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 ||
		!bytes.Contains(out, []byte("stop all receivers")) || endpoint.Match(out) {
		l.t.Fatal("competing receiver was not refused before readiness")
	}
}

// Pause the real CLI between acquiring its lifetime lock and entering the
// transaction. Synchronize on the kernel lock, not on a file or a fixed delay.
func (l *lab) exporting(dir, dst string) (release func(), exporter *exec.Cmd) {
	l.t.Helper()
	hold, err := privatefs.Lock(filepath.Join(dir, "registry.lock"), false)
	if err != nil {
		l.t.Fatal("cannot hold the disposable registry transaction")
	}
	l.t.Cleanup(func() { hold.Close() })
	ctx, cancel := context.WithTimeout(l.t.Context(), 30*time.Second)
	l.t.Cleanup(cancel)
	cmd := l.command(ctx, "fleet-export", "-fleet-dir", dir, "-file", dst)
	if err := cmd.Start(); err != nil {
		l.t.Fatal("cannot start exporter")
	}
	l.t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		time.Sleep(100 * time.Millisecond)
		probe, err := privatefs.TryLockShared(filepath.Join(dir, "receiver.lock"))
		if errors.Is(err, privatefs.ErrLockBusy) {
			return func() { hold.Close() }, cmd
		}
		if err != nil {
			l.t.Fatal("cannot probe lifetime lock")
		}
		probe.Close()
	}
	l.t.Fatal("exporter never obtained its lifetime lock")
	return nil, nil
}

func TestExportPrecedesReceiver(t *testing.T) {
	l := newLab(t)
	dir, db := filepath.Join(l.root, "receiver"), filepath.Join(l.root, "lite.db")
	dst := filepath.Join(l.root, "rollback")
	s := l.start(dir, db, true)
	id, ca := s.register("preserved")
	s.stop(false)
	before := registry(t, dir)
	release, exporter := l.exporting(dir, dst)
	l.expectStartBlocked("receiver", db, true)
	l.expectStartBlocked(dir, db, false)
	l.expectBusy(dir, filepath.Join(l.root, "competitor"))

	otherDir := filepath.Join(l.root, "independent")
	other := l.start(otherDir, filepath.Join(l.root, "other.db"), true)
	otherID, otherCA := other.register("independent")
	other.checkCertificate(otherID, otherCA, false)
	other.stop(false)
	if code, _ := l.export(otherDir, filepath.Join(l.root, "independent-export")); code != 0 {
		t.Fatal("unrelated registry blocked")
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("paused export changed source or published an incomplete target")
	}
	release()
	if err := exporter.Wait(); err != nil || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("resumed export failed or changed registry")
	}
	s = l.start(dir, db, true)
	s.checkCertificate(id, ca, false)
	s.stop(false)
	t.Log("export first, both receiver modes and a competing export refused, independent receiver and export passed")
}

func TestInterruptedExportReleasesRegistry(t *testing.T) {
	l := newLab(t)
	dir, db := filepath.Join(l.root, "receiver"), filepath.Join(l.root, "lite.db")
	dst := filepath.Join(l.root, "rollback")
	s := l.start(dir, db, true)
	id, ca := s.register("survivor")
	s.stop(false)
	before := registry(t, dir)
	release, exporter := l.exporting(dir, dst)
	if exporter.Process.Kill() != nil || exporter.Wait() == nil {
		t.Fatal("cannot interrupt test exporter")
	}
	release()
	if _, err := os.Lstat(dst); !os.IsNotExist(err) || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("interrupted export changed source or published an incomplete target")
	}
	s = l.start(dir, db, true)
	s.checkCertificate(id, ca, false)
	s.stop(false)
	if code, _ := l.export(dir, dst); code != 0 {
		t.Fatal("export retry failed")
	}
	t.Log("exporter killed before registry transaction, source unchanged, receiver restart and export retry passed")
}

func TestGuidedRestoreRefusesActiveExport(t *testing.T) {
	l := newLab(t)
	home := filepath.Join(l.root, "home")
	dir, db := filepath.Join(home, "receiver"), filepath.Join(l.root, "origin.db")
	s := l.start(dir, db, true)
	id, ca := s.register("preserved")
	s.stop(false)
	snapshot := filepath.Join(l.root, "snapshot.db")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := l.command(ctx, "backup", "-db", db, "-file", snapshot).Run(); err != nil {
		t.Fatal("cannot prepare a synthetic paired backup")
	}
	before := registry(t, dir)
	restore := func(ctx context.Context) *exec.Cmd {
		return l.command(ctx, "start", "-home", home, "-restore", snapshot, "-port", "0",
			"-fleet-workspace", workspace, "-fleet-indexed", "-fleet-listen", "127.0.0.1:0")
	}
	target := filepath.Join(home, "evidence.db")
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("expected a fresh guided restore destination")
	}
	release, exporter := l.exporting(dir, filepath.Join(l.root, "rollback"))
	cmd := restore(ctx)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil || err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 ||
		!bytes.Contains(out, []byte("stop all receivers")) || endpoint.Match(out) {
		t.Fatal("active export did not refuse guided startup")
	}
	// A published database makes a second restore to this home impossible.
	wrote := false
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(target + suffix); !os.IsNotExist(err) {
			wrote = true
		}
	}
	release()
	if err := exporter.Wait(); err != nil || !reflect.DeepEqual(before, registry(t, dir)) {
		t.Fatal("guided startup disrupted export or changed receiver data")
	}
	t.Logf("guided restore exit=%d busy=true evidence_or_sidecar_exists=%t registry_unchanged=true", cmd.ProcessState.ExitCode(), wrote)
	if wrote {
		t.Fatal("guided startup must acquire the receiver lease before publishing a restored database")
	}
	s = l.ready(restore(context.Background()))
	s.checkCertificate(id, ca, false)
	s.stop(false)
	t.Log("retry restored the paired evidence and accepted the original synthetic identity")
}
