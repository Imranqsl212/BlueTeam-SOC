package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"bluesoc/internal/ruleimpact"
	"github.com/mattn/go-sqlite3"
)

type impactReadTrace struct {
	rows      int
	midCommit bool
}

// SQLite can prepare a statement more than once. Count rows at execution
// instead. The fixture stores only non-null UTF-8 JSON, so len(text) gives
// the same octet_length on this private connection. In Lite the prior page
// has already been consumed when the next starts.
func atImpactMidpoint(t *testing.T, s *Store, midpoint func()) *impactReadTrace {
	t.Helper()
	conn, err := s.DB.Conn(t.Context())
	projectionCheck(t, err)
	defer conn.Close()
	trace := &impactReadTrace{}
	projectionCheck(t, conn.Raw(func(driver any) error {
		db := driver.(*sqlite3.SQLiteConn)
		db.RegisterCommitHook(func() int {
			if trace.rows == 11*impactPageRows {
				trace.midCommit = true
			}
			return 0
		})
		return db.RegisterFunc("octet_length", func(text string) int {
			trace.rows++
			if trace.rows == 10*impactPageRows+1 {
				midpoint()
			}
			return len(text)
		}, false)
	}))
	return trace
}

func TestImpactClientCancellationAndConcurrentAppend(t *testing.T) {
	s := automationStore(t)
	const total = 20*impactPageRows - 1
	const row = `{"id":"row-%s","ts":"2026-03-10T10:00:00Z","kind":"process_start","Image":"Desk.exe"}` + "\n"
	var lines strings.Builder
	for i := 0; i < total-8; i++ {
		fmt.Fprintf(&lines, row, fmt.Sprintf("%05d", i))
	}
	automationImport(t, s, Demo, lines.String())
	in, _ := impactDemo(t, s)
	in.Scope = "history"
	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	// Cancel the client only. Wait until the server observes the disconnect
	// before letting the next SQLite call finish. Capture the handler's code
	// separately since a disconnected client cannot receive a response.
	client, cancel := context.WithCancel(ctx)
	defer cancel()
	disconnected := make(chan struct{})
	done := make(chan int, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		context.AfterFunc(r.Context(), func() { close(disconnected) })
		result := httptest.NewRecorder()
		s.Handler(r.Host, nil).ServeHTTP(result, r)
		done <- result.Code
		w.WriteHeader(result.Code)
	}))
	defer server.Close()
	canceled := atImpactMidpoint(t, s, func() {
		cancel()
		<-disconnected
	})
	req, err := http.NewRequestWithContext(client, http.MethodPost, server.URL+"/api/v1/rule-impact", strings.NewReader(encode(in)))
	projectionCheck(t, err)
	req.Header.Set("X-Workspace", Demo)
	req.Header.Set("Origin", server.URL)
	req.Header.Set("Content-Type", "application/json")
	response, err := server.Client().Do(req)
	if response != nil {
		response.Body.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("client did not interrupt a running analysis", err)
	}
	if code := <-done; code != http.StatusRequestTimeout || canceled.rows <= 10*impactPageRows || canceled.rows > 11*impactPageRows || canceled.midCommit {
		t.Fatalf("handler returned %d after reading %d records", code, canceled.rows)
	}
	var partial bool
	projectionCheck(t, s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM history WHERE w=?1 AND case_id LIKE '@impact%')
		OR EXISTS(SELECT 1 FROM audit WHERE w=?1 AND action LIKE 'rule-impact/check/%')`, Demo).Scan(&partial))
	if partial {
		t.Fatal("canceled comparison published history or audit")
	}
	retry := runImpact(t, s, Demo, in)
	if retry.Status != ruleimpact.Pass || retry.Report.Total != total || retry.HighWater != total || retry.Token == "" {
		t.Fatal("retry failed to evaluate the full initial set")
	}

	// Queue a real import behind page 11. Once that page releases SQLite,
	// the sole waiter commits before page 12 can use the connection. The
	// inserted key sorts inside the unread suffix at the same timestamp.
	ready := make(chan struct{})
	concurrent := atImpactMidpoint(t, s, func() {
		wait := s.DB.Stats().WaitCount
		close(ready)
		for s.DB.Stats().WaitCount == wait && ctx.Err() == nil {
			runtime.Gosched()
		}
	})
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		out <- inferenceRequest(ctx, s.Handler("127.0.0.1", nil), Demo, http.MethodPost, "rule-impact", "", in)
	}()
	select {
	case <-ready:
		automationImport(t, s, Demo, fmt.Sprintf(row, "05000-late"))
	case <-out:
		t.Fatal("comparison did not reach its midpoint")
	}
	var during impactCheck
	if rec := <-out; rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &during) != nil {
		t.Fatal("concurrent comparison failed", rec.Code)
	}
	if !concurrent.midCommit || concurrent.rows != total {
		t.Fatalf("expected a commit between pages 11 and 12 and a complete scan, got %v and %d records", concurrent.midCommit, concurrent.rows)
	}
	want := retry.Report
	want.Status, want.Limitations = ruleimpact.InsufficientData, []string{"scope_changed"}
	if during.Status != ruleimpact.InsufficientData || during.Action != "inspect" || during.Token != "" ||
		during.HighWater != total || !reflect.DeepEqual(during.Report, want) {
		t.Fatal("concurrent append changed the frozen prefix or escaped the coverage check")
	}
	fresh := runImpact(t, s, Demo, in)
	if fresh.Status != ruleimpact.Pass || fresh.Report.Total != total+1 || fresh.HighWater != total+1 ||
		fresh.Token == "" || fresh.Report.Snapshot == retry.Report.Snapshot {
		t.Fatal("fresh comparison did not include the committed arrival")
	}
}
