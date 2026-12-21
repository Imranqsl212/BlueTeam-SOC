package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/fleet"
	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/team"
)

const rule = "title: Synthetic sleep in the Team load lab\nid: lab-load-sleep\nlogsource:\n  product: bluesoc-endpoint\n  category: process_creation\ndetection:\n  selected:\n    name: sleep\n  condition: selected\nlevel: low\n"

type lab struct {
	dir, scope        string
	accounts, streams int
	pg                *sql.DB
	store             *app.Store
	tokens            map[string]string
	ui, sensor        *httptest.Server
	client            *http.Client
	receiverLease     *fleet.ReceiverLease
	ca                string
	timing            *commitSamples
	heartbeats        map[string]bool
	observer          *receiverObserver
}

func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func actorName(i int) string {
	switch i {
	case 0:
		return "admin"
	case 1:
		return "one"
	case 2:
		return "two"
	}
	return fmt.Sprintf("analyst-%02d", i)
}
func (l *lab) grant(i int) team.Grant {
	role := "analyst"
	if i == 0 {
		role = "admin"
	}
	return team.Grant{Actor: l.scope + "-" + actorName(i), Role: role, Workspace: l.scope}
}
func (l *lab) policy() (*access.Policy, error) {
	l.tokens = map[string]string{}
	var rows []object
	for i := range l.accounts {
		actor := actorName(i)
		grant := l.grant(i)
		var secret [32]byte
		rand.Read(secret[:])
		l.tokens[actor] = hash(secret[:])
		rows = append(rows, object{"id": grant.Actor, "role": grant.Role, "token_sha256": hash([]byte(l.tokens[actor])), "workspaces": []string{l.scope}})
	}
	data, err := json.Marshal(rows)
	path := filepath.Join(l.dir, "access.json")
	if err != nil || os.WriteFile(path, data, 0600) != nil {
		return nil, errors.New("cannot create temporary policy")
	}
	return access.Load(path)
}

func (l *lab) start(ctx context.Context, p stage) error {
	policy, err := l.policy()
	if err != nil {
		return errors.New("cannot create disposable identities")
	}
	return l.startWithPolicy(ctx, p, policy)
}

func (l *lab) startWithPolicy(ctx context.Context, p stage, policy *access.Policy) error {
	var err error
	seed := app.Seed{Data: "{\"id\":\"sample\",\"kind\":\"login\",\"ts\":\"2026-01-01T01:00:00Z\"}", A: rule, B: rule}
	l.store, err = app.Open(filepath.Join(l.dir, "projection.db"), seed, false)
	if err != nil {
		return errors.New("cannot initialize the SQLite projection")
	}
	s := l.store
	if err = limitProjection(ctx, s.DB, p.SQLite); err != nil {
		return err
	}
	if s.CheckFleetMode(ctx, l.scope, true, true, policy) != nil || s.Bootstrap(ctx) != nil {
		return errors.New("dedicated live workspace initialization failed")
	}
	l.sensor = httptest.NewUnstartedServer(nil)
	l.ui = httptest.NewUnstartedServer(nil)
	for _, server := range []*httptest.Server{l.sensor, l.ui} {
		addr, ok := server.Listener.Addr().(*net.TCPAddr)
		if !ok || !addr.IP.IsLoopback() || addr.IP.String() != "127.0.0.1" {
			return errors.New("IPv4 loopback required")
		}
		server.Config.BaseContext = func(net.Listener) context.Context { return ctx }
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.Config.ReadHeaderTimeout = 4 * time.Second
		server.Config.IdleTimeout = 10 * time.Second
	}
	l.receiverLease, err = fleet.AcquireReceiver(filepath.Join(l.dir, "receiver"))
	if err != nil {
		return errors.New("cannot acquire the temporary receiver lease")
	}
	receiver, err := s.EnableIndexedFleet(ctx, l.receiverLease.Dir(), l.scope, "127.0.0.1", "https://"+l.sensor.Listener.Addr().String(), rule)
	if err != nil {
		return errors.New("cannot bind the private indexed receiver")
	}
	if err = s.EnableTeam(ctx, l.pg, policy); err != nil {
		// Keep raw database errors and connection details out of reports.
		for _, category := range []error{team.ErrStore, team.ErrStale, team.ErrDenied, team.ErrInvalid, context.Canceled, context.DeadlineExceeded} {
			if errors.Is(err, category) {
				return fmt.Errorf("Team schema or binding failed: %w", category)
			}
		}
		return errors.New("Team schema or binding failed")
	}
	l.ca = receiver.CAPEM()
	l.sensor.Config.Handler, l.sensor.TLS = receiver.Handler(), receiver.TLSConfig()
	if p.networkSeconds() > 0 {
		l.observer = instrumentReceiver(l.sensor)
		grantContext := ingesttrace.WithRoleTiming(ctx, l.observer.startRole)
		l.ui.Config.BaseContext = func(net.Listener) context.Context { return grantContext }
	}
	l.sensor.StartTLS()
	l.ui.Config.Handler = policy.Wrap(s.Handler(l.ui.Listener.Addr().String(), http.NotFoundHandler()))
	l.ui.Start()
	// No proxy, redirects or configurable destinations.
	l.client = &http.Client{Transport: &http.Transport{MaxConnsPerHost: workers + l.streams + 1, MaxResponseHeaderBytes: 16 << 10, ResponseHeaderTimeout: 8 * time.Second, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return nil
}
func (l *lab) close() {
	if l.client != nil {
		l.client.CloseIdleConnections()
	}
	for _, s := range []*httptest.Server{l.ui, l.sensor} {
		if s != nil {
			s.Close()
		}
	}
	if l.store != nil {
		_ = l.store.DB.Close()
	}
	// httptest.Server.Close waits for all in-flight requests on both servers.
	if l.receiverLease != nil {
		_ = l.receiverLease.Close()
		l.receiverLease = nil
	}
}

type unexpectedStatus struct{ actual, expected int }

func (s *unexpectedStatus) Error() string {
	return fmt.Sprintf("local Team API returned HTTP %d, expected %d", s.actual, s.expected)
}

func (l *lab) request(ctx context.Context, actor, method, route string, data any, status int) (*http.Response, error) {
	body, err := json.Marshal(data)
	if err != nil {
		return nil, errors.New("request encoding failed")
	}
	if data == nil {
		body = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, l.ui.URL+"/api/v1/"+route, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid local request")
	}
	req.Header.Set("X-Workspace", l.scope)
	req.Header.Set("Origin", l.ui.URL)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.tokens[actor])
	resp, err := l.client.Do(req)
	if err != nil {
		return nil, errors.New("local Team API unavailable")
	}
	if resp.StatusCode != status {
		defer resp.Body.Close()
		if route == "fleet/grants" {
			return nil, fmt.Errorf("grant request returned HTTP %d, expected %d (%s)", resp.StatusCode, status, grantFailureCode(resp.Body))
		}
		return nil, &unexpectedStatus{resp.StatusCode, status}
	}
	return resp, nil
}
func (l *lab) api(ctx context.Context, actor, method, route string, data any, status int, target any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	response, err := l.request(ctx, actor, method, route, data, status)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || target != nil && json.Unmarshal(raw, target) != nil {
		return errors.New("invalid or oversized Team API response")
	}
	return nil
}

func (l *lab) enroll(ctx context.Context, i int) (fleet.Identity, error) {
	spec := fleet.Spec{Alias: fmt.Sprintf("load-%05d", i), OS: "linux", Arch: "arm64", Profile: "standard", Group: "synthetic", Tags: []string{"isolated"}}
	var grant struct {
		fleet.Grant
		Origin   string
		CA       string `json:"ca_pem"`
		Expected string `json:"expected_device_id"`
	}
	if err := l.api(ctx, "admin", "POST", "fleet/grants", spec, 200, &grant); err != nil {
		return fleet.Identity{}, fmt.Errorf("synthetic client %d: %w", i, err)
	}
	if grant.Origin != l.sensor.URL || grant.CA != l.ca {
		return fleet.Identity{}, errors.New("unexpected enrollment destination")
	}
	identity, err := fleet.Enroll(ctx, l.sensor.URL, l.ca, grant.Token)
	if err != nil {
		return fleet.Identity{}, fmt.Errorf("device %d failed TLS enrollment (%s)", i, enrollmentFailure(err))
	}
	if grant.Expected == "" || identity.Device.ID != grant.Expected {
		return fleet.Identity{}, fmt.Errorf("device %d does not match the issued invitation", i)
	}
	if identity.Device.Workspace != l.scope || identity.Device.Alias != spec.Alias || identity.Device.Profile != spec.Profile {
		return fleet.Identity{}, fmt.Errorf("device %d received a mismatched enrollment scope", i)
	}
	if i == 0 {
		if _, err := fleet.Enroll(ctx, l.sensor.URL, l.ca, grant.Token); !errors.Is(err, fleet.ErrDenied) {
			return fleet.Identity{}, errors.New("used grant rejection failed")
		}
	}
	return identity, nil
}

// Restrict reports to known outcomes. Never include arbitrary error strings,
// credentials or a receiver URL in an artifact.
func enrollmentFailure(err error) string {
	for _, entry := range []struct {
		err      error
		category string
	}{
		{context.DeadlineExceeded, "deadline"},
		{context.Canceled, "canceled"},
		{fleet.ErrDenied, "grant denied"},
		{fleet.ErrExpired, "expired"},
		{fleet.ErrInvalid, "invalid"},
		{fleet.ErrConflict, "conflict"},
		{fleet.ErrUnavailable, "unavailable"},
	} {
		if errors.Is(err, entry.err) {
			return entry.category
		}
	}
	return "unclassified"
}

// The server may be older than this workload. Unrecognized replies must
// never be copied into test evidence, even when they look like JSON.
func grantFailureCode(body io.Reader) string {
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	var detail struct {
		Code string `json:"code"`
	}
	if err == nil && len(raw) <= limit && json.Unmarshal(raw, &detail) == nil {
		switch detail.Code {
		case "alias_conflict", "grant_invalid", "registry_unavailable", "grant_audit_unavailable":
			return detail.Code
		}
	}
	return "unclassified"
}
