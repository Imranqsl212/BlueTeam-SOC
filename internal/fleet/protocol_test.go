package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPinnedTLSNoProxiesOrRedirects(t *testing.T) {
	ctx := t.Context()
	m := openTest(t, testDir(t), nil)
	s := testReceiver(t, m)
	ca, grant := m.CAPEM(), mustGrant(t, m, testSpec)
	other := openTest(t, testDir(t), nil)
	_, err := Enroll(ctx, s.URL, other.CAPEM(), grant.Token)
	requireError(t, err, ErrInvalid)
	_, err = Enroll(ctx, s.URL, ca+other.CAPEM(), grant.Token)
	requireError(t, err, ErrInvalid)

	badName, err := Open(m.dir, []string{"example.invalid"}, m.deliver)
	if err != nil {
		t.Fatal(err)
	}
	otherServer := testReceiver(t, badName)
	_, err = Enroll(ctx, otherServer.URL, ca, grant.Token)
	requireError(t, err, ErrInvalid)

	var forbidden atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		forbidden.Add(1)
	}))
	t.Cleanup(target.Close)
	t.Setenv("HTTPS_PROXY", target.URL)
	redirect := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	redirect.TLS = m.TLSConfig()
	redirect.StartTLS()
	t.Cleanup(redirect.Close)
	_, err = Enroll(ctx, redirect.URL, ca, grant.Token)
	requireError(t, err, ErrInvalid)
	if forbidden.Load() != 0 {
		t.Fatal("redirect or proxy received a request")
	}
	for _, origin := range []string{
		target.URL, s.URL + "/api", s.URL + "?t=example", s.URL + "#fragment",
		"https://name@127.0.0.1", "https://127.0.0.1:65536", "https://0.0.0.0",
	} {
		_, err = Enroll(ctx, origin, ca, grant.Token)
		requireError(t, err, ErrInvalid)
	}
	id, err := Enroll(ctx, s.URL, ca, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = Send(cancelled, s.URL, ca, id, nil, "1")
	requireError(t, err, context.Canceled)
}

func TestEnrollmentRequiresValidProofAndIgnoresCSRAttributes(t *testing.T) {
	ctx := t.Context()
	m := openTest(t, testDir(t), nil)
	s := testReceiver(t, m)
	ca, grant := m.CAPEM(), mustGrant(t, m, testSpec)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "untrusted"}, DNSNames: []string{"example.invalid"},
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	var wire issued
	request := func(csr []byte) error {
		body, err := json.Marshal(map[string][]byte{"csr": csr})
		if err != nil {
			return err
		}
		return post(ctx, s.URL, ca, enrollPath, grant.Token, nil, body, &wire)
	}
	tampered := bytes.Clone(csr)
	tampered[len(tampered)-1] ^= 1
	requireError(t, request(tampered), ErrInvalid)
	if err := request(csr); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(wire.CertPEM))
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("missing client certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil || leaf.IsCA || len(leaf.DNSNames) != 0 || leaf.Subject.CommonName != wire.Device.ID ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatal("CSR attributes crossed the certificate issuance boundary")
	}
}

func TestStrictReceiverWireAndSizeLimits(t *testing.T) {
	ctx := t.Context()
	m := openTest(t, testDir(t), nil)
	s := testReceiver(t, m)
	ca, id := m.CAPEM(), testIdentity(t, m, s, testSpec)
	body := []byte(`{"rows":[],"version":"1"}`)
	requireError(t, post(ctx, s.URL, ca, sendPath, "", nil, body, &Receipt{}), ErrRevoked)
	requireError(t, post(ctx, s.URL, ca, rotatePath, "", nil, body, &issued{}), ErrRevoked)
	invalid := []string{
		`{"Rows":[],"version":"1"}`, `{"rows":[],"version":"1","version":"2"}`,
		`{"rows":[],"version":"1","workspace":"test-other"}`, `{"rows":null,"version":"1"}`,
		`{"rows":[null],"version":"1"}`, `{"rows":[],"version":null}`,
		`{"rows":[],"version":"1"}{}`, `{"version":"1"}`,
		`{"rows":[` + strings.Repeat("{},", MaxRows) + `{}],"version":"1"}`,
		`{"rows":[],"version":"` + strings.Repeat("x", MaxBatchBytes) + `"}`,
	}
	for _, raw := range invalid {
		requireError(t, post(ctx, s.URL, ca, sendPath, "", &id, []byte(raw), &Receipt{}), ErrInvalid)
	}
	_, err := Send(ctx, s.URL, ca, id, make([]json.RawMessage, MaxRows+1), "1")
	requireError(t, err, ErrInvalid)
	_, err = Send(ctx, s.URL, ca, id, []json.RawMessage{bytes.Repeat([]byte{'0'}, maxRowBytes+1)}, "1")
	requireError(t, err, ErrInvalid)
	if m.Devices(testWorkspace)[0].LastSeen != "" {
		t.Fatal("invalid request updated device health")
	}
}

func TestLiveSessionRechecksExpiryAndRevocation(t *testing.T) {
	m := openTest(t, testDir(t), nil)
	var connections atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.Handler().ServeHTTP(w, r)
	}))
	s.TLS = m.TLSConfig()
	s.TLS.VerifyConnection = func(tls.ConnectionState) error { connections.Add(1); return nil }
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	id := testIdentity(t, m, s, testSpec)
	cfg, err := clientTLS(m.CAPEM(), &id)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	check := func(want int) {
		t.Helper()
		r, err := client.Post(s.URL+sendPath, "application/json", strings.NewReader(`{"rows":[],"version":"2"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); err != nil || r.StatusCode != want {
			t.Fatalf("HTTP status %d, expected %d", r.StatusCode, want)
		}
	}
	check(200)
	total := connections.Load()
	expiry, err := time.Parse(time.RFC3339Nano, id.Device.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.now = func() time.Time { return expiry }
	m.mu.Unlock()
	check(410)
	m.mu.Lock()
	m.now = time.Now
	m.mu.Unlock()
	if err := m.Revoke(testWorkspace, id.Device.ID); err != nil {
		t.Fatal(err)
	}
	check(403)
	if connections.Load() != total {
		t.Fatal("expected a single authenticated connection")
	}
}

func TestProfileAndPlatformBoundaries(t *testing.T) {
	d := Device{ID: randomID(16), Workspace: testWorkspace, Spec: testSpec}
	allowed := func(kind, fields string) bool {
		row := fmt.Sprintf(`{"kind":%q,"device_id":%q,"host_alias":%q%s}`, kind, d.ID, d.Alias, fields)
		return authorizeRow(d, json.RawMessage(row))
	}
	for _, profile := range []string{"minimal", "standard", "advanced", "custom"} {
		d.Profile = profile
		if !allowed("endpoint_registration", `,"os":"linux","arch":"x86_64"`) || !allowed("connection_test", "") ||
			allowed("endpoint_registration", `,"os":"macos","arch":"x86_64"`) {
			t.Fatal("receiver platform mismatch")
		}
		for _, kind := range []string{"process_observed", "process_start", "process_exit"} {
			if allowed(kind, "") != (profile != "minimal") {
				t.Fatalf("%s profile for %s", profile, kind)
			}
		}
		for _, kind := range []string{"login", "network_connection", "software_inventory", "service_change",
			"security_event", "file_integrity_error", "file_integrity_observation", "file_integrity_change"} {
			if allowed(kind, "") != (profile == "advanced" || profile == "custom") {
				t.Fatalf("%s profile for %s", profile, kind)
			}
		}
	}
	d.Profile, d.OS, d.Arch = "minimal", "macos", "arm64"
	if !allowed("endpoint_health", `,"os":"macos","arch":"aarch64","collection_profile":"minimal","process_count":0,"process_scope":"none","metrics_visibility":"disabled"`) {
		t.Fatal("minimal Apple silicon heartbeat rejected")
	}
}

func TestPrivateRegistryFailsClosed(t *testing.T) {
	for _, filename := range []string{"registry.json", "authority.pem", "registry.lock"} {
		t.Run(filename, func(t *testing.T) {
			dir := testDir(t)
			m := openTest(t, dir, nil)
			path := filepath.Join(dir, filename)
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, []string{"localhost"}, m.deliver); err == nil {
				t.Fatal("world-readable receiver state accepted")
			}
		})
	}
	dir := testDir(t)
	m := openTest(t, dir, nil)
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := m.Grant(testWorkspace, testSpec)
	if !errors.Is(err, ErrUnavailable) || m.Devices(testWorkspace) != nil {
		t.Fatal("damaged registry was treated as empty")
	}
	if _, err := Open(dir, []string{"localhost"}, m.deliver); err == nil {
		t.Fatal("damaged registry silently reinitialized")
	}
}
