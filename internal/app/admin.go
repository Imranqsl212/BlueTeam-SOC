package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"unicode/utf8"

	"bluesoc/internal/access"
	"bluesoc/internal/team"
)

// Administrative operations use small, flat objects with exact field names.
// Reject duplicate, ambiguous and null values before opening a transaction.
func adminBody(r *http.Request, fields map[string]any) error {
	return readAdminFields(r.Body, 4096, fields)
}

// readAdminFields consumes exactly one object. A caller accepting nested
// administrative objects passes those as RawMessage and checks each again.
func readAdminFields(in io.Reader, limit int64, fields map[string]any) error {
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return team.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return team.ErrInvalid
	}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if !ok || err != nil || fields[k] == nil {
			return team.ErrInvalid
		}
		var v json.RawMessage
		if d.Decode(&v) != nil || bytes.Equal(v, []byte("null")) || json.Unmarshal(v, fields[k]) != nil {
			return team.ErrInvalid
		}
		delete(fields, k)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return team.ErrInvalid
	}
	return nil
}

func (s *Store) administer(r *http.Request, w, path string) (any, error) {
	ctx := r.Context()
	if s.teamDB == nil {
		return nil, sql.ErrNoRows
	}
	id, ok := access.From(ctx)
	if !ok || id.Role != "admin" || s.teamPolicy[w][id.ID] != "admin" {
		return nil, team.ErrDenied
	}
	if path != "team/audit" && r.URL.RawQuery != "" {
		return nil, team.ErrInvalid
	}
	switch r.Method + " " + path {
	case "GET team/reconcile":
		if r.URL.RawQuery != "" {
			return nil, team.ErrInvalid
		}
		return team.ReconcileWorkspace(ctx, s.teamDB, id.ID, w)
	case "GET team/grants":
		return team.Members(ctx, s.teamDB, id.ID, w, s.teamPolicy[w])
	case "POST team/grants":
		var p team.AccessChange
		if err := adminBody(r, map[string]any{"actor": &p.Actor, "role": &p.Role, "revision": &p.Revision, "reason": &p.Reason}); err != nil {
			return nil, err
		}
		return team.ChangeAccess(ctx, s.teamDB, id.ID, w, s.teamPolicy[w], p)
	case "GET team/audit":
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return nil, team.ErrInvalid
		}
		for k, v := range q {
			if len(v) != 1 || k != "stream" && k != "before" {
				return nil, team.ErrInvalid
			}
		}
		return team.ReadAudit(ctx, s.teamDB, id.ID, w, q.Get("stream"), q.Get("before"))
	case "POST team/retention":
		var p team.RetentionRequest
		if err := adminBody(r, map[string]any{"keep_days": &p.KeepDays, "keep_latest": &p.KeepLatest, "cutoff": &p.Cutoff, "confirm": &p.Confirm}); err != nil {
			return nil, err
		}
		return team.RetainHistory(ctx, s.teamDB, id.ID, w, p)
	}
	return nil, sql.ErrNoRows
}
