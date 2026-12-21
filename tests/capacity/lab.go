package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

const (
	origin     = "http://127.0.0.1:8123"
	searchPath = "events?from=2026-01-01T00:00:00Z&to=2026-01-01T00:00:01Z"
	replyLimit = 256 << 10
)

type lab struct {
	profile profile
	store   *app.Store
	handler http.Handler
	tokens  []string
	f       fixture
	m       *metrics
	anchors []model.Case
}

func (l *lab) setup(ctx context.Context, dir string) error {
	p := l.profile
	// Seed only the workspace definitions directly, keeping the four names
	// reproducible. Every event, heartbeat and case mutation goes through Lite.
	for i := range p.Workspaces {
		if _, err := l.store.DB.ExecContext(ctx, "INSERT INTO spaces(w,source,a,b,summary) VALUES(?,?,?,?,?)",
			workspace(i), source(i), rule, rule, "{}"); err != nil {
			return errors.New("workspace initialization failed")
		}
	}
	var accounts []object
	for i := range p.Accounts {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return errors.New("temporary identity creation failed")
		}
		token := hex.EncodeToString(key)
		l.tokens = append(l.tokens, token)
		role := "analyst"
		if i >= p.Accounts-p.Workspaces {
			role = "admin"
		} // Single-workspace ingress grants.
		accounts = append(accounts, object{"id": actor(i), "role": role, "workspaces": []string{workspace(i % p.Workspaces)}, "token_sha256": digest([]byte(token))})
	}
	data, _ := json.Marshal(accounts)
	path := filepath.Join(dir, "participants.json")
	if os.WriteFile(path, data, 0600) != nil {
		return errors.New("cannot create private fixture policy")
	}
	policy, err := access.Load(path)
	if err != nil || os.Remove(path) != nil {
		return errors.New("cannot load or retire fixture policy")
	}
	l.handler = policy.Wrap(l.store.Handler("127.0.0.1:8123", http.NotFoundHandler()))
	for _, r := range l.f.Anchors {
		if err := l.send(ctx, r, "anchor"); err != nil {
			return err
		}
	}
	for _, r := range l.f.Heartbeats[:p.Endpoints] {
		if err := l.send(ctx, r, "heartbeat"); err != nil {
			return err
		}
	}
	for i := range p.Accounts {
		tenant := i % p.Workspaces
		var state snapshot
		if err := l.call(ctx, i, tenant, "authorize", "GET", "state", nil, &state); err != nil {
			return err
		}
		if !state.valid(i, tenant) || len(state.Cases) != 1 || !slices.Equal(state.Cases[0].EventIDs, []string{seedID}) {
			return errors.New("unexpected workspace grant or initial case")
		}
		if i < p.Workspaces {
			l.anchors = append(l.anchors, state.Cases[0])
		}
		if err := l.call(ctx, i, (tenant+1)%p.Workspaces, "deny", "GET", "state", nil, nil); err != nil {
			return err
		}
	}
	return nil
}

func (l *lab) request(ctx context.Context, account, tenant int, method, path string, data []byte) *http.Request {
	r := httptest.NewRequestWithContext(ctx, method, origin+"/api/v1/"+path, bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer "+l.tokens[account])
	r.Header.Set("X-Workspace", workspace(tenant))
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	return r
}

type boundedReply struct {
	headers  http.Header
	code     int
	buf      bytes.Buffer
	overflow bool
}

func (b *boundedReply) Header() http.Header  { return b.headers }
func (b *boundedReply) WriteHeader(code int) { b.code = code }
func (b *boundedReply) Write(p []byte) (int, error) {
	if len(p)+b.buf.Len() > replyLimit {
		b.overflow = true
		return 0, errors.New("reply exceeded ceiling")
	}
	return b.buf.Write(p)
}

func (l *lab) call(ctx context.Context, account, tenant int, op, method, path string, payload, out any) (err error) {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var data []byte
	if payload != nil {
		data, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	req := l.request(ctx, account, tenant, method, path, data)
	reply := &boundedReply{headers: make(http.Header), code: 200}
	l.m.start()
	start := time.Now()
	l.handler.ServeHTTP(reply, req)
	elapsed := time.Since(start)
	defer func() { l.m.finish(op, tenant, elapsed, err, len(data), reply.buf.Len()) }()
	if reply.overflow {
		return errors.New("response budget exceeded")
	}
	if op == "deny" {
		if reply.code != 403 || reply.buf.String() != `{"error":"access denied"}` {
			return errors.New("cross-workspace request did not fail closed")
		}
		return nil
	}
	if reply.code == http.StatusInsufficientStorage || (reply.code != 200 && bytes.Contains(reply.buf.Bytes(), []byte("database or disk is full"))) {
		return fmt.Errorf("%s storage limit reached (SQLITE_FULL)", op)
	}
	if reply.code != 200 || json.Unmarshal(reply.buf.Bytes(), out) != nil {
		return fmt.Errorf("%s returned invalid response or HTTP %d", op, reply.code)
	}
	return nil
}

func (l *lab) send(ctx context.Context, r row, op string) error {
	payload := object{"source": source(r.Tenant), "product": "windows", "user": "synthetic", "data": r.Raw, "append": true}
	var out struct {
		Workspace string
		Summary   ingest.Summary
	}
	if op == "ingest" || op == "heartbeat" && strings.HasPrefix(r.ID, "pulse-") {
		l.m.submit(r)
	}
	if err := l.call(ctx, r.Tenant+l.profile.Accounts-l.profile.Workspaces, r.Tenant, op, "POST", "imports", payload, &out); err != nil {
		return err
	}
	s := out.Summary
	l.m.rejected += s.Invalid + s.Conflicts
	want := 1
	if op == "retry" {
		want = 0
	}
	if out.Workspace != workspace(r.Tenant) || s.Accepted != want || s.Duplicates != 1-want || s.Conflicts != 0 || s.Invalid != 0 {
		return errors.New("unexpected ingest accounting or workspace")
	}
	return nil
}

type snapshot struct {
	Workspace, Actor, Source string
	Workspaces               []string
	Cases                    []model.Case
}

func (s snapshot) valid(account, tenant int) bool {
	w := workspace(tenant)
	if s.Actor != actor(account) || s.Workspace != w || s.Source != source(tenant) || !slices.Equal(s.Workspaces, []string{w}) {
		return false
	}
	for _, c := range s.Cases {
		if c.Workspace != w || c.Source != s.Source {
			return false
		}
	}
	return true
}

func (l *lab) interact(ctx context.Context, i int, op string) error {
	t := i % l.profile.Workspaces
	anchor := l.f.Anchors[t]
	switch op {
	case "search":
		var result struct {
			Events []model.Event
			Next   string
		}
		if err := l.call(ctx, i, t, op, "GET", searchPath, nil, &result); err != nil {
			return err
		}
		if len(result.Events) == 1 && result.Next == "" && anchor.matches(result.Events[0]) {
			return nil
		}
	case "dashboard":
		var h app.IngestionHealth
		if err := l.call(ctx, i, t, op, "GET", "ingestion/health", nil, &h); err != nil {
			return err
		}
		if h.Workspace == workspace(t) && h.Source == source(t) && h.AlertCount >= 1 && h.EventCount >= 2 {
			return nil
		}
	case "open_evidence":
		var detail struct {
			Event model.Event
			Raw   string
		}
		if err := l.call(ctx, i, t, op, "GET", "events/detail?id="+seedID, nil, &detail); err != nil {
			return err
		}
		if detail.Raw == anchor.Raw && anchor.matches(detail.Event) {
			return nil
		}
	case "list_cases":
		var s snapshot
		if err := l.call(ctx, i, t, op, "GET", "state", nil, &s); err != nil {
			return err
		}
		if s.valid(i, t) && slices.ContainsFunc(s.Cases, func(c model.Case) bool { return c.ID == l.anchors[t].ID }) {
			return nil
		}
	case "edit_case":
		before := l.anchors[t]
		var c model.Case
		if err := l.call(ctx, i, t, op, "PATCH", "cases/"+before.ID, object{"version": before.Version, "note": note}, &c); err != nil {
			return err
		}
		if c.ID == before.ID && c.Workspace == workspace(t) && c.Version == before.Version+1 && slices.Equal(c.Notes, []string{note}) {
			return nil
		}
	}
	return errors.New("interaction data or authorization mismatch")
}
