// Package access provides optional local HTTP authorization for Lite.
// Policies are immutable after loading. The loopback and origin checks in
// the application remain mandatory regardless of the authentication mode.
package access

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/privatefs"
)

var (
	name          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	expiryStamp   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	invalidPolicy = errors.New("invalid access policy, check IDs, token hashes, roles, workspace lists and optional expiration")
)

type Identity struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	workspaces map[string]bool
	expiresAt  time.Time
}

func (id Identity) active() bool {
	return id.expiresAt.IsZero() || time.Now().Before(id.expiresAt)
}

func (id Identity) Allows(w string) bool {
	return id.active() && name.MatchString(w) && (id.workspaces[w] || id.CanCreate())
}

// CanCreate is true for administrators who may also access any newly
// assigned workspace ID. Explicit workspace lists cover existing IDs only.
func (id Identity) CanCreate() bool {
	return id.Role == "admin" && id.workspaces["*"] && id.active()
}

// MayCreate preserves the ungated local mode. Guarded endpoints must check
// this after binding the request, before writing to a new workspace.
func MayCreate(ctx context.Context) bool {
	id, restricted := From(ctx)
	return !restricted || id.CanCreate()
}

type contextKey struct{}

func From(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok
}

type account struct {
	identity Identity
	digest   [sha256.Size]byte
}

type Policy struct{ accounts []account }

// EachGrant exposes only role assignments, never token material. Team uses
// explicit workspaces so that newly imported data cannot inherit broad access.
func (p *Policy) EachGrant(add func(string, string, string)) error {
	if p == nil || len(p.accounts) == 0 {
		return invalidPolicy
	}
	for _, account := range p.accounts {
		id := account.identity
		// Expiration limits the credential, not the configured membership.
		// A wildcard is invalid in Team even after its credential expires.
		if id.workspaces["*"] {
			return errors.New("Team requires explicit workspace IDs for every account")
		}
		for w := range id.workspaces {
			add(id.ID, id.Role, w)
		}
	}
	return nil
}

// Decode exact keys once. encoding/json struct binding alone would permit
// duplicate names and case-insensitive aliases for security-sensitive fields.
func fields(data []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || out[k] != nil {
			return nil, false
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil, false
		}
		out[k] = v
	}
	return out, true
}

// Load reads an owner-private, bounded JSON array. Return only generic
// diagnostics so that malformed input cannot echo confidential file contents.
func Load(path string) (*Policy, error) {
	const maxBytes = 1 << 20
	privateFile := errors.New("access policy must be a readable regular file owned by the current user with mode 0400 or 0600")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, privateFile
	}
	file, err := privatefs.OpenRead(path)
	if err != nil {
		return nil, privateFile
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !os.SameFile(fi, st) || (runtime.GOOS != "windows" && st.Mode() != 0400 && st.Mode() != 0600) {
		return nil, privateFile
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, invalidPolicy
	}
	var list []json.RawMessage
	if json.Unmarshal(data, &list) != nil || len(list) == 0 || len(list) > 1024 {
		return nil, invalidPolicy
	}
	p := &Policy{}
	assignments := 0
	ids := map[string]bool{}
	hashes := map[[sha256.Size]byte]bool{}
	for _, entry := range list {
		values, ok := fields(entry)
		var id Identity
		var digest string
		var allow []string
		if raw, present := values["expires_at"]; present {
			var stamp string
			if json.Unmarshal(raw, &stamp) != nil || !expiryStamp.MatchString(stamp) {
				return nil, invalidPolicy
			}
			expiration, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil || expiration.IsZero() {
				return nil, invalidPolicy
			}
			id.expiresAt = expiration.UTC()
			delete(values, "expires_at")
		}
		if !ok || len(values) != 4 || json.Unmarshal(values["id"], &id.ID) != nil ||
			json.Unmarshal(values["role"], &id.Role) != nil || json.Unmarshal(values["token_sha256"], &digest) != nil ||
			json.Unmarshal(values["workspaces"], &allow) != nil || len(allow) == 0 || len(allow) > 256 ||
			!name.MatchString(id.ID) || id.ID == "local" || ids[id.ID] || len(digest) != 64 {
			return nil, invalidPolicy
		}
		assignments += len(allow)
		if assignments > 65536 {
			return nil, invalidPolicy
		}
		switch id.Role {
		case "viewer", "analyst", "approver", "admin":
		default:
			return nil, invalidPolicy
		}
		var sum [sha256.Size]byte
		if _, err := hex.Decode(sum[:], []byte(digest)); err != nil || hashes[sum] {
			return nil, invalidPolicy
		}
		id.workspaces = map[string]bool{}
		for _, w := range allow {
			if id.workspaces[w] || (!name.MatchString(w) && !(w == "*" && id.Role == "admin" && len(allow) == 1)) {
				return nil, invalidPolicy
			}
			id.workspaces[w] = true
		}
		hashes[sum], ids[id.ID] = true, true
		p.accounts = append(p.accounts, account{id, sum})
	}
	return p, nil
}

func (p *Policy) authenticate(headers http.Header) (Identity, bool) {
	auth := headers.Values("Authorization")
	if len(auth) != 1 || p == nil {
		return Identity{}, false
	}
	token, ok := strings.CutPrefix(auth[0], "Bearer ")
	if !ok || len(token) != 64 {
		return Identity{}, false
	}
	if _, err := hex.DecodeString(token); err != nil {
		return Identity{}, false
	}
	// Hash the presented UTF-8 token exactly, without decoding or case folding.
	digest := sha256.Sum256([]byte(token))
	var result Identity
	for _, entry := range p.accounts {
		if subtle.ConstantTimeCompare(entry.digest[:], digest[:]) == 1 {
			result = entry.identity
		}
	}
	return result, result.ID != "" && result.active()
}

func (p *Policy) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" && !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(out, r)
			return
		}
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("X-Content-Type-Options", "nosniff")
		out.Header().Set("Content-Type", "application/json")
		id, ok := p.authenticate(r.Header)
		if !ok {
			out.Header().Set("WWW-Authenticate", `Bearer realm="Blue SOC"`)
			out.WriteHeader(http.StatusUnauthorized)
			io.WriteString(out, `{"error":"authentication required"}`)
			return
		}
		ctx := context.WithValue(r.Context(), contextKey{}, id)
		if !id.expiresAt.IsZero() {
			// Propagate expiry to active streams and in-flight queries. Keep the
			// identity bound so an expired request never becomes unguarded.
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, id.expiresAt)
			defer cancel()
		}
		scoped := r.Clone(ctx)
		scoped.Header.Del("Authorization")
		scoped.Header.Del("Cookie")
		workspaces := r.Header.Values("X-Workspace")
		if len(workspaces) != 1 || !id.Allows(workspaces[0]) || !permitted(id.Role, scoped) {
			out.WriteHeader(http.StatusForbidden)
			io.WriteString(out, `{"error":"access denied"}`)
			return
		}
		next.ServeHTTP(out, scoped)
	})
}

func permitted(role string, r *http.Request) bool {
	if role == "admin" {
		return true
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/")
	if !ok {
		return false
	}
	parts := strings.Split(path, "/")
	switch r.Method {
	case http.MethodGet:
		if parts[0] == "rule-impact" {
			return (role == "analyst" || role == "approver") && len(parts) <= 2
		}
		if parts[0] == "services" {
			return true // The service handler validates the exact scoped resource.
		}
		switch path {
		case "providers", "analyst":
			return role == "analyst" || role == "approver"
		case "session", "fleet", "state", "events", "events/detail", "health", "ingestion/health", "live", "library", "academy", "coverage":
			return true
		}
		return len(parts) == 3 && parts[0] == "cases" && name.MatchString(parts[1]) && (parts[2] == "replay" || parts[2] == "history")
	case http.MethodPatch:
		return role == "analyst" && len(parts) == 2 && parts[0] == "cases" && name.MatchString(parts[1])
	case http.MethodPost:
		if parts[0] == "rule-impact" {
			return role == "analyst" && (len(parts) == 1 || len(parts) == 3 && parts[2] == "submit") ||
				role == "approver" && len(parts) == 3 && (parts[2] == "activate" || parts[2] == "reject")
		}
		if len(parts) == 4 && parts[0] == "services" && parts[2] == "trace" && parts[3] == "read" {
			// This only confirms an already authorized SSE frame in memory.
			// It cannot acknowledge a notification or change a case.
			return true
		}
		if len(parts) == 5 && parts[0] == "services" && parts[2] == "cases" && parts[4] == "analysis" {
			return role == "analyst" || role == "approver"
		}
		if len(parts) == 5 && parts[0] == "services" && parts[2] == "cases" && parts[4] == "regression" {
			return role == "analyst"
		}
		if len(parts) == 4 && parts[0] == "services" && parts[2] == "protection" {
			switch parts[3] {
			case "propose":
				return role == "analyst"
			case "approve", "rollback":
				return role == "approver"
			case "cancel":
				return role == "analyst" || role == "approver"
			}
			return false
		}
		if len(parts) == 4 && parts[0] == "services" && parts[2] == "notifications" && parts[3] == "acknowledge" {
			return role == "analyst" || role == "approver"
		}
		if path == "questions" || path == "questions/model" || path == "providers/test" || path == "providers/compare" || path == "providers/stream" || path == "providers/defaults" || path == "analyst/run" {
			return role == "analyst" || role == "approver"
		}
		if path == "assist" && (role == "analyst" || role == "approver") {
			return assistAllowed(role, r)
		}
		if role != "analyst" {
			return false
		}
		switch path {
		case "preview", "tests", "library", "academy":
			return true
		}
		return len(parts) == 3 && parts[0] == "tests" && name.MatchString(parts[1]) && parts[2] == "run"
	}
	return false
}

func assistAllowed(role string, r *http.Request) bool {
	// The downstream simulation engine validates the rest of the operation
	// against the same immutable bytes and the current case snapshot.
	if r.Body == nil {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 8193))
	if err != nil || len(data) > 8192 {
		return false
	}
	values, ok := fields(data)
	var op string
	if !ok || json.Unmarshal(values["op"], &op) != nil {
		return false
	}
	for k := range values {
		if k != "op" && strings.EqualFold(k, "op") {
			return false
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	switch op {
	case "inspect", "cancel":
		return true
	case "prepare":
		return role == "analyst"
	case "approve", "reject", "simulate":
		return role == "approver"
	}
	return false
}
