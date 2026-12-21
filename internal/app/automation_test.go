package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/ingest"
)

func automationStore(t *testing.T) *Store {
	t.Helper()
	read := func(name string) string {
		data, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	s, err := Open(filepath.Join(t.TempDir(), "modes.db"), Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func modeRequest(t *testing.T, s *Store, w, body string, ok bool) automationState {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, "http://127.0.0.1/api/v1/automation", strings.NewReader(body))
	r.Header.Set("X-Workspace", w)
	r.Header.Set("Origin", "http://127.0.0.1")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler("127.0.0.1", nil).ServeHTTP(rec, r)
	var state automationState
	if (rec.Code == 200) != ok || (!ok && rec.Code >= 500) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if ok && (json.Unmarshal(rec.Body.Bytes(), &state) != nil || strings.Contains(rec.Body.String(), "snapshots")) {
		t.Fatal(rec.Body.String())
	}
	return state
}

func automationImport(t *testing.T, s *Store, w, data string) {
	t.Helper()
	settings := ingest.Settings{Workspace: w, Source: "demo-win-01", Host: "LAB-01", User: "demo-analyst", Product: "windows"}
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		sum, err := load(tx, settings, strings.NewReader(data), s.Seed.A, s.Seed.B)
		if err == nil && (sum.Invalid != 0 || sum.Conflicts != 0) {
			return fmt.Errorf("invalid test data %v", sum)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAutomationOptIn(t *testing.T) {
	s := automationStore(t)
	request := func(body string) automationState { return modeRequest(t, s, Demo, body, true) }
	if got := request(""); got.Mode != "copilot" || got.Last != nil {
		t.Fatal(got)
	}
	for _, bad := range []string{
		`{}`, `{"mode":"investigate","approve":true}`, `{"mode":"external"}`, `{"mode":"copilot","review":true}`,
		`{"mode":"copilot","mode":"investigate"}`, `{"Mode":"investigate"}`, `{"mode":"investigate","review":null}`,
		`{"mode":"supervised"}{}`, `{"mode":"supervised"}` + strings.Repeat(" ", 1100),
	} {
		modeRequest(t, s, Demo, bad, false)
	}
	if got := request(""); got.Mode != "copilot" || got.Last != nil {
		t.Fatal(got)
	}
	var before, after string
	if err := s.DB.QueryRow("SELECT data FROM incidents WHERE w=?", Demo).Scan(&before); err != nil {
		t.Fatal(err)
	}
	first := request(`{"mode":"investigate","review":true}`)
	if first.Mode != "investigate" || first.Last == nil || first.Last.Changed != 1 || first.Last.Processed != 1 || len(first.Last.Results) != 1 {
		t.Fatal(encode(first))
	}
	result := first.Last.Results[0]
	if !slices.Equal(result.Evidence, []string{"e05", "e06", "e07", "e08"}) || result.Draft != nil || !strings.Contains(result.Uncertainty, "unconfirmed") || result.Next == "" {
		t.Fatal(result)
	}
	if encode(request("")) != encode(first) {
		t.Fatal("read changed persisted batch")
	}
	if got := request(`{"mode":"supervised"}`); got.Last != nil {
		t.Fatal("mode switch kept batch")
	}
	next := request(`{"mode":"supervised","review":true}`)
	d := next.Last.Results[0].Draft
	if d == nil || d.Condition != "linked" || d.Action != "network_review" || !slices.Equal(d.Plan, []playNode{"trigger", "condition:linked", "enrichment:focus", "draft:network_review", "approval", "simulation"}) {
		t.Fatal(d)
	}
	if err := s.DB.QueryRow("SELECT data FROM incidents WHERE w=?", Demo).Scan(&after); err != nil || before != after {
		t.Fatal("review altered case", err)
	}
	var n int
	if err := s.DB.QueryRow("SELECT count(*) FROM assistance").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected simulation", err)
	}
	automationImport(t, s, "local-isolated", s.Seed.Data)
	if got := modeRequest(t, s, "local-isolated", "", true); got.Mode != "copilot" || got.Last != nil {
		t.Fatal(got)
	}
	if got := request(`{"mode":"copilot"}`); got.Mode != "copilot" || got.Last != nil {
		t.Fatal(got)
	}
	automationImport(t, s, Demo, `{"id":"late","kind":"login","ts":"2026-03-10T09:00:35Z"}`)
	if err := s.DB.QueryRow("SELECT count(*) FROM history WHERE case_id IN ('@mode','@triage')").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestAutomationInvalidation(t *testing.T) {
	s := automationStore(t)
	request := func(body string) *triageBatch { return modeRequest(t, s, Demo, body, true).Last }
	for _, sql := range []string{
		"UPDATE incidents SET version=version+1,data=json_set(data,'$.version',version+1)",
		"UPDATE events SET data=json_set(data,'$.attrs.test','edited') WHERE id='e01'",
		"UPDATE history SET data=json_set(data,'$.results[0].claim','forged') WHERE case_id='@triage'",
		"UPDATE incidents SET data=json_set(data,'$.workspace','local-different')",
	} {
		if b := request(`{"mode":"investigate","review":true}`); b.Processed != 1 || b.Stale != 0 {
			t.Fatal(b)
		}
		if _, err := s.DB.Exec(sql); err != nil {
			t.Fatal(err)
		}
		if b := request(""); b.Processed != 1 || b.Stale != 1 || len(b.Results) != 0 {
			t.Fatal(sql, b)
		}
	}
	if b := request(`{"mode":"supervised","review":true}`); b.Failed != 1 || b.Processed != 0 || len(b.Results) != 0 {
		t.Fatal(b)
	}
}

func TestAutomationImport(t *testing.T) {
	s := automationStore(t)
	request := func(body string) *triageBatch { return modeRequest(t, s, Demo, body, true).Last }
	if request(`{"mode":"supervised"}`) != nil {
		t.Fatal("unsolicited review")
	}
	late := `{"id":"late","kind":"login","ts":"2026-03-10T09:00:35Z"}`
	automationImport(t, s, Demo, late)
	b := request("")
	if b == nil || b.Changed != 1 || b.Processed != 1 || b.Results[0].Version != 2 || b.Results[0].Draft == nil {
		t.Fatal(b)
	}
	automationImport(t, s, Demo, late)
	automationImport(t, s, Demo, `{"id":"other","kind":"login","ts":"2026-03-10T10:00:00Z"}`)
	if encode(request("")) != encode(b) {
		t.Fatal("unchanged cases triggered review")
	}
	row := `{"id":"new","kind":"process_start","ts":"2026-03-10T10:00:10Z","Image":"C:\\Lab\\LedgerExport.exe"}`
	automationImport(t, s, Demo, row)
	b = request("")
	if b.Changed != 1 || b.Processed != 1 || b.Results[0].Draft.Action != "process_review" || b.Results[0].Draft.Condition != "alert" {
		t.Fatal(b)
	}
	if _, err := s.DB.Exec(`CREATE TRIGGER stop_review BEFORE INSERT ON history WHEN NEW.case_id='@triage'
		BEGIN SELECT RAISE(ABORT,'journal rejected'); END`); err != nil {
		t.Fatal(err)
	}
	automationImport(t, s, Demo, strings.Replace(strings.Replace(row, "new", "latest", 1), "T10", "T11", 1))
	var n int
	if err := s.DB.QueryRow("SELECT count(*) FROM incidents WHERE w=?", Demo).Scan(&n); err != nil || n != 3 {
		t.Fatal("import rolled back", n, err)
	}
	if encode(request("")) != encode(b) {
		t.Fatal("previous batch lost on write failure")
	}
}

func TestAutomationBounds(t *testing.T) {
	s := automationStore(t)
	request := func(body string) *triageBatch { return modeRequest(t, s, Demo, body, true).Last }
	request(`{"mode":"investigate"}`)
	var data strings.Builder
	for i := 0; i < 11; i++ {
		fmt.Fprintf(&data, `{"id":"x%d","kind":"process_start","ts":"2026-03-10T10:%02d:10Z","Image":"C:\\Lab\\LedgerExport.exe"}`+"\n", i, i*5)
	}
	automationImport(t, s, Demo, data.String())
	if b := request(""); b.Changed != 11 || b.Processed != 10 || b.Truncated != 1 || b.Failed != 0 {
		t.Fatal(b)
	}
	if b := request(`{"mode":"investigate","review":true}`); b.Changed != 12 || b.Processed != 10 || b.Truncated != 2 || b.Results[0].Evidence[0] != "x10" {
		t.Fatal(b)
	}
	data.Reset()
	for i := 0; i < 1999; i++ {
		fmt.Fprintf(&data, `{"id":"extra%d","ts":"2026-03-10T10:50:01Z","kind":"login"}`+"\n", i)
	}
	automationImport(t, s, Demo, data.String())
	if b := request(`{"mode":"investigate","review":true}`); b.Processed != 1 || b.Truncated != 11 || b.Failed != 0 || b.Results[0].Evidence[0] != "x10" {
		t.Fatal(b)
	}
	automationImport(t, s, Demo, `{"id":"extra1999","ts":"2026-03-10T10:50:01Z","kind":"login"}`)
	if b := request(""); b.Changed != 1 || b.Truncated != 1 || b.Processed != 0 || b.Failed != 0 || len(b.Results) != 0 {
		t.Fatal(b)
	}
}
