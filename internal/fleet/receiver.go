package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/readers"
)

const (
	enrollPath  = "/v1/enroll"
	rotatePath  = "/v1/rotate"
	sendPath    = "/v1/telemetry"
	maxRowBytes = 256 << 10
)

// This type is the complete issuance response. Private keys never appear
// in the wire protocol.
type issued struct {
	Device  Device `json:"device"`
	CertPEM string `json:"cert_pem"`
}

type batch struct {
	Rows    []json.RawMessage `json:"rows"`
	Version string            `json:"version"`
}

// Decode each field exactly once. encoding/json otherwise accepts duplicate
// keys and case-insensitive matches when unmarshaling into a struct.
func object(b []byte, visit func(string, json.RawMessage) error) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') || !utf8.Valid(b) {
		return ErrInvalid
	}
	seen := make(map[string]bool)
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || seen[key] || len(seen) >= 128 {
			return ErrInvalid
		}
		seen[key] = true
		var v json.RawMessage
		if dec.Decode(&v) != nil || visit(key, v) != nil {
			return ErrInvalid
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

func decodeBatch(b []byte) (batch, error) {
	var x batch
	err := object(b, func(k string, value json.RawMessage) error {
		switch k {
		case "version":
			return json.Unmarshal(value, &x.Version)
		case "rows":
			dec := json.NewDecoder(bytes.NewReader(value))
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				return ErrInvalid
			}
			x.Rows = []json.RawMessage{}
			for dec.More() {
				var row json.RawMessage
				if len(x.Rows) == MaxRows || dec.Decode(&row) != nil || len(row) > maxRowBytes || bytes.ContainsAny(row, "\r\n") {
					return ErrInvalid
				}
				x.Rows = append(x.Rows, row)
			}
			return nil
		default:
			return ErrInvalid
		}
	})
	if err != nil || x.Rows == nil || x.Version == "" || !label(x.Version) {
		return batch{}, ErrInvalid
	}
	return x, nil
}

// Enforce the certificate's scope independently of the endpoint schema
// reader. Identity and workspace are always assigned by the receiver.
func authorizeRow(d Device, row json.RawMessage) bool {
	var id, alias, kind, platform, arch, profile string
	var scope, metrics string
	var hasPPID, hasParent bool
	windows := d.OS == "windows"
	winSystem := windows && (d.Profile == "standard" || d.Profile == "advanced")
	err := object(row, func(field string, value json.RawMessage) error {
		if field != strings.ToLower(field) {
			return ErrInvalid
		}
		var target *string
		switch field {
		case "device_id":
			target = &id
		case "host_alias":
			target = &alias
		case "kind":
			target = &kind
		case "os":
			target = &platform
		case "arch":
			target = &arch
		case "collection_profile":
			target = &profile
		case "workspace", "source", "host", "profile":
			return ErrInvalid
		case "ppid":
			hasPPID = true
			if windows && string(value) != "0" {
				return ErrInvalid
			}
			return nil
		case "parent":
			hasParent = true
			if windows && string(value) != `""` {
				return ErrInvalid
			}
			return nil
		case "network_visibility", "software_visibility", "security_event_visibility":
			if (windows || d.Profile == "minimal" || d.Profile == "standard") &&
				string(value) != `"disabled"` && string(value) != `"unsupported"` {
				return ErrInvalid
			}
			return nil
		case "process_scope", "process_visibility", "process_count", "metrics_visibility":
			if windows {
				switch field {
				case "process_scope":
					scope = string(value)
					if scope != `"none"` && scope != `"single"` {
						return ErrInvalid
					}
				case "process_count":
					if string(value) != "0" && string(value) != "1" {
						return ErrInvalid
					}
				case "metrics_visibility":
					metrics = string(value)
					if !winSystem && metrics != `"disabled"` {
						return ErrInvalid
					}
				}
			}
			if d.Profile == "minimal" && string(value) != `"none"` && string(value) != `"disabled"` &&
				string(value) != `"unsupported"` && string(value) != "0" {
				return ErrInvalid
			}
			return nil
		case "cpu_total_ticks", "cpu_idle_ticks", "memory_total_bytes", "memory_available_bytes", "disk_total_bytes", "disk_available_bytes":
			if d.Profile == "minimal" || (windows && !winSystem) {
				return ErrInvalid
			}
			return nil
		default:
			return nil // the schema reader validates the remaining fields
		}
		if json.Unmarshal(value, target) != nil || *target == "" {
			return ErrInvalid
		}
		return nil
	})
	switch arch {
	case "aarch64":
		arch = "arm64"
	case "x86_64":
		arch = "amd64"
	}
	if err != nil || d.ID != id || d.Alias != alias || (platform != "" && platform != d.OS) ||
		(arch != "" && arch != d.Arch) || (profile != "" && profile != d.Profile) {
		return false
	}
	if windows {
		// A Windows custom grant currently enables only a single process.
		// In particular, it does not imply the Linux custom source set.
		switch kind {
		case "endpoint_registration":
			return platform == d.OS && arch == d.Arch
		case "connection_test":
			return true
		case "endpoint_health":
			return platform == d.OS && arch == d.Arch && profile == d.Profile &&
				scope != "" && metrics != "" && (!winSystem || scope == `"single"` && metrics != `"disabled"`)
		case "process_start", "process_observed", "process_exit":
			return (winSystem || d.Profile == "custom") && hasPPID && hasParent
		case "file_integrity_observation", "file_integrity_change", "file_integrity_error":
			return d.Profile == "advanced" && readers.ValidateWindowsFileRecord(row) == nil
		default:
			return false
		}
	}
	switch kind {
	case "endpoint_registration", "endpoint_health", "connection_test":
		return true
	case "process_start", "process_observed", "process_exit":
		return d.Profile != "minimal"
	case "file_integrity_observation", "file_integrity_change", "file_integrity_error",
		"network_connection", "login", "service_change", "security_event", "software_inventory":
		return d.Profile == "advanced" || d.Profile == "custom"
	}
	return false
}

// ExpectedDeviceID ties the enrollment wizard to a single invitation, even
// across a receiver restart. Use a separate namespace from the registry lookup
// digest. The grant remains a full 32 random bytes. The public ID authorizes
// nothing and is never accepted as a substitute for a token or a certificate.
func (g Grant) ExpectedDeviceID() string {
	return digest([]byte("bluesoc/device-id/v1\x00" + g.Token))[:32]
}

func (m *Manager) enroll(token string, key ed25519.PublicKey) (issued, error) {
	var result issued
	err := m.redeem(digest([]byte(token)), func(g pending) (enrolled, error) {
		now := m.now()
		if !g.ExpiresAt.After(now) {
			return enrolled{}, ErrDenied
		}
		d := Device{ID: Grant{Token: token}.ExpectedDeviceID(), Workspace: g.Workspace, Spec: g.Spec}
		record, cert, err := m.issue(d, key, now)
		result = cert
		return record, err
	})
	if err != nil {
		return issued{}, err
	}
	return result, nil
}

func (m *Manager) redeem(hash string, issue func(pending) (enrolled, error)) error {
	if m.indexID != "" {
		return m.redeemIndexed(hash, issue)
	}
	return m.access(true, func(s *registry) error {
		g, exists := s.Grants[hash]
		if !exists {
			return ErrDenied
		}
		record, err := issue(g)
		if err != nil {
			return err
		}
		if _, exists := s.Devices[record.ID]; exists {
			return ErrConflict
		}
		delete(s.Grants, hash)
		s.Devices[record.ID] = record
		return nil
	})
}

func (m *Manager) rotate(conn *tls.ConnectionState, key ed25519.PublicKey) (issued, error) {
	var result issued
	err := m.changeDevice(peerDeviceID(conn), ErrRevoked, func(stored *enrolled) error {
		now := m.now()
		d, err := m.authenticate(*stored, conn, now, false)
		if err != nil {
			return err
		}
		if key.Equal(conn.PeerCertificates[0].PublicKey) {
			return ErrInvalid
		}
		record, cert, err := m.issue(d.Device, key, now)
		if err != nil {
			return err
		}
		// Keep the last confirmed key valid until the next key proves
		// possession during a successful heartbeat or telemetry batch.
		// A retry with the confirmed key supersedes any lost response.
		d.Pending = record.Fingerprint
		*stored = d
		result = cert
		return nil
	})
	if err != nil {
		return issued{}, err
	}
	return result, nil
}

func (r Receipt) complete(n int) bool {
	return r.Accepted >= 0 && r.Accepted <= n && r.Duplicates == n-r.Accepted
}

func (m *Manager) receive(ctx context.Context, conn *tls.ConnectionState, b batch) (Receipt, error) {
	var receipt Receipt
	// Hold the same device lock used by Revoke through the durable write.
	// A later revocation cannot overtake an in-flight authorized callback.
	accessed := ingesttrace.Start(ctx, ingesttrace.DeviceAccess)
	err := m.changeDevice(peerDeviceID(conn), ErrRevoked, func(stored *enrolled) error {
		accessed()
		d, err := m.authenticate(*stored, conn, m.now(), true)
		if err != nil {
			return err
		}
		for _, row := range b.Rows {
			if !authorizeRow(d.Device, row) {
				return ErrInvalid
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d.Version = b.Version
		finish := ingesttrace.Start(ctx, ingesttrace.Delivery)
		receipt, err = m.deliver(ctx, d.Device, b.Rows)
		finish()
		if err != nil {
			return err
		}
		if !receipt.complete(len(b.Rows)) {
			return ErrUnavailable
		}
		d.LastSeen = timestamp(m.now())
		*stored = d
		return nil
	})
	return receipt, err
}

func failure(w http.ResponseWriter, err error) {
	status, public := http.StatusServiceUnavailable, ErrUnavailable
	switch {
	case errors.Is(err, ErrInvalid):
		status, public = http.StatusBadRequest, ErrInvalid
	case errors.Is(err, ErrDenied):
		status, public = http.StatusUnauthorized, ErrDenied
	case errors.Is(err, ErrRevoked):
		status, public = http.StatusForbidden, ErrRevoked
	case errors.Is(err, ErrExpired):
		status, public = http.StatusGone, ErrExpired
	case errors.Is(err, ErrConflict):
		status, public = http.StatusConflict, ErrConflict
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": public.Error()})
}

// Handler deliberately has no administration or lookup routes. Serve it
// only with TLSConfig, separately from the local dashboard.
func (m *Manager) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.TLS == nil || r.TLS.Version < tls.VersionTLS13 {
			failure(w, ErrDenied)
			return
		}
		path := r.URL.Path
		if path != enrollPath && path != rotatePath && path != sendPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
			r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.Header.Get("X-Workspace") != "" ||
			r.Header.Get("Content-Encoding") != "" || r.Header.Get("Origin") != "" {
			failure(w, ErrInvalid)
			return
		}
		var token string
		if path == enrollPath {
			token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if len(r.Header.Values("Authorization")) != 1 || r.Header.Get("Authorization") == token || !digestPattern.MatchString(token) {
				failure(w, ErrDenied)
				return
			}
		} else if len(r.TLS.VerifiedChains) == 0 || len(r.Header.Values("Authorization")) != 0 {
			failure(w, ErrRevoked)
			return
		}
		limit := int64(8 << 10)
		if path == sendPath {
			limit = MaxBatchBytes
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			failure(w, ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), deliveryTimeout)
		defer cancel()
		var out any
		if path == sendPath {
			b, parseErr := decodeBatch(body)
			if parseErr != nil {
				failure(w, ErrInvalid)
				return
			}
			out, err = m.receive(ctx, r.TLS, b)
		} else {
			var csr []byte
			err = object(body, func(name string, value json.RawMessage) error {
				if name != "csr" {
					return ErrInvalid
				}
				return json.Unmarshal(value, &csr)
			})
			key, parseErr := csrKey(csr)
			if err != nil || parseErr != nil {
				failure(w, ErrInvalid)
				return
			}
			if path == enrollPath {
				out, err = m.enroll(token, key)
			} else {
				out, err = m.rotate(r.TLS, key)
			}
		}
		if err != nil {
			failure(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	})
}
