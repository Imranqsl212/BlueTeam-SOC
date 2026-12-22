//go:build windows && (amd64 || arm64) && bluesoc_installed

// This opt-in CI exercise uses the output of ops/agent/platform.mjs. Ordinary
// Go tests must never execute an installer left in a developer's checkout.
package agentlab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
)

func TestWindowsInstalledPair(t *testing.T) {
	const workspace = "windows-lab"
	spec := fleet.Spec{Alias: "edge-01", OS: "windows", Arch: runtime.GOARCH, Profile: "minimal"}
	root := filepath.Join(t.TempDir(), "Installed pair")
	if err := privatefs.Mkdir(root); err != nil {
		t.Fatal(err)
	}
	pwsh := os.Getenv("BLUESOC_TEST_PWSH")
	if !filepath.IsAbs(pwsh) || filepath.Base(pwsh) != "pwsh.exe" {
		t.Fatal("expected the absolute path to the CI PowerShell executable")
	}

	// Copy only setup. No loose agent or companion is on PATH or beside it.
	source := filepath.Join("..", "..", "installer")
	manifest, err := os.ReadFile(filepath.Join(source, "SHA256SUMS"))
	if err != nil {
		t.Fatal("missing platform.mjs manifest")
	}
	checkHash := func(name string, data []byte) {
		t.Helper()
		entry := fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name)
		if len(data) == 0 || !(bytes.HasPrefix(manifest, []byte(entry)) || bytes.Contains(manifest, []byte("\n"+entry))) {
			t.Fatalf("missing or mismatched digest for %s", name)
		}
	}
	const installer = "bluesoc-setup.exe"
	setup := filepath.Join(root, installer)
	input := filepath.Join(source, installer)
	info, err := os.Lstat(input)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 160<<20 {
		t.Fatal("expected the freshly built Windows setup executable")
	}
	raw, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	checkHash(installer, raw)
	if err := privatefs.WriteFile(setup, raw); err != nil {
		t.Fatal(err)
	}

	// Keep only the two synthetic markers. Acknowledge each after persisting
	// its validated bytes, so a successful CLI exit alone cannot pass the test.
	kinds := [...]string{"endpoint_registration", "connection_test"}
	var accepted, handshakes atomic.Int32
	deliver := func(_ context.Context, d fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
		i := accepted.Load()
		if len(rows) != 1 || int(i) >= len(kinds) || d.Workspace != workspace ||
			d.Alias != spec.Alias || d.OS != spec.OS || d.Arch != spec.Arch || d.Profile != spec.Profile {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		var row map[string]any
		if _, err := readers.Convert("endpoint", string(rows[0])+"\n"); err != nil ||
			json.Unmarshal(rows[0], &row) != nil || row["device_id"] != d.ID ||
			row["kind"] != kinds[i] || row["sequence"] != float64(i+1) {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		if err := privatefs.WriteFile(filepath.Join(root, kinds[i]+".json"), rows[0]); err != nil {
			return fleet.Receipt{}, fleet.ErrUnavailable
		}
		accepted.Add(1)
		return fleet.Receipt{Accepted: 1}, nil
	}
	m, err := fleet.Open(filepath.Join(root, "receiver"), []string{"127.0.0.1", "::1"}, deliver)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	handler := m.Handler()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || (r.URL.Path != "/v1/enroll" && len(r.TLS.VerifiedChains) == 0) {
			t.Error("expected TLS 1.3 and a verified device certificate for delivery")
			http.Error(w, "unexpected transport", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	if !server.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		server.Listener.Close()
		t.Fatal("expected a loopback-only listener")
	}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = m.TLSConfig()
	server.TLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		handshakes.Add(1)
		return nil, nil
	}
	server.StartTLS()
	defer server.Close()
	grant, err := m.Grant(workspace, spec)
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(label, exe string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir, cmd.WaitDelay = root, 3*time.Second
		// The child gets a private profile, no inherited credentials or developer
		// tools and only the system command paths needed by PowerShell.
		windowsDir := os.Getenv("SystemRoot")
		system := filepath.Join(windowsDir, "System32")
		cmd.Env = []string{
			"SystemRoot=" + windowsDir, "windir=" + windowsDir, "TMP=" + root, "TEMP=" + root,
			"ComSpec=" + filepath.Join(system, "cmd.exe"),
			"Path=" + system + ";" + windowsDir + ";" + filepath.Dir(pwsh),
			"PATHEXT=.COM;.EXE;.BAT;.CMD",
			"USERPROFILE=" + root, "LOCALAPPDATA=" + root, "APPDATA=" + root,
			"PSModulePath=" + filepath.Join(filepath.Dir(pwsh), "Modules"),
			"POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off", "DOTNET_CLI_TELEMETRY_OPTOUT=1",
		}
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err := cmd.Run()
		for _, b := range [][]byte{out.Bytes(), diag.Bytes()} {
			if bytes.Contains(b, []byte(grant.Token)) || bytes.Contains(b, []byte("PRIVATE KEY")) {
				t.Fatalf("%s exposed private material", label)
			}
		}
		if err != nil {
			// Log only the matched category. PowerShell error details can include
			// enrollment material, filenames or the body of a failed command.
			category := "unknown"
			for _, message := range []string{
				"not recognized", "not loaded", "could not be loaded", "access is denied",
				"Cannot find path", "cannot read grant", "pipe grant JSON", "invalid enrollment file",
				"expected a trusted HTTPS origin", "grant platform does not match",
				"grant expired or invalid", "check private DNS", "receiver certificate name",
				"Request a new grant", "Check the clock", "invalid agent options",
			} {
				if bytes.Contains(bytes.ToLower(diag.Bytes()), bytes.ToLower([]byte(message))) {
					category = message
					break
				}
			}
			t.Fatalf("%s failed: %v (category %s, TLS attempts %d, requests %d)", label, err, category, handshakes.Load(), requests.Load())
		}
		t.Log(label)
		return out.Bytes()
	}
	invoke("setup install", setup, "install", "-dir", `.\tools`)
	invoke("setup verify", setup, "verify", "-dir", `.\tools`)
	for _, name := range []string{"bluesoc-agent.exe", "bluesoc-endpoint.exe"} {
		b, err := privatefs.ReadFile(filepath.Join(root, "tools", name), 64<<20)
		if err != nil {
			t.Fatal(err)
		}
		checkHash(name, b)
	}
	doc, err := json.Marshal(map[string]string{
		"origin": server.URL, "ca_pem": m.CAPEM(), "token": grant.Token, "expires_at": grant.ExpiresAt,
		"os": spec.OS, "arch": spec.Arch, "alias": spec.Alias, "profile": spec.Profile,
	})
	file := filepath.Join(root, "enroll-edge-01.json")
	if err != nil || privatefs.WriteFile(file, doc) != nil {
		t.Fatal("could not stage the synthetic grant")
	}
	// Exercise the documented PowerShell pipeline, without putting any
	// generated data or filesystem paths into the command string.
	const pipe = `$ErrorActionPreference = 'Stop'; Get-Content -Raw -Encoding UTF8 .\enroll-edge-01.json | .\tools\bluesoc-agent.exe `
	agent := filepath.Join(root, "tools", "bluesoc-agent.exe")
	invoke("check from private file", agent, "check", "-grant", `.\enroll-edge-01.json`)
	checks := handshakes.Load()
	if checks == 0 || requests.Load() != 0 || len(m.Devices(workspace)) != 0 {
		t.Fatal("file check must only negotiate TLS")
	}
	invoke("check over stdin", pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", pipe+`check -grant -; exit $LASTEXITCODE`)
	if handshakes.Load() <= checks || requests.Load() != 0 || len(m.Devices(workspace)) != 0 || accepted.Load() != 0 {
		t.Fatal("check must verify TLS without enrolling or delivering")
	}
	enrolled := invoke("enroll over stdin", pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", pipe+`enroll -state .\device -grant -; exit $LASTEXITCODE`)
	if !bytes.Contains(enrolled, []byte("Committed through 1, 1 new, 0 duplicates")) {
		t.Fatal("no registration acknowledgement on stdout")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	devices := m.Devices(workspace)
	if len(devices) != 1 || devices[0].ID == "" || devices[0].LastSeen == "" || accepted.Load() != 1 {
		t.Fatal("expected a registered device and its first delivery")
	}
	verified := invoke("agent verify", agent, "verify", "-state", `.\device`)
	if accepted.Load() != 2 || !bytes.Contains(verified, []byte("Committed through 2, 1 new, 0 duplicates")) {
		t.Fatal("expected a connection test and its acknowledgement")
	}
	for _, kind := range kinds {
		b, err := privatefs.ReadFile(filepath.Join(root, kind+".json"), 65536)
		var row map[string]any
		if err != nil || json.Unmarshal(b, &row) != nil || row["device_id"] != devices[0].ID || row["kind"] != kind {
			t.Fatalf("missing persisted %s for the enrolled device", kind)
		}
	}
	before := handshakes.Load()
	// A normal run cannot acquire this lock. Only the local preview may pass.
	func() {
		lock, err := privatefs.TryLock(filepath.Join(root, "device", "agent.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		out := invoke("local dry run", agent, "run", "-state", `.\device`, "-dry-run")
		if !bytes.Contains(out, []byte("Profile minimal on windows.")) || !bytes.Contains(out, []byte("No process inventory.")) {
			t.Fatal("expected the minimal collection notice")
		}
	}()
	var q map[string]any
	if json.Unmarshal(invoke("queue", agent, "queue", "-state", `.\device`), &q) != nil ||
		q["acknowledged_through"] != float64(2) || q["pending_records"] != float64(0) || q["approximate"] != false ||
		handshakes.Load() != before || accepted.Load() != 2 {
		t.Fatal("dry run and queue must remain local with exactly two acknowledged markers")
	}
	if err := m.Revoke(workspace, devices[0].ID); err != nil {
		t.Fatal(err)
	}
	invoke("setup remove", setup, "remove", "-dir", `.\tools`)
	if _, err := os.Lstat(filepath.Join(root, "tools")); !os.IsNotExist(err) {
		t.Fatal("installation directory still exists")
	}
	if b, err := privatefs.ReadFile(filepath.Join(root, "device", "collector", "ack"), 32); err != nil || string(b) != "2\n" {
		t.Fatal("expected persisted delivery acknowledgement after removing the binaries")
	}
}
