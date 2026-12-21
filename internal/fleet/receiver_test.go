package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testWorkspace = "test-fleet"

var testSpec = Spec{
	Alias: "test-cobalt", OS: "linux", Arch: "amd64", Profile: "standard",
	Group: "Web", Tags: []string{"gateway", "lab"},
}

func testDir(t *testing.T) string { return filepath.Join(t.TempDir(), "receiver") }

func openTest(t *testing.T, dir string, callback func(context.Context, Device, []json.RawMessage) (Receipt, error)) *Manager {
	t.Helper()
	if callback == nil {
		callback = func(_ context.Context, _ Device, rows []json.RawMessage) (Receipt, error) {
			return Receipt{Accepted: len(rows)}, nil
		}
	}
	m, err := Open(dir, []string{"127.0.0.1", "localhost"}, callback)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func testReceiver(t *testing.T, m *Manager) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(m.Handler())
	server.TLS = m.TLSConfig()
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func mustGrant(t *testing.T, m *Manager, spec Spec) Grant {
	t.Helper()
	g, err := m.Grant(testWorkspace, spec)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func testIdentity(t *testing.T, m *Manager, server *httptest.Server, spec Spec) Identity {
	t.Helper()
	g := mustGrant(t, m, spec)
	id, err := Enroll(t.Context(), server.URL, m.CAPEM(), g.Token)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func marker(d Device) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"schema":1, "sequence":1,"kind":"connection_test","observed_unix_ms":1700000000000,"device_id":%q,"host_alias":%q}`, d.ID, d.Alias))
}

func requireError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, expected %v", err, want)
	}
}

func TestDeviceLifecycleOverTLSAndRestart(t *testing.T) {
	ctx, dir := t.Context(), testDir(t)
	var events atomic.Int64
	callback := func(_ context.Context, d Device, rows []json.RawMessage) (Receipt, error) {
		if d.Workspace != testWorkspace || d.Alias != testSpec.Alias || d.Profile != testSpec.Profile || d.Version != "0.7" {
			t.Error("server did not assign scope and version")
		}
		if len(rows) == 0 {
			return Receipt{}, nil
		}
		if len(rows) != 1 || !bytes.Equal(rows[0], marker(d)) {
			t.Error("original source row changed")
		}
		if events.Add(1) == 1 {
			return Receipt{Accepted: 1}, nil
		}
		return Receipt{Duplicates: 1}, nil
	}
	manager := openTest(t, dir, callback)
	server := testReceiver(t, manager)
	ca := manager.CAPEM()
	g := mustGrant(t, manager, testSpec)
	for _, file := range []string{"registry.json", "authority.pem", "registry.lock"} {
		p := filepath.Join(dir, file)
		stat, err := os.Stat(p)
		if err != nil || stat.Mode().Perm() != 0600 {
			t.Fatal("registry file permissions")
		}
		data, err := os.ReadFile(p)
		if err != nil || bytes.Contains(data, []byte(g.Token)) {
			t.Fatal("grant stored in plaintext or state unreadable")
		}
	}
	id, err := Enroll(ctx, server.URL, ca, g.Token)
	if err != nil || !devicePattern.MatchString(id.Device.ID) || id.Device.LastSeen != "" {
		t.Fatalf("enrollment: %v", err)
	}
	_, err = Enroll(ctx, server.URL, ca, g.Token)
	requireError(t, err, ErrDenied)
	_, err = manager.Grant(testWorkspace, testSpec)
	requireError(t, err, ErrConflict)
	if _, err = Send(ctx, server.URL, ca, id, nil, "0.7"); err != nil {
		t.Fatal(err)
	}
	devices := manager.Devices(testWorkspace)
	if len(devices) != 1 || devices[0].LastSeen == "" || devices[0].Version != "0.7" || events.Load() != 0 {
		t.Fatal("heartbeat missing or counted as an event")
	}
	rows := []json.RawMessage{marker(id.Device)}
	if receipt, err := Send(ctx, server.URL, ca, id, rows, "0.7"); err != nil || receipt.Accepted != 1 {
		t.Fatalf("first event: %+v %v", receipt, err)
	}
	server.Close()

	manager = openTest(t, dir, callback)
	server = testReceiver(t, manager)
	if ca != manager.CAPEM() || len(manager.Devices("test-other")) != 0 {
		t.Fatal("restart changed CA or crossed workspace")
	}
	_, err = Enroll(ctx, server.URL, ca, g.Token)
	requireError(t, err, ErrDenied)
	if receipt, err := Send(ctx, server.URL, ca, id, rows, "0.7"); err != nil || receipt.Duplicates != 1 {
		t.Fatalf("redelivery: %+v %v", receipt, err)
	}
	requireError(t, manager.Revoke("test-other", id.Device.ID), ErrInvalid)
	requireError(t, manager.Update("test-other", id.Device.ID, "New group", nil), ErrInvalid)
	if err := manager.Update(testWorkspace, id.Device.ID, "New group", []string{"blue"}); err != nil {
		t.Fatal(err)
	}
	next, err := Rotate(ctx, server.URL, ca, id)
	if err != nil || next.Device.ID != id.Device.ID || next.Device.Group != "New group" ||
		next.CertPEM == id.CertPEM || next.KeyPEM == id.KeyPEM {
		t.Fatalf("failed to rotate in place: %v", err)
	}
	if _, err := Send(ctx, server.URL, ca, next, nil, "0.7"); err != nil {
		t.Fatal(err)
	}
	_, err = Send(ctx, server.URL, ca, id, nil, "0.7")
	requireError(t, err, ErrRevoked)
	_, err = Rotate(ctx, server.URL, ca, id)
	requireError(t, err, ErrRevoked)
	// A second receiver process acting on the same registry revokes both.
	other := openTest(t, dir, nil)
	if err := other.Revoke(testWorkspace, id.Device.ID); err != nil {
		t.Fatal(err)
	}
	_, err = Send(ctx, server.URL, ca, next, rows, "0.7")
	requireError(t, err, ErrRevoked)
	_, err = Rotate(ctx, server.URL, ca, next)
	requireError(t, err, ErrRevoked)
	if events.Load() != 2 || !openTest(t, dir, nil).Devices(testWorkspace)[0].Revoked {
		t.Fatal("revoked event delivered or revocation lost")
	}
}

func TestGrantExpiryReplacementAndConcurrentUse(t *testing.T) {
	m := openTest(t, testDir(t), nil)
	s := testReceiver(t, m)
	initial := mustGrant(t, m, testSpec)
	g := mustGrant(t, m, testSpec)
	_, err := Enroll(t.Context(), s.URL, m.CAPEM(), initial.Token)
	requireError(t, err, ErrDenied)
	start := make(chan struct{})
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			_, err := Enroll(t.Context(), s.URL, m.CAPEM(), g.Token)
			results <- err
		}()
	}
	close(start)
	var accepted int
	for i := 0; i < cap(results); i++ {
		if err := <-results; err == nil {
			accepted++
		} else {
			requireError(t, err, ErrDenied)
		}
	}
	if accepted != 1 || len(m.Devices(testWorkspace)) != 1 {
		t.Fatalf("accepted %d copies of the same grant", accepted)
	}
	spec := testSpec
	spec.Alias = "test-amber"
	g = mustGrant(t, m, spec)
	expiry, err := time.Parse(time.RFC3339Nano, g.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.now = func() time.Time { return expiry }
	m.mu.Unlock()
	_, err = Enroll(t.Context(), s.URL, m.CAPEM(), g.Token)
	requireError(t, err, ErrDenied)
}

func TestRotationSurvivesLostResponseAndFailedActivation(t *testing.T) {
	ctx, dir := t.Context(), testDir(t)
	m := openTest(t, dir, nil)
	server := testReceiver(t, m)
	ca := m.CAPEM()
	old := testIdentity(t, m, server, testSpec)
	lost, err := Rotate(ctx, server.URL, ca, old)
	if err != nil {
		t.Fatal(err)
	}
	server.Close()

	// Simulate a restart after the receiver committed the change but before
	// the agent could persist the response. It still has the old key.
	m = openTest(t, dir, func(_ context.Context, d Device, rows []json.RawMessage) (Receipt, error) {
		if d.Version == "offline" {
			return Receipt{}, ErrUnavailable
		}
		return Receipt{Accepted: len(rows)}, nil
	})
	server = testReceiver(t, m)
	next, err := Rotate(ctx, server.URL, ca, old)
	if err != nil {
		t.Fatal(err)
	}
	send := func(id Identity, version string) error {
		_, err := Send(ctx, server.URL, ca, id, nil, version)
		return err
	}
	requireError(t, send(lost, "1"), ErrRevoked)
	requireError(t, send(next, "offline"), ErrUnavailable)
	if err := send(old, "1"); err != nil {
		t.Fatalf("failed activation retired old key: %v", err)
	}
	if err := send(next, "2"); err != nil {
		t.Fatalf("activation failed: %v", err)
	}
	requireError(t, send(old, "1"), ErrRevoked)
	if err := send(next, "2"); err != nil {
		t.Fatalf("activation receipt replay failed: %v", err)
	}
	pending, err := Rotate(ctx, server.URL, ca, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Revoke(testWorkspace, next.Device.ID); err != nil {
		t.Fatal(err)
	}
	requireError(t, send(next, "2"), ErrRevoked)
	requireError(t, send(pending, "3"), ErrRevoked)
}

func TestRejectsScopeViolationsAndIncompleteReceipts(t *testing.T) {
	var calls atomic.Int32
	m := openTest(t, testDir(t), func(_ context.Context, d Device, rows []json.RawMessage) (Receipt, error) {
		switch calls.Add(1) {
		case 1:
			return Receipt{}, nil
		case 2:
			return Receipt{}, ErrConflict
		default:
			return Receipt{}, errors.New("private downstream error")
		}
	})
	s := testReceiver(t, m)
	spec := testSpec
	spec.Profile = "minimal"
	id := testIdentity(t, m, s, spec)
	send := func(row string) error {
		_, err := Send(t.Context(), s.URL, m.CAPEM(), id, []json.RawMessage{json.RawMessage(row)}, "1")
		return err
	}
	valid := string(marker(id.Device))
	for _, invalid := range []string{
		strings.Replace(valid, id.Device.ID, randomID(16), 1),
		strings.Replace(valid, spec.Alias, "test-other", 1),
		strings.Replace(valid, "connection_test", "process_start", 1),
		strings.Replace(valid, "connection_test", "file_integrity_change", 1),
		strings.Replace(valid, "connection_test", "network_connection", 1),
		`{"workspace":"test-other",` + valid[1:],
		`{"collection_profile":"advanced",` + valid[1:],
		`{"device_id":"wrong",` + valid[1:],
		`{"arch":"aarch64",` + valid[1:],
		`{"os":"macos",` + valid[1:],
		`{"cpu_total_ticks":400,` + valid[1:],
	} {
		requireError(t, send(invalid), ErrInvalid)
	}
	if calls.Load() != 0 {
		t.Fatal("off-scope event reached the delivery callback")
	}
	requireError(t, send(valid), ErrUnavailable)
	requireError(t, send(valid), ErrConflict)
	requireError(t, send(valid), ErrUnavailable)
	if m.Devices(testWorkspace)[0].LastSeen != "" {
		t.Fatal("failed batch marked as successful")
	}
}

func TestRevokeWaitsForActiveDelivery(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	m := openTest(t, testDir(t), func(ctx context.Context, _ Device, rows []json.RawMessage) (Receipt, error) {
		close(started)
		select {
		case <-release:
			return Receipt{Accepted: len(rows)}, nil
		case <-ctx.Done():
			return Receipt{}, ctx.Err()
		}
	})
	s := testReceiver(t, m)
	id := testIdentity(t, m, s, testSpec)
	sent, revoked := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := Send(t.Context(), s.URL, m.CAPEM(), id, []json.RawMessage{marker(id.Device)}, "1")
		sent <- err
	}()
	select {
	case err := <-sent:
		t.Fatalf("delivery ended early: %v", err)
	case <-started:
	}
	go func() { revoked <- m.Revoke(testWorkspace, id.Device.ID) }()
	once.Do(func() { close(release) })
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	_, err := Send(t.Context(), s.URL, m.CAPEM(), id, nil, "1")
	requireError(t, err, ErrRevoked)
}

func TestPreflightNeverConsumesGrantOrSendsRecords(t *testing.T) {
	var calls atomic.Int32
	m := openTest(t, testDir(t), func(context.Context, Device, []json.RawMessage) (Receipt, error) { calls.Add(1); return Receipt{}, nil })
	server := testReceiver(t, m)
	g := mustGrant(t, m, testSpec)
	wrong := openTest(t, testDir(t), nil)
	if err := CheckReceiver(t.Context(), server.URL, wrong.CAPEM()); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted an unrelated receiver CA", err)
	}
	if err := CheckReceiver(t.Context(), server.URL, m.CAPEM()); err != nil {
		t.Fatal(err)
	}
	if len(m.Devices(testWorkspace)) > 0 || calls.Load() != 0 {
		t.Fatal("preflight changed receiver state")
	}
	if _, err := Enroll(t.Context(), server.URL, m.CAPEM(), g.Token); err != nil {
		t.Fatal("preflight consumed the grant", err)
	}
}
