package fleet

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"regexp"
	"strings"
	"time"
)

var hostnameLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHosts(hosts []string) bool {
	if len(hosts) == 0 || len(hosts) > 64 {
		return false
	}
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			if ip.IsUnspecified() {
				return false
			}
			continue
		}
		if len(host) > 253 {
			return false
		}
		for _, part := range strings.Split(host, ".") {
			if !hostnameLabel.MatchString(part) {
				return false
			}
		}
	}
	return true
}

func certPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func keyPEM(key ed25519.PrivateKey) ([]byte, error) {
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), nil
}

func newAuthority(now time.Time) ([]byte, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ca := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Blue SOC fleet " + randomID(8)},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		return nil, err
	}
	private, err := keyPEM(key)
	if err != nil {
		return nil, err
	}
	return append(certPEM(der), private...), nil
}

func (m *Manager) loadAuthority(material []byte, hosts []string) error {
	if err := m.parseAuthority(material); err != nil {
		return err
	}
	ca, key, now := m.authority, m.key, m.now()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// Only the receiver gets server authentication and DNS or IP subject
	// alternative names. A device CSR never controls any certificate field.
	leaf := x509.Certificate{
		Subject:     pkix.Name{CommonName: "Blue SOC receiver"},
		NotBefore:   now.Add(-time.Minute),
		NotAfter:    minTime(now.AddDate(1, 0, 0), ca.NotAfter),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			leaf.IPAddresses = append(leaf.IPAddresses, ip)
		} else {
			leaf.DNSNames = append(leaf.DNSNames, host)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, ca, pub, key)
	if err != nil {
		return err
	}
	m.server = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}
	return nil
}

func (m *Manager) parseAuthority(material []byte) error {
	pair, err := tls.X509KeyPair(material, material)
	if err != nil || len(pair.Certificate) != 1 {
		return errors.New("fleet authority key pair is invalid")
	}
	ca, err := x509.ParseCertificate(pair.Certificate[0])
	key, ok := pair.PrivateKey.(ed25519.PrivateKey)
	if err != nil || !ok || !ca.IsCA || ca.CheckSignatureFrom(ca) != nil {
		return errors.New("fleet authority certificate is invalid")
	}
	now := m.now()
	if now.Before(ca.NotBefore) || !now.Before(ca.NotAfter) {
		return ErrExpired
	}
	m.authority, m.key = ca, key
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (m *Manager) CAPEM() string { return string(certPEM(m.authority.Raw)) }

func (m *Manager) TLSConfig() *tls.Config {
	pool := x509.NewCertPool()
	pool.AddCert(m.authority)
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{m.server},
		// The enrollment route is the only one accepting a grant without
		// a client certificate. Other routes also check its current fingerprint.
		ClientAuth:             tls.VerifyClientCertIfGiven,
		ClientCAs:              pool,
		SessionTicketsDisabled: true,
	}
}

func csrKey(csr []byte) (ed25519.PublicKey, error) {
	request, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		return nil, ErrInvalid
	}
	key, ok := request.PublicKey.(ed25519.PublicKey)
	if !ok || request.CheckSignature() != nil {
		return nil, ErrInvalid
	}
	return key, nil
}

// A signed request proves possession while keeping the device private key
// off the receiver. The returned certificate is pinned to this registry entry.
func (m *Manager) issue(d Device, key ed25519.PublicKey, now time.Time) (enrolled, issued, error) {
	until := minTime(now.Add(deviceTTL), m.authority.NotAfter).Truncate(time.Second)
	if now.Before(m.authority.NotBefore) || !now.Before(until) {
		return enrolled{}, issued{}, ErrExpired
	}
	leaf := x509.Certificate{
		Subject:     pkix.Name{CommonName: d.ID},
		NotBefore:   now.Add(-time.Minute),
		NotAfter:    until,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, m.authority, key, m.key)
	if err != nil {
		return enrolled{}, issued{}, ErrUnavailable
	}
	d.ExpiresAt = timestamp(until)
	return enrolled{Device: d, Fingerprint: digest(der)}, issued{d, string(certPEM(der))}, nil
}

func peerDeviceID(conn *tls.ConnectionState) string {
	if conn == nil || len(conn.PeerCertificates) == 0 {
		return ""
	}
	return conn.PeerCertificates[0].Subject.CommonName
}

func (m *Manager) authenticate(d enrolled, conn *tls.ConnectionState, now time.Time, delivery bool) (enrolled, error) {
	if conn == nil || len(conn.PeerCertificates) == 0 || len(conn.VerifiedChains) == 0 {
		return enrolled{}, ErrRevoked
	}
	cert := conn.PeerCertificates[0]
	chain := conn.VerifiedChains[0]
	if d.ID != cert.Subject.CommonName || d.Revoked || len(chain) != 2 || !bytes.Equal(chain[1].Raw, m.authority.Raw) {
		return enrolled{}, ErrRevoked
	}
	fingerprint := digest(cert.Raw)
	if fingerprint != d.Fingerprint {
		if !delivery || fingerprint != d.Pending {
			return enrolled{}, ErrRevoked
		}
		// This is a copy. Promotion commits only after durable acceptance
		// and a successful registry write in receive.
		d.Fingerprint, d.Pending = fingerprint, ""
		d.ExpiresAt = timestamp(cert.NotAfter)
	}
	// A keep-alive connection can outlive the certificate used for the
	// original handshake. Check time and current authority on every request.
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) ||
		now.Before(m.authority.NotBefore) || !now.Before(m.authority.NotAfter) {
		return enrolled{}, ErrExpired
	}
	return d, nil
}
