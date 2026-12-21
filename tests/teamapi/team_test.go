// Package teamapi_test exercises the public HTTP boundary with synthetic
// evidence, disposable SQLite files and a fresh PostgreSQL test database.
package teamapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
	_ "github.com/lib/pq"
)

const (
	demo = app.Demo
	tag  = "qwen2.5-coder:1.5b"
)

type object = map[string]any

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The maintenance connection creates a random database and drops that exact
// database after closing both private pools. No service is stopped or reset.
func pools(t *testing.T) (*sql.DB, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("BLUESOC_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set BLUESOC_TEST_POSTGRES for an isolated PostgreSQL test cluster")
	}
	if !regexp.MustCompile(`^host=/[A-Za-z0-9_./-]+ port=[0-9]{1,5} user=[A-Za-z0-9_-]+ dbname=postgres sslmode=disable$`).MatchString(dsn) {
		t.Fatal("expected a disposable PostgreSQL Unix socket as in docs/team-store.md")
	}
	open := func(input string) *sql.DB {
		db, err := sql.Open("postgres", input+" connect_timeout=3 statement_timeout=5000")
		if err != nil {
			t.Fatal("failed to open local PostgreSQL test pool")
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	control := open(dsn)
	name := "bluesoc_teamapi_test_" + strings.ToLower(rand.Text())
	if _, err := control.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal("failed to create isolated test database")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := control.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Error("could not clean up database", name)
		}
	})
	private := strings.Replace(dsn, " dbname=postgres ", " dbname="+name+" ", 1)
	a, b := open(private), open(private)
	for _, db := range []*sql.DB{a, b} {
		var actual string
		if err := db.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&actual); err != nil || actual != name {
			t.Fatal("unexpected test database")
		}
	}
	return a, b
}

func seed(t *testing.T) app.Seed {
	t.Helper()
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "third-export", name))
		check(t, err)
		return string(data)
	}
	return app.Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}
}

func node(t *testing.T, path string, data app.Seed) *app.Store {
	t.Helper()
	s, err := app.Open(path, data, false)
	check(t, err)
	t.Cleanup(func() { s.DB.Close() })
	check(t, s.Bootstrap(t.Context()))
	return s
}

func digest(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])
}

func policy(t *testing.T, other string) *access.Policy {
	t.Helper()
	var accounts []object
	for _, id := range []string{"editor", "reader", "admin", "reviewer", "revoked"} {
		spaces := []string{demo}
		if other != "" && (id == "admin" || id == "editor" || id == "reviewer") {
			spaces = append(spaces, other)
		}
		role := map[string]string{"editor": "analyst", "reader": "viewer", "admin": "admin", "reviewer": "approver", "revoked": "analyst"}[id]
		accounts = append(accounts, object{"id": id, "role": role, "token_sha256": digest(digest(id)), "workspaces": spaces})
	}
	data, err := json.Marshal(accounts)
	check(t, err)
	file := filepath.Join(t.TempDir(), "private.json")
	check(t, os.WriteFile(file, data, 0600))
	p, err := access.Load(file)
	check(t, err)
	return p
}

type api struct{ handler http.Handler }

func (a api) call(t *testing.T, id, w, method, path string, body any, status int, match ...string) []byte {
	t.Helper()
	raw, err := json.Marshal(body)
	check(t, err)
	url := "http://127.0.0.1/api/v1/" + path
	if path == "/health" {
		url = "http://127.0.0.1/health"
	}
	r := httptest.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(raw))
	r.Header.Set("X-Workspace", w)
	r.Header.Set("Origin", "http://127.0.0.1")
	r.Header.Set("Content-Type", "application/json")
	if len(match) > 0 {
		r.Header.Set("If-Match", match[0])
	}
	if id != "" {
		r.Header.Set("Authorization", "Bearer "+digest(id))
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, r)
	if rec.Code != status {
		t.Fatalf("%s %s as %s returned %d, expected %d", method, path, id, rec.Code, status)
	}
	if status != 200 {
		var reply object
		if json.Unmarshal(rec.Body.Bytes(), &reply) != nil || len(reply) != 1 || reply["error"] == nil {
			t.Fatal("error response included unexpected data")
		}
		for _, s := range []string{"lite-only", "team-only", "sql:", "pq:", "bluesoc_team", "127.0.0.1", "PRIVATE_", digest(id)} {
			if strings.Contains(rec.Body.String(), s) {
				t.Fatal("private details in HTTP error")
			}
		}
	}
	return rec.Body.Bytes()
}

type state struct {
	Profile, Actor, Role string
	Model                string   `json:"local_model"`
	Spaces               []string `json:"workspaces"`
	Cases                []model.Case
}

func (a api) state(t *testing.T, id string) state {
	t.Helper()
	var reply state
	check(t, json.Unmarshal(a.call(t, id, demo, "GET", "state", nil, 200), &reply))
	if len(reply.Cases) != 1 {
		t.Fatal("expected one demo incident")
	}
	return reply
}

func changeGrant(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	res, err := db.ExecContext(t.Context(), query, args...)
	check(t, err)
	n, err := res.RowsAffected()
	check(t, err)
	if n != 1 {
		t.Fatal("expected one test grant change")
	}
}

func TestTeamHTTP(t *testing.T) {
	primary, secondary := pools(t)
	data := seed(t)
	root := t.TempDir()
	path := filepath.Join(root, "snapshot.db")
	first := node(t, path, data)

	// A pre-existing Lite decision belongs only to that profile. Promote a
	// revision to test a second workspace and parent visibility.
	lite := api{first.Handler("127.0.0.1", nil)}
	instance := lite.state(t, "").Cases[0]
	route := "cases/" + instance.ID
	lite.call(t, "", demo, "PATCH", route, object{"version": 1, "note": "lite-only", "owner": "private", "disposition": "closed"}, 200)
	var preview struct{ Snapshot, Digest string }
	check(t, json.Unmarshal(lite.call(t, "", demo, "POST", "revisions", object{"rule": data.B}, 200), &preview))
	var promoted struct{ Workspace string }
	check(t, json.Unmarshal(lite.call(t, "", demo, "POST", "revisions", object{
		"rule": data.B, "activate": true, "snapshot": preview.Snapshot,
	}, 200, preview.Digest), &promoted))
	other := promoted.Workspace
	if !strings.HasPrefix(other, "local-") {
		t.Fatal("missing second workspace")
	}
	p := policy(t, other)
	check(t, first.EnableTeam(t.Context(), primary, p))
	teamA := api{p.Wrap(first.Handler("127.0.0.1", nil))}
	second := node(t, filepath.Join(root, "replica.db"), data)
	p2 := policy(t, "")
	check(t, second.EnableTeam(t.Context(), secondary, p2))
	teamB := api{p2.Wrap(second.Handler("127.0.0.1", nil))}

	t.Run("policy and database intersection", func(t *testing.T) {
		teamA.call(t, "", demo, "GET", "state", nil, 401)
		teamA.call(t, "unknown", demo, "GET", "state", nil, 401)
		lite.call(t, "", demo, "GET", "state", nil, 403) // Team handler without local middleware.
		teamA.call(t, "reader", demo, "PATCH", route, object{"version": 1, "owner": "test"}, 403)
		teamA.call(t, "reviewer", demo, "PATCH", route, object{"version": 1, "owner": "test"}, 403)
		teamA.call(t, "admin", other, "POST", "imports", object{"append": true, "data": data.Data, "source": "second"}, 403)
		// A PostgreSQL grant cannot expand the local policy.
		changeGrant(t, secondary, "INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES('reader',$1,'viewer')", other)
		teamA.call(t, "reader", other, "GET", "events", nil, 403)
		if got := teamA.state(t, "reader"); !slices.Equal(got.Spaces, []string{demo}) {
			t.Fatal(got.Spaces)
		}
		// A local policy cannot override a revoked grant or a different role.
		changeGrant(t, secondary, "UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='editor' AND workspace=$1", other)
		teamA.call(t, "editor", other, "GET", "state", nil, 403)
		if got := teamA.state(t, "editor"); !slices.Equal(got.Spaces, []string{demo}) {
			t.Error("workspace list included an inaccessible role-mismatched workspace")
		}
		changeGrant(t, secondary, "DELETE FROM bluesoc_team.grants WHERE actor='editor' AND workspace=$1", other)
		teamA.call(t, "editor", other, "GET", "state", nil, 403)
		if got := teamA.state(t, "editor"); !slices.Equal(got.Spaces, []string{demo}) {
			t.Fatal(got.Spaces)
		}
		parent := func() string {
			var health struct{ Parent string }
			check(t, json.Unmarshal(teamA.call(t, "reviewer", other, "GET", "health", nil, 200), &health))
			return health.Parent
		}
		if parent() != demo {
			t.Fatal("authorized parent missing")
		}
		changeGrant(t, secondary, "UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='reviewer' AND workspace=$1", demo)
		teamA.call(t, "reviewer", demo, "GET", "events", nil, 403)
		if parent() != "" {
			t.Error("health included a parent after a role mismatch")
		}
		if got := teamA.state(t, "admin"); got.Profile != "team" || got.Actor != "admin" || got.Role != "admin" || !slices.Contains(got.Spaces, other) {
			t.Fatal("incorrect effective scope")
		}
		teamA.call(t, "admin", other, "GET", route+"/history", nil, 404)
	})

	t.Run("independent case decisions", func(t *testing.T) {
		initial := teamA.state(t, "editor").Cases[0]
		if initial.Version != 1 || initial.Owner != "" || initial.Disposition != "open" || len(initial.Notes) != 0 {
			t.Fatal("inherited Lite decision")
		}
		var shared model.Case
		check(t, json.Unmarshal(teamA.call(t, "editor", demo, "PATCH", route, object{"version": 1, "note": "team-only", "owner": "review", "disposition": "investigating"}, 200), &shared))
		if shared.Version != 2 || shared.Owner != "review" || !slices.Equal(shared.Notes, []string{"team-only"}) {
			t.Fatal("decision was not saved")
		}
		seen := teamB.state(t, "reader").Cases[0]
		if seen.Version != 2 || !slices.Equal(seen.Notes, shared.Notes) || seen.Disposition != "investigating" {
			t.Fatal("replica missed the decision")
		}
		teamB.call(t, "editor", demo, "PATCH", route, object{"version": 1, "note": "stale update"}, 409)
		var history []team.Change
		check(t, json.Unmarshal(teamB.call(t, "reader", demo, "GET", route+"/history", nil, 200), &history))
		if len(history) != 1 || history[0].Actor != "editor" || history[0].Version != 2 || history[0].Role != "analyst" || history[0].Note == nil || *history[0].Note != "team-only" {
			t.Fatal("unexpected shared history")
		}
		handoff := teamA.call(t, "admin", demo, "GET", route+"/handoff", nil, 200)
		if bytes.Contains(handoff, []byte("lite-only")) || !bytes.Contains(handoff, []byte("team-only")) {
			t.Fatal("incorrect Team handoff")
		}
		// Reopen the same SQLite file with an independent Lite handler.
		reopened := api{node(t, path, data).Handler("127.0.0.1", nil)}
		got := reopened.state(t, "")
		if got.Profile != "lite" || got.Cases[0].Owner != "private" || !slices.Equal(got.Cases[0].Notes, []string{"lite-only"}) {
			t.Fatal("Team altered local decision")
		}
		handoff = reopened.call(t, "", demo, "GET", route+"/handoff", nil, 200)
		if !bytes.Contains(handoff, []byte("lite-only")) || bytes.Contains(handoff, []byte("team-only")) {
			t.Fatal("incorrect Lite handoff")
		}
	})

	t.Run("changed evidence cannot join", func(t *testing.T) {
		different := data
		different.Data = strings.Replace(data.Data, "reports.example.invalid", "other.example.invalid", 1)
		third := node(t, filepath.Join(root, "changed.db"), different)
		if !errors.Is(third.EnableTeam(t.Context(), secondary, p2), team.ErrStale) {
			t.Fatal("accepted different evidence")
		}
	})

	t.Run("revoke during model request", func(t *testing.T) {
		revokeDuringSelection(t, teamA, first, secondary, other)
	})

	t.Run("manual review follows shared version", func(t *testing.T) {
		// The replica has never been edited in Lite. Its SQLite version stays
		// at one while shared revisions advance on the first node.
		edit := func(version int) {
			teamA.call(t, "editor", demo, "PATCH", route, object{"version": version, "note": "shared edit"}, 200)
		}
		type batch struct {
			Last struct {
				Stale, Processed int
				Results          []struct {
					CaseID  string `json:"case_id"`
					Version int
				}
			}
		}
		version := teamA.state(t, "editor").Cases[0].Version
		edit(version)
		var review batch
		check(t, json.Unmarshal(teamB.call(t, "admin", demo, "POST", "automation", object{"mode": "investigate", "review": true}, 200), &review))
		b := review.Last
		if b.Processed != 1 || b.Stale != 0 || len(b.Results) != 1 || b.Results[0].CaseID != instance.ID || b.Results[0].Version != version+1 {
			t.Errorf("expected review of Team revision %d, got %+v", version+1, b)
		}
		edit(version + 1)
		var read batch
		check(t, json.Unmarshal(teamB.call(t, "admin", demo, "GET", "automation", nil, 200), &read))
		if read.Last.Stale != 1 || len(read.Last.Results) != 0 {
			t.Errorf("outdated review escaped revalidation: %+v", read.Last)
		}
	})

	t.Run("database unavailable", func(t *testing.T) {
		before := teamB.state(t, "reader").Cases[0]
		check(t, primary.Close())
		teamA.call(t, "", demo, "GET", "/health", nil, 503)
		teamA.call(t, "editor", demo, "GET", "state", nil, 503)
		teamA.call(t, "admin", demo, "GET", "events", nil, 503)
		teamA.call(t, "editor", demo, "PATCH", route, object{"version": before.Version, "note": "fallback"}, 503)
		teamA.call(t, "editor", demo, "GET", route+"/history", nil, 503)
		if got := teamB.state(t, "reader").Cases[0]; got.Version != before.Version || !slices.Equal(got.Notes, before.Notes) {
			t.Fatal("failed write changed shared state")
		}
		reopened := api{node(t, path, data).Handler("127.0.0.1", nil)}
		if got := reopened.state(t, ""); !slices.Equal(got.Cases[0].Notes, []string{"lite-only"}) {
			t.Fatal("failed write fell back to Lite")
		}
	})
}

func revokeDuringSelection(t *testing.T, a api, s *app.Store, other *sql.DB, otherSpace string) {
	t.Helper()
	var count atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2049))
		if err != nil || len(raw) > 2048 || r.Method != "POST" || r.URL.Path != "/api/generate" || r.Header.Get("Authorization") != "" || !bytes.Contains(raw, []byte("Question: gap")) {
			t.Error("unexpected model request")
			w.WriteHeader(400)
			return
		}
		for _, private := range []string{"team-only", "lite-only", demo, "e06", digest("revoked"), "private", "LedgerExport"} {
			if bytes.Contains(raw, []byte(private)) {
				t.Error("private input reached selector")
			}
		}
		if n == 2 {
			// A second DB session revokes access after generation is requested,
			// before the same well-formed response is sent back to the app.
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			res, err := other.ExecContext(ctx, "DELETE FROM bluesoc_team.grants WHERE actor='revoked' AND workspace=$1", demo)
			if err != nil {
				t.Error("revocation blocked during selection")
				w.WriteHeader(500)
				return
			}
			if rows, err := res.RowsAffected(); err != nil || rows != 1 {
				t.Error("missing revocation target")
				w.WriteHeader(500)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(object{"model": tag, "done": true, "done_reason": "stop", "response": `{"index":2}`, "prompt_eval_count": 83, "eval_count": 10})
	}))
	defer service.Close()
	check(t, s.EnableInference(t.Context(), service.URL, tag, demo))
	initial := a.state(t, "revoked")
	if initial.Model != tag || a.state(t, "reader").Model != "" {
		t.Fatal("incorrect model visibility")
	}
	c := initial.Cases[0]
	var brief struct{ Snapshot string }
	check(t, json.Unmarshal(a.call(t, "revoked", demo, "POST", "assist", object{"op": "inspect", "case_id": c.ID, "version": c.Version}, 200), &brief))
	q := object{"case_id": c.ID, "version": c.Version, "snapshot": brief.Snapshot, "question": "gap"}
	a.call(t, "admin", otherSpace, "POST", "questions/model", q, 403)
	a.call(t, "reader", demo, "POST", "questions/model", q, 403)
	if count.Load() != 0 {
		t.Fatal("denied request reached model")
	}
	ok := a.call(t, "revoked", demo, "POST", "questions/model", q, 200)
	if !bytes.Contains(ok, []byte(`"provider":"ollama-local"`)) || !bytes.Contains(ok, []byte(`"e06"`)) {
		t.Fatal("positive control failed")
	}
	a.call(t, "revoked", demo, "POST", "questions/model", q, 403)
	a.call(t, "revoked", demo, "GET", "state", nil, 403)
	a.call(t, "revoked", demo, "POST", "questions/model", q, 403)
	if count.Load() != 2 {
		t.Fatal("unexpected inference calls", count.Load())
	}
	var verified, rejected int
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*) FILTER(WHERE action LIKE 'model.verified %'),
	count(*) FILTER(WHERE action LIKE 'model.rejected %') FROM audit WHERE actor='revoked' AND w=?`, demo).Scan(&verified, &rejected))
	if verified != 1 || rejected != 1 {
		t.Fatal("unexpected model audit counts", verified, rejected)
	}
}
