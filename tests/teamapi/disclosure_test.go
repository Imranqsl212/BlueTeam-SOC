package teamapi_test

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"github.com/mattn/go-sqlite3"
)

// This hook runs after SQLite has built a result and written the operation
// audit row. A genuinely separate PostgreSQL session commits the revocation
// before the HTTP handler can disclose its buffered response.
func revokeOnAudit(t *testing.T, db, other *sql.DB, actor string) func() {
	t.Helper()
	var fired atomic.Bool
	var applied atomic.Bool
	install := func(hook func(int, string, string, int64)) {
		c, err := db.Conn(t.Context())
		check(t, err)
		defer c.Close()
		check(t, c.Raw(func(driver any) error {
			driver.(*sqlite3.SQLiteConn).RegisterUpdateHook(hook)
			return nil
		}))
	}
	install(func(op int, schema, table string, row int64) {
		if op != sqlite3.SQLITE_INSERT || schema != "main" || table != "audit" || !fired.CompareAndSwap(false, true) {
			return
		}
		result, err := other.ExecContext(t.Context(), "DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor=$2", demo, actor)
		if err == nil {
			n, err := result.RowsAffected()
			applied.Store(err == nil && n == 1)
		}
	})
	return func() {
		install(nil)
		if !fired.Load() || !applied.Load() {
			t.Fatal("test did not commit a grant removal during the operation")
		}
	}
}

func TestTeamDisclosureAfterRevocation(t *testing.T) {
	for _, action := range []string{"search", "handoff", "bundle export", "analyst report"} {
		t.Run(action, func(t *testing.T) {
			pg, other := pools(t)
			s := node(t, filepath.Join(t.TempDir(), "view.db"), seed(t))
			p := policy(t, "")
			check(t, s.EnableTeam(t.Context(), pg, p))
			a := api{p.Wrap(s.Handler("127.0.0.1", nil))}
			c := a.state(t, "editor").Cases[0]
			actor, method, path, body := "reader", "GET", "events?kind=process_start", object(nil)
			switch action {
			case "handoff":
				actor, path = "admin", "cases/"+c.ID+"/handoff"
			case "bundle export":
				testRule := seed(t).B
				var preview app.Preview
				check(t, json.Unmarshal(a.call(t, "editor", demo, "POST", "preview", object{"case_id": c.ID, "rule": testRule}, 200), &preview))
				var saved app.Test
				check(t, json.Unmarshal(a.call(t, "editor", demo, "POST", "tests", object{"case_id": c.ID, "rule": testRule, "snapshot": preview.Candidate.Snapshot, "positive": []string{"e06"}, "negative": []string{"e03", "e04"}}, 200), &saved))
				actor, method, path, body = "admin", "POST", "bundles/preview", object{"id": saved.ID}
			case "analyst report":
				actor, method, path, body = "editor", "POST", "analyst/run", object{"case": c.ID, "question": "Why is the export in this case?"}
			}
			a.call(t, actor, demo, method, path, body, 200)
			finish := revokeOnAudit(t, s.DB, other, actor)
			defer finish()
			a.call(t, actor, demo, method, path, body, 403)
			a.call(t, actor, demo, "GET", "session", nil, 403)
		})
	}
}

func TestTeamSSEMembershipEndsOpenRequest(t *testing.T) {
	for _, expire := range []bool{false, true} {
		name := "revoke"
		if expire {
			name = "expire"
		}
		t.Run(name, func(t *testing.T) {
			pg, other := pools(t)
			s := node(t, filepath.Join(t.TempDir(), "view.db"), seed(t))
			account := object{"id": "reader", "role": "viewer", "token_sha256": digest(digest("reader")), "workspaces": []string{demo}}
			if expire {
				account["expires_at"] = time.Now().Add(1800 * time.Millisecond).UTC().Format(time.RFC3339Nano)
			}
			bytes, err := json.Marshal([]object{account})
			check(t, err)
			file := filepath.Join(t.TempDir(), "policy.json")
			check(t, os.WriteFile(file, bytes, 0600))
			p, err := access.Load(file)
			check(t, err)
			check(t, s.EnableTeam(t.Context(), pg, p))
			srv := httptest.NewUnstartedServer(nil)
			defer srv.Close()
			srv.Config.Handler = p.Wrap(s.Handler(srv.Listener.Addr().String(), http.NotFoundHandler()))
			srv.Start()
			ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
			defer stop()
			request := func(path string) *http.Response {
				r, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/"+path, nil)
				check(t, err)
				r.Header.Set("X-Workspace", demo)
				r.Header.Set("Authorization", "Bearer "+digest("reader"))
				res, err := srv.Client().Do(r)
				check(t, err)
				return res
			}
			res := request("live")
			defer res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal("stream did not start")
			}
			reader := bufio.NewReader(res.Body)
			count := 0
			for count < 8 {
				line, err := reader.ReadString('\n')
				check(t, err)
				if strings.HasPrefix(line, "data: ") {
					var frame app.LiveEvent
					check(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame))
					if frame.Event.Workspace != demo || frame.Event.ID == "" {
						t.Fatal("unexpected event")
					}
					count++
				}
			}
			if !expire {
				changeGrant(t, other, "DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor='reader'", demo)
			}
			rest, err := io.ReadAll(io.LimitReader(reader, 2048))
			if err != nil && !errors.Is(err, io.EOF) || ctx.Err() != nil || strings.Contains(string(rest), "telemetry") {
				t.Fatal("stream failed to close or disclosed later events")
			}
			if !expire && !strings.Contains(string(rest), "access-revoked") {
				t.Fatal("revoked stream omitted denial")
			}
			response := request("session")
			defer response.Body.Close()
			if expire && response.StatusCode != 401 || !expire && response.StatusCode != 403 {
				t.Fatal("old identity remained available", response.StatusCode)
			}
		})
	}
}

func TestCredentialExpiryWhileReadingEvidence(t *testing.T) {
	for _, profile := range []string{"lite", "team"} {
		t.Run(profile, func(t *testing.T) {
			s := node(t, filepath.Join(t.TempDir(), "view.db"), seed(t))
			var pg *sql.DB
			if profile == "team" {
				pg, _ = pools(t)
			}
			account := object{"id": "editor", "role": "analyst", "token_sha256": digest(digest("editor")), "workspaces": []string{demo},
				"expires_at": time.Now().Add(1500 * time.Millisecond).UTC().Format(time.RFC3339Nano)}
			body, err := json.Marshal([]object{account})
			check(t, err)
			file := filepath.Join(t.TempDir(), "policy.json")
			check(t, os.WriteFile(file, body, 0600))
			p, err := access.Load(file)
			check(t, err)
			if pg != nil {
				check(t, s.EnableTeam(t.Context(), pg, p))
			}
			a := api{p.Wrap(s.Handler("127.0.0.1", nil))}
			a.call(t, "editor", demo, "GET", "events/detail?id=e06", nil, 200)
			// Keep the single SQLite connection busy until the genuine read is
			// cancelled. No handler callback can simulate the expiry here.
			held, err := s.DB.Conn(t.Context())
			check(t, err)
			defer held.Close()
			before := s.DB.Stats().WaitCount
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			r := httptest.NewRequestWithContext(ctx, "GET", "http://127.0.0.1/api/v1/events/detail?id=e06", nil)
			r.Header.Set("X-Workspace", demo)
			r.Header.Set("Authorization", "Bearer "+digest("editor"))
			rec := httptest.NewRecorder()
			a.handler.ServeHTTP(rec, r)
			if s.DB.Stats().WaitCount <= before || ctx.Err() != nil || rec.Code != 408 ||
				strings.Contains(rec.Body.String(), "e06") || strings.Contains(rec.Body.String(), "LedgerExport") {
				t.Fatal("did not cancel the pending query before disclosure", rec.Code)
			}
			check(t, held.Close())
			a.call(t, "editor", demo, "GET", "events/detail?id=e06", nil, 401)
		})
	}
}
