package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

func renewalFixture(t *testing.T, root string, deliver func(context.Context, fleet.Device, []json.RawMessage) (fleet.Receipt, error)) (*fleet.Manager, fleet.Identity, credentials) {
	t.Helper()
	m, err := fleet.Open(root, []string{"127.0.0.1", "::1"}, deliver)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(m.Handler())
	server.TLS = m.TLSConfig()
	server.StartTLS()
	t.Cleanup(server.Close)
	ctx, ca := t.Context(), m.CAPEM()
	spec := fleet.Spec{Alias: "renew-test", OS: platform(), Arch: runtime.GOARCH, Profile: "minimal"}
	grant, err := m.Grant("renew-lab", spec)
	if err != nil {
		t.Fatal(err)
	}
	active, err := fleet.Enroll(ctx, server.URL, ca, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a stop after persisting the new key, before its first heartbeat.
	next, err := fleet.Rotate(ctx, server.URL, ca, active)
	if err != nil {
		t.Fatal(err)
	}
	return m, active, credentials{Origin: server.URL, CA: ca, Identity: next}
}

func TestRenewalAfterInterruptedActivation(t *testing.T) {
	var unavailable atomic.Bool
	m, active, pending := renewalFixture(t, filepath.Join(t.TempDir(), "receiver"),
		func(_ context.Context, _ fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
			if len(rows) != 0 {
				t.Error("renewal sent telemetry")
			}
			if unavailable.Load() {
				return fleet.Receipt{}, fleet.ErrUnavailable
			}
			return fleet.Receipt{}, nil
		})
	ctx, next := t.Context(), pending.Identity
	dir := queueFixture(t, "", "9\n", "9\n")
	if err := pending.persist(dir); err != nil {
		t.Fatal(err)
	}
	reopen := func() (c credentials) {
		t.Helper()
		raw, err := privatefs.ReadFile(filepath.Join(dir, "identity.json"), 65536)
		if err != nil || json.Unmarshal(raw, &c) != nil {
			t.Fatal("cannot reopen saved identity")
		}
		return c
	}
	c := reopen()
	expiry, err := time.Parse(time.RFC3339, next.Device.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	// Advance only the scheduling clock. The test receiver still checks real TLS.
	now := expiry.Add(-time.Hour)
	unavailable.Store(true)
	if confirmed, err := c.renewIfDue(ctx, dir, now); confirmed || !errors.Is(err, fleet.ErrUnavailable) {
		t.Fatalf("failed activation should remain retryable, got %v", err)
	}
	if reopen().Identity.KeyPEM != next.KeyPEM || c.Identity.KeyPEM != next.KeyPEM {
		t.Fatal("failed activation replaced the pending key")
	}
	unavailable.Store(false)
	if confirmed, err := c.renewIfDue(ctx, dir, now); !confirmed || err != nil {
		t.Fatalf("renewal did not confirm the new key, got %v", err)
	}
	saved := reopen()
	if saved.Identity.KeyPEM != c.Identity.KeyPEM || saved.Identity.KeyPEM == next.KeyPEM || saved.Identity.Device.ID != active.Device.ID {
		t.Fatal("renewal did not persist a new key for the same device")
	}
	for _, old := range []fleet.Identity{active, next} {
		if _, err := fleet.Send(ctx, c.Origin, c.CA, old, nil, version); !errors.Is(err, fleet.ErrRevoked) {
			t.Fatalf("previous key still active, got %v", err)
		}
	}
	if _, err := fleet.Send(ctx, c.Origin, c.CA, saved.Identity, nil, version); err != nil {
		t.Fatal(err)
	}
	if err := m.Revoke(active.Device.Workspace, active.Device.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.rotate(ctx, dir); !errors.Is(err, fleet.ErrRevoked) || reopen().Identity.KeyPEM != saved.Identity.KeyPEM {
		t.Fatalf("revoked device must not rotate, got %v", err)
	}
	if ack, err := queueCounter(filepath.Join(dir, "collector"), "ack"); err != nil || ack != 9 {
		t.Fatal("renewal changed the collector receipt")
	}
}

// A synthetic legacy registry with one hour of CA validity gives the real
// receiver and TLS client the same short lifetime, without changing either clock.
func shortAuthority(t *testing.T, root string) time.Time {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	ca := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Synthetic short-lived authority"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	pair = append(pair, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})...)
	if err := privatefs.MkdirAll(root); err != nil {
		t.Fatal(err)
	}
	if err := privatefs.WriteFile(filepath.Join(root, "authority.pem"), pair); err != nil {
		t.Fatal(err)
	}
	registry := fmt.Sprintf(`{"version":1,"authority":"%x","grants":{},"devices":{}}`, sha256.Sum256(der))
	if err := privatefs.WriteFile(filepath.Join(root, "registry.json"), []byte(registry)); err != nil {
		t.Fatal(err)
	}
	return ca.NotAfter
}

func TestRenewalWindow(t *testing.T) {
	root := filepath.Join(t.TempDir(), "receiver")
	end := shortAuthority(t, root)
	var calls atomic.Int32
	m, previous, c := renewalFixture(t, root,
		func(_ context.Context, _ fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
			step := calls.Add(1)
			if (step == 3 && len(rows) != 1) || (step != 3 && len(rows) != 0) {
				t.Errorf("unexpected row count %d at delivery %d", len(rows), step)
			}
			if step == 1 {
				return fleet.Receipt{}, fleet.ErrUnavailable
			}
			return fleet.Receipt{Accepted: len(rows)}, nil
		})
	ctx, device, key := t.Context(), c.Identity.Device, c.Identity.KeyPEM
	if device.ExpiresAt != end.Format(time.RFC3339) {
		t.Fatal("receiver did not cap validity at authority expiry")
	}
	row := fmt.Sprintf(`{"schema":1,"sequence":1,"observed_unix_ms":1,"device_id":%q,"host_alias":%q,"kind":"connection_test"}`+"\n", device.ID, device.Alias)
	dir := queueFixture(t, row, "0\n", "1\n")
	if err := c.persist(dir); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.renewIfDue(ctx, dir, end.Add(-72*time.Hour)); ok || err != nil || calls.Load() != 0 {
		t.Fatalf("unexpected renewal at the 72-hour threshold: %v", err)
	}
	if ok, err := c.renewIfDue(ctx, dir, end); ok || !errors.Is(err, fleet.ErrExpired) || calls.Load() != 0 {
		t.Fatalf("expired key must fail locally, got %v", err)
	}
	if err := c.drain(ctx, dir, 1<<20); !errors.Is(err, fleet.ErrUnavailable) || calls.Load() != 1 {
		t.Fatalf("failed confirmation must stop before delivery, got %v", err)
	}
	if ack, err := queueCounter(filepath.Join(dir, "collector"), "ack"); err != nil || ack != 0 {
		t.Fatal("failed confirmation advanced the receipt")
	}
	if err := c.drain(ctx, dir, 1<<20); err != nil || calls.Load() != 3 || c.Identity.KeyPEM != key {
		t.Fatalf("expected heartbeat then delivery without rotation, got %v", err)
	}
	if ack, err := queueCounter(filepath.Join(dir, "collector"), "ack"); err != nil || ack != 1 {
		t.Fatal("missing delivery acknowledgement")
	}
	if _, err := fleet.Send(ctx, c.Origin, c.CA, previous, nil, version); !errors.Is(err, fleet.ErrRevoked) {
		t.Fatalf("old key must be inactive after confirmation, got %v", err)
	}
	if err := c.drain(ctx, dir, 1<<20); err != nil || calls.Load() != 4 || c.Identity.KeyPEM != key {
		t.Fatalf("confirmed key should send only one idle heartbeat, got %v", err)
	}
	if err := m.Revoke(device.Workspace, device.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.drain(ctx, dir, 1<<20); !errors.Is(err, fleet.ErrRevoked) || calls.Load() != 4 {
		t.Fatalf("expected revoked key rejection before delivery, got %v", err)
	}
}
