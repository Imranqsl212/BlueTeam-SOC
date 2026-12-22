//go:build windows

package main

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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
)

// Compile this checkout offline. Do not resolve an agent on PATH or execute a
// binary from an installed workspace. The sibling path includes spaces to test
// native Windows argument handling.
func buildWindowsPair(t *testing.T, root string) string {
	t.Helper()
	bin := filepath.Join(root, "Windows test pair")
	if err := privatefs.Mkdir(bin); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-trimpath", "-buildvcs=false", "-mod=readonly", "-o", bin, "./cmd/bluesoc-agent", "./cmd/bluesoc-endpoint")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(cmd.Environ(), "GOOS=windows", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0", "GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOVCS=*:off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=")
	if err := cmd.Run(); err != nil {
		t.Fatalf("offline agent and companion build failed, check the Go module cache: %v", err)
	}
	for _, name := range []string{"bluesoc-agent.exe", "bluesoc-endpoint.exe"} {
		info, err := os.Lstat(filepath.Join(bin, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			t.Fatal("missing compiled Windows binary", name)
		}
	}
	return filepath.Join(bin, "bluesoc-agent.exe")
}

// This exercise deliberately has no run command. The real companion is called
// only for --init and --verify. The receiver accepts exactly the schema-1
// registration and connection markers generated from synthetic state.
func TestWindowsAgentLoopbackEnrollment(t *testing.T) {
	const workspace = "windows-lab"
	root := t.TempDir()
	agent := buildWindowsPair(t, root)
	state := filepath.Join(root, "temporary device")
	spec := fleet.Spec{Alias: "windows-fixture", OS: "windows", Arch: runtime.GOARCH, Profile: "minimal"}
	type peerKey struct{}
	var receipt struct {
		sync.Mutex
		device           string
		accepted         int
		heartbeats       int
		failed           []byte
		initial, rotated [32]byte
	}
	deliver := func(ctx context.Context, d fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
		receipt.Lock()
		defer receipt.Unlock()
		peer, _ := ctx.Value(peerKey{}).(*tls.ConnectionState)
		if peer == nil || len(peer.VerifiedChains) == 0 || len(peer.PeerCertificates) != 1 ||
			peer.PeerCertificates[0].Subject.CommonName != d.ID || d.Workspace != workspace ||
			d.Alias != spec.Alias || d.OS != spec.OS || d.Arch != spec.Arch || d.Profile != spec.Profile {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		fingerprint := sha256.Sum256(peer.PeerCertificates[0].Raw)
		if len(rows) == 0 {
			// Rotation first confirms the persisted certificate in case a
			// previous activation was interrupted. The second heartbeat must
			// confirm a different certificate without advancing the queue.
			if d.ID != receipt.device || receipt.accepted != 3 {
				return fleet.Receipt{}, fleet.ErrInvalid
			}
			switch receipt.heartbeats {
			case 0:
				if fingerprint != receipt.initial {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
			case 1:
				if fingerprint == receipt.initial {
					return fleet.Receipt{}, fleet.ErrInvalid
				}
				receipt.rotated = fingerprint
			default:
				return fleet.Receipt{}, fleet.ErrInvalid
			}
			receipt.heartbeats++
			return fleet.Receipt{}, nil
		}
		if len(rows) != 1 {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		var item struct {
			Kind     string `json:"kind"`
			Device   string `json:"device_id"`
			Sequence int    `json:"sequence"`
		}
		if _, err := readers.Convert("endpoint", string(rows[0])+"\n"); err != nil || json.Unmarshal(rows[0], &item) != nil ||
			item.Device != d.ID || item.Sequence != receipt.accepted+1 {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		if receipt.accepted == 0 {
			if item.Kind != "endpoint_registration" {
				return fleet.Receipt{}, fleet.ErrInvalid
			}
			receipt.device, receipt.initial = d.ID, fingerprint
		} else if item.Kind != "connection_test" || d.ID != receipt.device || fingerprint != receipt.initial {
			return fleet.Receipt{}, fleet.ErrInvalid
		}
		// Fail one receipt before commit. A later flush must replay identical bytes.
		if item.Sequence == 2 {
			if receipt.failed == nil {
				receipt.failed = bytes.Clone(rows[0])
				return fleet.Receipt{}, fleet.ErrUnavailable
			}
			if !bytes.Equal(receipt.failed, rows[0]) {
				return fleet.Receipt{}, fleet.ErrConflict
			}
		}
		receipt.accepted++
		return fleet.Receipt{Accepted: 1}, nil
	}
	manager, err := fleet.Open(filepath.Join(root, "receiver"), []string{"127.0.0.1", "::1"}, deliver)
	if err != nil {
		t.Fatal(err)
	}
	handler := manager.Handler()
	var hellos, requests atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || (r.URL.Path != "/v1/enroll" && len(r.TLS.VerifiedChains) == 0) {
			http.Error(w, "unexpected transport", http.StatusForbidden)
			t.Error("expected a TLS 1.3 session and verified client outside enrollment")
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, r.TLS)))
	}))
	if !server.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		server.Listener.Close()
		t.Fatal("expected loopback receiver")
	}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = manager.TLSConfig()
	server.TLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		hellos.Add(1)
		return nil, nil
	}
	server.StartTLS()
	defer server.Close()
	grant, err := manager.Grant(workspace, spec)
	if err != nil {
		t.Fatal(err)
	}
	enrollment := enrollmentFile{Origin: server.URL, CA: manager.CAPEM(), Token: grant.Token, OS: spec.OS, Arch: spec.Arch}
	// The grant is supplied only over an anonymous pipe. The child receives
	// no user credentials or service configuration and has no inherited PATH.
	invoke := func(action, dir string, want error) []byte {
		t.Helper()
		args := []string{action}
		if dir != "" {
			args = append(args, "-state", dir)
		}
		switch action {
		case "check", "enroll":
			args = append(args, "-grant", "-")
		case "verify", "status", "flush", "rotate", "queue":
		default:
			t.Fatal("not a permitted one-shot command")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, agent, args...)
		cmd.Dir = root
		cmd.WaitDelay = 3 * time.Second
		cmd.Env = []string{"TEMP=" + root, "TMP=" + root, "SystemRoot=" + os.Getenv("SystemRoot")}
		if action == "check" || action == "enroll" {
			document, err := json.Marshal(enrollment)
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stdin = bytes.NewReader(document)
		}
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		started := time.Now()
		err := cmd.Run()
		t.Logf("%s took %v", action, time.Since(started).Round(time.Millisecond))
		for _, b := range [][]byte{out.Bytes(), diag.Bytes()} {
			if bytes.Contains(b, []byte(grant.Token)) || bytes.Contains(b, []byte("PRIVATE KEY")) {
				t.Fatalf("%s disclosed private material", action)
			}
		}
		if want == nil && err != nil {
			t.Fatalf("%s failed: %v", action, err)
		}
		if want != nil && (err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(diag.String(), want.Error())) {
			t.Fatalf("%s did not report the expected error %v", action, want)
		}
		return out.Bytes()
	}
	queue := func(ack uint64, pending int) {
		t.Helper()
		var report queueReport
		if json.Unmarshal(invoke("queue", state, nil), &report) != nil || report.Approximate || report.Ack != ack || report.Pending != pending {
			t.Fatalf("expected stable acknowledgement %d and %d pending entries", ack, pending)
		}
		b, err := privatefs.ReadFile(filepath.Join(state, "collector", "ack"), 32)
		if err != nil || string(b) != fmt.Sprintf("%d\n", ack) {
			t.Fatal("private persisted acknowledgement mismatch")
		}
	}
	other, err := fleet.Open(filepath.Join(root, "unrelated-ca"), []string{"127.0.0.1"}, deliver)
	if err != nil {
		t.Fatal(err)
	}
	enrollment.CA = other.CAPEM()
	invoke("check", "", fleet.ErrInvalid)
	wrongTrust := hellos.Load()
	enrollment.CA = manager.CAPEM()
	invoke("check", "", nil)
	if wrongTrust == 0 || hellos.Load() <= wrongTrust || requests.Load() != 0 || len(manager.Devices(workspace)) != 0 {
		t.Fatal("expected only TLS handshakes during negative and positive receiver checks")
	}
	invoke("enroll", state, nil)
	queue(1, 0)
	var device fleet.Device
	if json.Unmarshal(invoke("status", state, nil), &device) != nil || device.ID == "" || device.Alias != spec.Alias || device.Workspace != workspace {
		t.Fatal("missing synthetic device identity")
	}
	replay := filepath.Join(root, "replay")
	invoke("enroll", replay, fleet.ErrDenied)
	if _, err := os.Lstat(filepath.Join(replay, "identity.json")); !os.IsNotExist(err) {
		t.Fatal("spent grant created another identity")
	}
	invoke("verify", state, fleet.ErrUnavailable)
	queue(1, 1)
	invoke("flush", state, nil)
	queue(2, 0)
	invoke("verify", state, nil)
	queue(3, 0)
	invoke("rotate", state, nil)
	queue(3, 0)
	if err := manager.Revoke(workspace, device.ID); err != nil {
		t.Fatal(err)
	}
	invoke("verify", state, fleet.ErrRevoked)
	queue(3, 1)
	invoke("flush", state, fleet.ErrRevoked)
	queue(3, 1)
	devices := manager.Devices(workspace)
	if len(devices) != 1 || devices[0].ID != device.ID || !devices[0].Revoked {
		t.Fatal("revocation not retained")
	}
	receipt.Lock()
	defer receipt.Unlock()
	if receipt.accepted != 3 || receipt.device != device.ID || receipt.failed == nil ||
		receipt.heartbeats != 2 || receipt.rotated == ([32]byte{}) || receipt.rotated == receipt.initial {
		t.Fatal("expected registration, two accepted markers and both rotation confirmations")
	}
}
