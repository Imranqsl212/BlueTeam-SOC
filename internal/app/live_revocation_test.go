package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

// revocationTeamDB is a deliberately small database/sql driver used to test
// the HTTP boundary without an external PostgreSQL process. It implements only
// the current Team Role query. Closing queued proves that the complete initial
// SQLite batch has passed its per-event grant checks before the client observes
// the first envelope.
type revocationTeamDB struct {
	role       string
	queueAt    int32
	checks     atomic.Int32
	begins     atomic.Int32
	revoked    atomic.Bool
	revokeAt   int32
	queued     chan struct{}
	queuedOnce sync.Once
}

func (db *revocationTeamDB) allowed() bool {
	check := db.checks.Add(1)
	if db.revokeAt > 0 && check >= db.revokeAt {
		db.revoked.Store(true)
	}
	if db.queueAt > 0 && check >= db.queueAt {
		db.queuedOnce.Do(func() { close(db.queued) })
	}
	return !db.revoked.Load()
}

type revocationConnector struct{ db *revocationTeamDB }

func (c revocationConnector) Connect(context.Context) (driver.Conn, error) {
	return &revocationConn{db: c.db}, nil
}
func (c revocationConnector) Driver() driver.Driver { return revocationDriver{} }

type revocationDriver struct{}

func (revocationDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use the bounded test connector")
}

type revocationConn struct{ db *revocationTeamDB }

func (c *revocationConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared statement")
}
func (c *revocationConn) Close() error { return nil }
func (c *revocationConn) Begin() (driver.Tx, error) {
	c.db.begins.Add(1)
	return revocationTx{}, nil
}
func (c *revocationConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c.Begin()
}
func (c *revocationConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "SELECT role FROM bluesoc_team.grants") || !strings.Contains(query, "FOR SHARE") || len(args) != 2 {
		return nil, errors.New("unexpected Team query")
	}
	if !c.db.allowed() {
		return &revocationRows{}, nil
	}
	return &revocationRows{role: c.db.role, available: true}, nil
}

func TestStandaloneRoleReadsRemainFresh(t *testing.T) {
	state := &revocationTeamDB{role: "viewer"}
	db := sql.OpenDB(revocationConnector{db: state})
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, revoked := range []bool{false, true, false} {
		state.revoked.Store(revoked)
		role, err := team.Role(t.Context(), db, "reader", "blue")
		if revoked && (role != "" || err != team.ErrDenied) || !revoked && (role != "viewer" || err != nil) {
			t.Fatalf("revoked=%t, role=%q, error=%v", revoked, role, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if role, err := team.Role(ctx, db, "reader", "blue"); role != "" || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled grant check disclosed a role")
	}
	if state.checks.Load() != 3 || state.begins.Load() != 0 || db.Stats().InUse != 0 {
		t.Fatalf("expected three independent locking statements, got %d checks and %d explicit transactions", state.checks.Load(), state.begins.Load())
	}
}

type revocationTx struct{}

func (revocationTx) Commit() error   { return nil }
func (revocationTx) Rollback() error { return nil }

type revocationRows struct {
	role      string
	available bool
	read      bool
}

func (r *revocationRows) Columns() []string { return []string{"role"} }
func (r *revocationRows) Close() error      { return nil }
func (r *revocationRows) Next(values []driver.Value) error {
	if r.read || !r.available {
		return io.EOF
	}
	r.read = true
	values[0] = r.role
	return nil
}

type revokeAfterFirstWriter struct {
	header http.Header
	status int
	ctx    context.Context
	db     *revocationTeamDB
	once   sync.Once
	mu     sync.Mutex
	body   bytes.Buffer
}

func (w *revokeAfterFirstWriter) Header() http.Header { return w.header }
func (w *revokeAfterFirstWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *revokeAfterFirstWriter) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("event: telemetry")) {
		w.once.Do(func() {
			select {
			case <-w.db.queued:
				w.db.revoked.Store(true)
			case <-w.ctx.Done():
			}
		})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(data)
}
func (w *revokeAfterFirstWriter) Flush() {}
func (w *revokeAfterFirstWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

func revocationPolicy(t *testing.T, token, role, workspace string) *access.Policy {
	t.Helper()
	digest := sha256.Sum256([]byte(token))
	data, err := json.Marshal([]map[string]any{{
		"id":           "live-reviewer",
		"role":         role,
		"token_sha256": fmt.Sprintf("%x", digest),
		"workspaces":   []string{workspace},
	}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "access.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestLiveHTTPRevocationDropsAlreadyQueuedWorkspaceEvents(t *testing.T) {
	store := snapshotFixture(t, filepath.Join(t.TempDir(), "live.db"))
	defer store.DB.Close()

	var demoEvents int
	if err := store.DB.QueryRow("SELECT count(*) FROM events WHERE w=?", Demo).Scan(&demoEvents); err != nil || demoEvents < 2 {
		t.Fatalf("expected a multi-event live fixture: %d %v", demoEvents, err)
	}
	var raw string
	if err := store.DB.QueryRow("SELECT data FROM events WHERE w=? ORDER BY rowid LIMIT 1", Demo).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var foreign model.Event
	if err := decode(raw, &foreign); err != nil {
		t.Fatal(err)
	}
	foreign.Workspace = "foreign-live-workspace"
	foreign.ID = "foreign-live-canary"
	if _, err := store.DB.Exec(`INSERT INTO spaces(w,source,a,b,summary)
		SELECT ?,source,a,b,summary FROM spaces WHERE w=?`, foreign.Workspace, Demo); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("INSERT INTO events(w,id,ts,hash,data) VALUES(?,?,?,?,?)", foreign.Workspace, foreign.ID, foreign.TS, foreign.Hash, encode(foreign)); err != nil {
		t.Fatal(err)
	}

	// Handler authorization, SubscribeLive initialization and its first poll
	// perform three grant checks before one check per queued event.
	teamState := &revocationTeamDB{
		role:    "viewer",
		queueAt: int32(3 + demoEvents),
		queued:  make(chan struct{}),
	}
	teamDB := sql.OpenDB(revocationConnector{db: teamState})
	defer teamDB.Close()
	store.teamDB = teamDB

	token := strings.Repeat("a", 64)
	policy := revocationPolicy(t, token, "viewer", Demo)
	inner := store.Handler("blue.test", http.NotFoundHandler())
	var credentialForwarded atomic.Bool
	guarded := policy.Wrap(http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" || strings.Contains(request.URL.RequestURI(), token) {
			credentialForwarded.Store(true)
		}
		inner.ServeHTTP(out, request)
	}))

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "http://blue.test/api/v1/live", nil).WithContext(ctx)
	request.Header.Set("X-Workspace", Demo)
	request.Header.Set("Authorization", "Bearer "+token)
	if strings.Contains(request.URL.RequestURI(), token) {
		t.Fatal("credential entered the request target")
	}
	w := &revokeAfterFirstWriter{header: make(http.Header), ctx: ctx, db: teamState}
	done := make(chan struct{})
	go func() {
		guarded.ServeHTTP(w, request)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("live handler did not terminate after its Team grant was revoked")
	}

	if credentialForwarded.Load() {
		t.Fatal("access middleware forwarded a bearer token or placed it in the request target")
	}
	if w.status != http.StatusOK || !strings.HasPrefix(w.header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected live response: %d %q", w.status, w.header.Get("Content-Type"))
	}
	body := w.String()
	if strings.Contains(body, foreign.ID) || strings.Contains(body, foreign.Workspace) {
		t.Fatal("a foreign-workspace event entered the authorized stream")
	}
	if !strings.Contains(body, "event: access-revoked") {
		t.Fatalf("stream did not expose an actionable revocation state: %q", body)
	}
	if delivered := strings.Count(body, "event: telemetry"); delivered != 1 {
		t.Fatalf("revocation disclosed %d telemetry envelopes; queued content must be dropped after the first authorized envelope", delivered)
	}
}
