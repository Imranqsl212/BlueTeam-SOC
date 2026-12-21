package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const deliveryTimeout = 15 * time.Second

func receiverURL(origin, route string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		!validHosts([]string{u.Hostname()}) || (u.Path != "" && u.Path != "/") ||
		u.RawPath != "" || strings.ContainsAny(origin, "?#") || strings.HasSuffix(u.Host, ":") {
		return "", ErrInvalid
	}
	if port := u.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return "", ErrInvalid
		}
	}
	u.Path = route
	return u.String(), nil
}

func clientTLS(caPEM string, id *Identity) (*tls.Config, error) {
	if len(caPEM) > 16<<10 {
		return nil, ErrInvalid
	}
	block, rest := pem.Decode([]byte(caPEM))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, ErrInvalid
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !ca.IsCA || ca.CheckSignatureFrom(ca) != nil {
		return nil, ErrInvalid
	}
	now := time.Now()
	if now.Before(ca.NotBefore) || !now.Before(ca.NotAfter) {
		return nil, ErrExpired
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots}
	if id == nil {
		return cfg, nil
	}
	pair, err := tls.X509KeyPair([]byte(id.CertPEM), []byte(id.KeyPEM))
	if err != nil || len(pair.Certificate) != 1 {
		return nil, ErrInvalid
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || cert.Subject.CommonName != id.Device.ID || !devicePattern.MatchString(id.Device.ID) ||
		!id.Device.Spec.valid() || !workspacePattern.MatchString(id.Device.Workspace) ||
		id.Device.ExpiresAt != timestamp(cert.NotAfter) {
		return nil, ErrInvalid
	}
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return nil, ErrExpired
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, ErrInvalid
	}
	cfg.Certificates = []tls.Certificate{pair}
	return cfg, nil
}

// This transport never uses proxy environment variables, system CA roots
// or redirects. In particular, a redirect cannot forward the one-time grant.
func post(ctx context.Context, origin, caPEM, route, token string, id *Identity, data []byte, out any) error {
	endpoint, err := receiverURL(origin, route)
	if err != nil {
		return err
	}
	cfg, err := clientTLS(caPEM, id)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return ErrInvalid
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{
		Timeout: deliveryTimeout + 5*time.Second,
		Transport: &http.Transport{
			TLSClientConfig:        cfg,
			TLSHandshakeTimeout:    5 * time.Second,
			MaxResponseHeaderBytes: 16 << 10,
			DisableCompression:     true,
			DisableKeepAlives:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var invalid x509.CertificateInvalidError
		if errors.As(err, &invalid) && invalid.Reason == x509.Expired {
			return ErrExpired
		}
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return fmt.Errorf("%w: receiver certificate or hostname did not verify", ErrInvalid)
		}
		return ErrUnavailable
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return ErrDenied
	case http.StatusForbidden:
		return ErrRevoked
	case http.StatusGone:
		return ErrExpired
	case http.StatusConflict:
		return ErrConflict
	default:
		if response.StatusCode >= 500 || response.StatusCode == 429 {
			return ErrUnavailable
		}
		return ErrInvalid
	}
	const maxResponse = 32 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse {
		return ErrUnavailable
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF || !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return ErrInvalid
	}
	return nil
}

func certificate(ctx context.Context, origin, caPEM, token string, old *Identity) (Identity, error) {
	route := enrollPath
	if old != nil {
		route = rotatePath
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Identity{}, ErrUnavailable
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return Identity{}, ErrUnavailable
	}
	b, err := keyPEM(key)
	if err != nil {
		return Identity{}, ErrUnavailable
	}
	body, err := json.Marshal(map[string][]byte{"csr": csr})
	if err != nil {
		return Identity{}, ErrInvalid
	}
	var cert issued
	if err = post(ctx, origin, caPEM, route, token, old, body, &cert); err != nil {
		return Identity{}, err
	}
	if old != nil && (old.Device.ID != cert.Device.ID || old.Device.Workspace != cert.Device.Workspace ||
		old.Device.OS != cert.Device.OS || old.Device.Arch != cert.Device.Arch ||
		old.Device.Alias != cert.Device.Alias || old.Device.Profile != cert.Device.Profile) {
		return Identity{}, ErrInvalid
	}
	result := Identity{Device: cert.Device, CertPEM: cert.CertPEM, KeyPEM: string(b)}
	if _, err := clientTLS(caPEM, &result); err != nil {
		return Identity{}, err
	}
	return result, nil
}

// Enroll exchanges a one-time grant over CA-pinned HTTPS. The caller must
// store the returned identity in a private file and clear the grant.
func Enroll(ctx context.Context, origin, caPEM, token string) (Identity, error) {
	if !digestPattern.MatchString(token) {
		return Identity{}, ErrDenied
	}
	return certificate(ctx, origin, caPEM, token, nil)
}

// Rotate provisions a replacement for this device. Persist it before calling
// Send. Only the first successful delivery with this key retires the old key.
func Rotate(ctx context.Context, origin, caPEM string, id Identity) (Identity, error) {
	return certificate(ctx, origin, caPEM, "", &id)
}

// Send preserves the exact spool row bytes and accepts only a full durable
// receipt. An empty batch is a heartbeat and does not claim event acceptance.
func Send(ctx context.Context, origin, caPEM string, id Identity, rows []json.RawMessage, version string) (Receipt, error) {
	if len(rows) > MaxRows || version == "" || !label(version) {
		return Receipt{}, ErrInvalid
	}
	v, err := json.Marshal(version)
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	var body bytes.Buffer
	body.WriteString(`{"version":`)
	body.Write(v)
	body.WriteString(`,"rows":[`)
	for i, row := range rows {
		if i > 0 {
			body.WriteByte(',')
		}
		if len(row) > maxRowBytes || body.Len()+len(row)+2 > MaxBatchBytes || !json.Valid(row) || bytes.ContainsAny(row, "\r\n") {
			return Receipt{}, ErrInvalid
		}
		body.Write(row)
	}
	body.WriteString("]}")
	r := Receipt{Accepted: -1, Duplicates: -1}
	if err := post(ctx, origin, caPEM, sendPath, "", &id, body.Bytes(), &r); err != nil {
		return Receipt{}, err
	}
	if !r.complete(len(rows)) {
		return Receipt{}, ErrInvalid
	}
	return r, nil
}

// CheckReceiver verifies reachability, CA, validity period and hostname.
// It performs only the TLS handshake. No token, HTTP request or device
// identity is sent. Successful transport says nothing about grant validity.
func CheckReceiver(ctx context.Context, origin, caPEM string) error {
	endpoint, err := receiverURL(origin, "/")
	if err != nil {
		return err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return ErrInvalid
	}
	cfg, err := clientTLS(caPEM, nil)
	if err != nil {
		return err
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	cfg.ServerName = u.Hostname()
	dialer := tls.Dialer{Config: cfg}
	deadline, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	conn, err := dialer.DialContext(deadline, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return fmt.Errorf("%w: check the receiver name, trusted grant and clock", ErrInvalid)
		}
		return fmt.Errorf("%w: check the private address, port and network route", ErrUnavailable)
	}
	return conn.Close()
}
