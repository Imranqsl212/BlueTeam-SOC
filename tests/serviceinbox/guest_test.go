//go:build linux && bluesoc_inbox_lab

package serviceinbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceinbox"
)

// Only the offline verifier supplies this binary to a disposable guest.
// All process exercises verify the namespace and packaged executable first.
func guestBinary(t *testing.T) (string, string) {
	t.Helper()
	arch := os.Getenv("BLUE_INBOX_GUEST_ARCH")
	if arch == "" {
		t.Skip("run via tests/serviceinbox/verify-linux.py")
	}
	if os.Geteuid() != 10001 || (arch != "amd64" && arch != "arm64") {
		t.Fatal("unexpected guest")
	}
	// The launcher supplies a private cgroup namespace. Record peak use
	// for the whole guest, including the client, tmpfs and any translation.
	t.Cleanup(func() {
		for _, field := range []string{"memory.max", "memory.peak", "memory.events"} {
			if data, err := os.ReadFile("/sys/fs/cgroup/" + field); err == nil {
				t.Logf("guest %s %s", field, strings.Join(strings.Fields(string(data)), " "))
			}
		}
	})
	interfaces, err := net.Interfaces()
	require(t, err)
	// Some Docker Desktop kernels expose dormant devices even in a network
	// namespace with --network none. No other active link or bound address
	// is permitted. Verify the exact IPv4 loopback used by the fixture.
	loopback, dormant := false, 0
	for _, device := range interfaces {
		addresses, err := device.Addrs()
		require(t, err)
		if device.Flags&net.FlagLoopback == 0 {
			if device.Flags&net.FlagUp != 0 || len(addresses) != 0 {
				t.Fatal("unexpected active or addressed interface in the offline guest")
			}
			dormant++
			continue
		}
		for _, raw := range addresses {
			ip, _, err := net.ParseCIDR(raw.String())
			require(t, err)
			if !ip.IsLoopback() {
				t.Fatal("unexpected guest address")
			}
			if ip.Equal(net.IPv4(127, 0, 0, 1)) && device.Flags&net.FlagUp != 0 {
				loopback = true
			}
		}
	}
	if !loopback {
		t.Fatal("missing IPv4 loopback")
	}
	t.Logf("IPv4 loopback ready, other active interfaces=0, dormant addressless interfaces=%d", dormant)
	binary, err := filepath.Abs("blue-inbox")
	require(t, err)
	checkExecutable(t, binary, arch)
	if os.TempDir() != "/state" {
		t.Fatal("expected the private 6 MiB state filesystem")
	}
	return binary, arch
}

// The minimal fixture uses the actual packaged CLI and synthetic loopback requests.
func TestLinuxInboxGuest(t *testing.T) {
	binary, arch := guestBinary(t)
	root := t.TempDir()
	r := recipient{binary, filepath.Join(root, "inbox")}
	var target serviceinbox.Target
	r.command(t, &target, "init", "-workspace", workspace, "-service", service, "-receiver", "duty", "-port", "19120")
	expected := serviceinbox.Target{Workspace: workspace, Service: service, Channel: "webhook", ID: "duty", Port: 19120}
	if target != expected {
		t.Fatal("wrong target")
	}
	transport := http.Transport{DisableKeepAlives: true}
	post := func(n int, kind, severity, summary string, want int) string {
		t.Helper()
		id := fmt.Sprintf("%064x", n)
		rule, caseID := "service_stopped", "case-"+strings.Repeat("a", 24)
		if kind == "test" {
			rule, caseID = "", ""
		}
		raw, err := json.Marshal(map[string]any{
			"version": 1, "workspace": workspace, "service": service, "receiver": "duty", "delivery_id": id,
			"kind": kind, "case_id": caseID, "rule": rule, "route": "", "severity": severity,
			"created_at": "2026-03-10T11:00:00Z", "summary": summary,
		})
		require(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:19120/notify", bytes.NewReader(raw))
		require(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", id)
		resp, err := transport.RoundTrip(req)
		require(t, err)
		defer resp.Body.Close()
		var reply struct {
			Accepted, Duplicate bool
			Reason              string
		}
		require(t, json.NewDecoder(resp.Body).Decode(&reply))
		if resp.StatusCode != want || reply.Accepted != (want < 300) || reply.Duplicate != (want == http.StatusOK) ||
			(want == 507 && reply.Reason != "insufficient_space") {
			t.Fatal("unexpected delivery response", resp.StatusCode)
		}
		return id
	}
	stop := r.start(t)
	post(1, "test", "low", "Blue SOC notification channel test. No incident or action was created.", 202)
	const notice = "The service reported a stop. Check maintenance and current availability."
	alert := post(2, "incident", "medium", notice, 202)
	// Only the guest's private 6 MiB tmpfs is used. With 3 MiB left,
	// receipt admission stops while a checkout can still be committed.
	var initial, pressure serviceinbox.Status
	r.command(t, &initial, "status")
	if initial.Storage.Available == nil || *initial.Storage.Available > 6<<20 ||
		*initial.Storage.Available < 5<<20 || initial.Storage.ReceiveBlock != "" {
		t.Fatal("expected bounded disposable storage")
	}
	reservation := filepath.Join(root, "reserved")
	require(t, os.WriteFile(reservation, make([]byte, *initial.Storage.Available-(3<<20)), 0600))
	r.command(t, &pressure, "status")
	if pressure.Storage.Available == nil || *pressure.Storage.Available != 3<<20 ||
		pressure.Storage.ReceiveBlock != "insufficient_space" || pressure.Storage.CheckoutBlock != "" {
		t.Fatal(pressure.Storage)
	}
	const recovery = "The observed condition has cleared. Review the case before closure."
	post(3, "recovery", "low", recovery, 507)
	r.testError(t, serviceinbox.ErrNoSpace)
	var checked serviceinbox.Entry
	r.command(t, &checked, "checkout", "-id", alert)
	if checked.CheckedAt == nil || checked.ID != alert {
		t.Fatal("local checkout failed")
	}
	stop()
	require(t, os.Remove(reservation))
	stop = r.start(t)
	post(2, "incident", "medium", notice, 200)
	post(3, "recovery", "low", recovery, 202)
	stop()
	var status serviceinbox.Status
	r.command(t, &status, "status")
	if status.Target != target || status.Unread != 2 || status.Retained != 3 || status.Rotated != 0 || status.Storage.ReceiveBlock != "" {
		t.Fatal(status)
	}
	var list []serviceinbox.Entry
	r.command(t, &list, "list", "-json", "-all")
	if len(list) != 3 || list[0].Kind != "recovery" || list[1].ID != alert || list[2].Kind != "test" ||
		list[1].CheckedAt == nil || !list[1].CheckedAt.Equal(*checked.CheckedAt) || list[0].CaseID != list[1].CaseID {
		t.Fatal("restart changed the inbox history")
	}
	fi, err := os.Stat(binary)
	require(t, err)
	t.Logf("binary_bytes=%d state_bytes=%d state_max=%d available_start=%d pressure=%d reserve_receipt=%d reserve_checkout=%d checkout_margin=%d", fi.Size(), status.Storage.JournalBytes, status.Storage.JournalLimit, *initial.Storage.Available, *pressure.Storage.Available, pressure.Storage.ReceiveFloor, pressure.Storage.CheckoutFloor, *pressure.Storage.Available-pressure.Storage.CheckoutFloor)
	t.Logf("guest=%s binary=%s manual_requests=5 statuses=202,202,507,200,202 retained=3 unread=2 checked=1 restart=1 local_check_507=1", runtime.GOARCH, arch)
	standaloneChecks(t, binary)
}
