package app

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/analyst"
	"bluesoc/internal/model"
)

type analystJournal struct {
	Mode               string
	Version            int
	History, Automatic []conversation
	Roles              []analyst.Role
}

func (a *analysisAPI) incident(w string) model.Case {
	a.t.Helper()
	var state struct{ Cases []model.Case }
	a.call("jade", w, "state", nil, 200, &state)
	if len(state.Cases) != 1 {
		a.t.Fatalf("expected a single case, got %d", len(state.Cases))
	}
	return state.Cases[0]
}

func (a *analysisAPI) journal(actor, w, id string) analystJournal {
	a.t.Helper()
	var j analystJournal
	a.call(actor, w, "analyst?case="+id, nil, 200, &j)
	return j
}

func (a *analysisAPI) ask(actor, id, question string) conversation {
	a.t.Helper()
	var item conversation
	a.call(actor, Demo, "analyst/run", obj{"case": id, "question": question}, 200, &item)
	if item.Case != id || item.Question != question || item.At == "" || !item.Report.Verified ||
		len(item.Report.Findings) == 0 || item.Report.Provider != "deterministic-local" || item.Report.Model != "" {
		a.t.Fatal("incomplete offline investigation")
	}
	return item
}

func TestAnalystOfflineEvidenceAndPrivateFollowup(t *testing.T) {
	a := newAnalysisAPI(t)
	c, other := a.incident(Demo), a.incident(otherAnalysisSpace)
	body := obj{"case": c.ID, "question": "What happened?"}
	a.call("read", Demo, "analyst?case="+c.ID, nil, 403, nil)
	a.call("read", Demo, "analyst/run", body, 403, nil)
	a.call("jade", otherAnalysisSpace, "analyst/run", body, 404, nil)
	a.call("jade", Demo, "analyst?case="+other.ID, nil, 404, nil)
	a.call("jade", Demo, "analyst/run", obj{"case": c.ID, "question": " "}, 400, nil)
	a.call("jade", Demo, "analyst/run", obj{"case": c.ID, "question": "Why?", "events": []string{"outside"}}, 400, nil)

	first := a.ask("jade", c.ID, "Who launched e03?")
	follow := a.ask("jade", c.ID, "Tell me more")
	if follow.Report.Intent != "parent" || !strings.Contains(follow.Report.Summary, "Scheduler.exe") ||
		!slices.Equal(follow.Report.Findings[0].EventIDs, []string{"e03"}) || first.Version != c.Version {
		t.Fatal("follow-up missed the prior focus and its earlier parent")
	}
	if len(a.journal("teal", Demo, c.ID).History) != 0 || len(a.journal("jade", otherAnalysisSpace, other.ID).History) != 0 {
		t.Fatal("private conversation crossed an actor or workspace boundary")
	}
	unrelated := a.ask("teal", c.ID, "Tell me more")
	if !unrelated.Report.Abstained || unrelated.Report.Intent != "unknown" {
		t.Fatal("another analyst inherited a private question")
	}
	draft := a.ask("jade", c.ID, "Recommend a detection for e06")
	r := draft.Report
	if r.Rule == nil || !slices.Contains(r.Rule.Matches, "e06") || r.ExecutiveReport == "" || r.TechnicalReport == "" ||
		len(r.Steps) < len(analyst.Roles()) || len(r.Gaps) == 0 || len(r.Recommendations) == 0 {
		t.Fatal("missing draft, activity, recommendations or report")
	}
	req := analyst.Request{Case: c}
	if err := a.store.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		req.Events, err = evidence(tx, c)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, finding := range r.Findings {
		if !finding.Verified || !analyst.Verify(req, finding) {
			t.Fatalf("claim %s could not be checked against persisted events", finding.Code)
		}
	}
	j := a.journal("jade", Demo, c.ID)
	if j.Mode != "copilot" || j.Version != c.Version || len(j.Automatic) != 0 || !slices.Equal(j.Roles, analyst.Roles()) ||
		encode(j.History) != encode([]conversation{draft, follow, first}) || encode(a.incident(Demo)) != encode(c) {
		t.Fatal("offline review lost history or changed the case")
	}
	var runs, actions int
	err := a.store.DB.QueryRow(`SELECT count(*),(SELECT count(*) FROM assistance) FROM audit
		WHERE w=? AND actor='jade' AND action='analyst/run'`, Demo).Scan(&runs, &actions)
	if err != nil || runs != 3 || actions != 0 {
		t.Fatal("uncommitted requests audited or unintended response actions", err)
	}
}

func TestAnalystHistoryBoundPerActorAndCase(t *testing.T) {
	a := newAnalysisAPI(t)
	c := a.incident(Demo)
	automationImport(t, a.store, Demo, `{"id":"birch","kind":"process_start","ts":"2026-03-10T10:00:10Z","Image":"C:\\Lab\\LedgerExport.exe"}`)
	var second string
	if err := a.store.DB.QueryRow("SELECT id FROM incidents WHERE w=? AND id<>?", Demo, c.ID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	a.ask("jade", second, "Summarize the second case")
	a.ask("teal", c.ID, "Summarize my case")
	for n := 1; n <= 21; n++ {
		a.ask("jade", c.ID, fmt.Sprintf("Review alert %d", n))
	}
	rows := a.journal("jade", Demo, c.ID).History
	if len(rows) != 20 || rows[0].Question != "Review alert 21" || rows[19].Question != "Review alert 2" ||
		len(a.journal("jade", Demo, second).History) != 1 || len(a.journal("teal", Demo, c.ID).History) != 1 {
		t.Fatal("retention removed another journal or returned stale questions")
	}
	var stored int
	err := a.store.DB.QueryRow("SELECT count(*) FROM history WHERE w=? AND case_id=?", Demo, memoryKey("jade", c.ID)).Scan(&stored)
	if err != nil || stored != len(rows) {
		t.Fatal("the history limit only applied to display", err)
	}
}

func TestAnalystAutomaticReportsOnlyOnChangedCases(t *testing.T) {
	a := newAnalysisAPI(t)
	local := newOllamaLab(t, "desk", false)
	if err := a.store.configureServices(t.Context(), providerConfig{Workspace: Demo, Tokens: 100, Providers: []providerSpec{local.spec}}); err != nil {
		t.Fatal(err)
	}
	c := a.incident(Demo)
	ingest := func(id string) analystJournal {
		t.Helper()
		automationImport(t, a.store, Demo, encode(obj{"id": id, "ts": "2026-03-10T09:00:35Z", "kind": "login"}))
		return a.journal("jade", Demo, c.ID)
	}
	if j := ingest("initial"); j.Mode != "copilot" || len(j.Automatic) != 0 {
		t.Fatal("unsolicited investigation")
	}
	for i, mode := range []string{"investigate", "supervised"} {
		a.call("ops", Demo, "automation", obj{"mode": mode}, 200, nil)
		j := ingest(mode)
		if j.Mode != mode || len(j.History) != 0 || len(j.Automatic) != i+1 || j.Version != j.Automatic[0].Version ||
			j.Automatic[0].Case != c.ID || !j.Automatic[0].Report.Verified || j.Automatic[0].Report.Provider != "deterministic-local" {
			t.Fatalf("missing versioned automatic report for %s", mode)
		}
		if encode(ingest(mode)) != encode(j) || encode(a.journal("teal", Demo, c.ID)) != encode(j) {
			t.Fatal("duplicate import triggered a review or the shared report was lost")
		}
	}
	// A failed derived report must leave the event and previous review intact.
	if _, err := a.store.DB.Exec(`CREATE TRIGGER stop_report BEFORE INSERT ON history WHEN NEW.case_id LIKE '@automatic:%'
		BEGIN SELECT RAISE(ABORT,'synthetic report failure'); END`); err != nil {
		t.Fatal(err)
	}
	before := a.journal("jade", Demo, c.ID)
	after := ingest("kept-after-error")
	if after.Version != before.Version+1 || encode(before.Automatic) != encode(after.Automatic) ||
		!slices.Contains(a.incident(Demo).EventIDs, "kept-after-error") {
		t.Fatal("a failed report affected case ingestion or previous reports")
	}
	if local.catalog.Load()+local.runs.Load() != 0 {
		t.Fatal("automatic investigations contacted the model during ingestion")
	}
}

func TestAnalystLocalAssessmentAndExternalRouteDenial(t *testing.T) {
	a := newAnalysisAPI(t)
	c := a.incident(Demo)
	local, paid := newOllamaLab(t, "desk", false), newOllamaLab(t, "metered", true)
	cfg := providerConfig{Workspace: Demo, Tokens: 512, Budget: 20, Providers: []providerSpec{local.spec, paid.spec}}
	if err := a.store.configureServices(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	desk, external := choice{"desk", labModel}, choice{"metered", labModel}
	request := func(routes ...choice) obj {
		return obj{"case": c.ID, "question": "Does e06 prove a transfer of PRIVATE_INPUT?", "routes": routes}
	}
	a.call("ops", Demo, "analyst/run", request(external), 403, nil)
	a.call("jade", Demo, "analyst/run", request(desk, external), 403, nil)
	a.call("jade", Demo, "analyst/run", request(desk, choice{"desk", "different"}), 400, nil)
	a.call("jade", Demo, "analyst/run", request(choice{"desk", "unlisted"}), 400, nil)
	forged := request(external)
	forged["approve_external_synthetic"] = true
	a.call("ops", Demo, "analyst/run", forged, 400, nil)
	forged = request(desk)
	forged["case"] = a.incident(otherAnalysisSpace).ID
	a.call("jade", otherAnalysisSpace, "analyst/run", forged, 400, nil)
	if local.runs.Load()+paid.runs.Load() != 0 {
		t.Fatal("route checks ran after dispatch")
	}
	local.wrong.Store(true)
	if msg := a.call("jade", Demo, "analyst/run", request(desk), 400, nil); !strings.Contains(msg, analyst.ErrProof.Error()) {
		t.Fatal("expected an evidence validation failure")
	}
	local.wrong.Store(false)
	local.offline.Store(true)
	if msg := a.call("jade", Demo, "analyst/run", request(desk), 400, nil); strings.Contains(msg, "private diagnostic") {
		t.Fatal("raw provider error returned")
	}
	if len(a.journal("jade", Demo, c.ID).History) != 0 {
		t.Fatal("unverified answers persisted")
	}
	local.offline.Store(false)
	var item conversation
	a.call("jade", Demo, "analyst/run", request(desk), 200, &item)
	r := item.Report
	if !r.Verified || !r.Abstained || r.Model != labModel || r.Provider != "ollama" || r.ModelAssessment != "both" ||
		r.Usage.RouteID != desk.ID || !r.Usage.UsageKnown || r.Usage.OutputTokens != 5 || len(r.Usage.Trace) == 0 ||
		encode(a.journal("jade", Demo, c.ID).History) != encode([]conversation{item}) {
		t.Fatal("missing route attribution, proof or transfer limitation")
	}
	if paid.runs.Load()+paid.catalog.Load() != 0 || local.runs.Load() != 3 {
		t.Fatal("unexpected local retry or external disclosure")
	}
}

func TestAnalystRechecksEvidenceBeforePublishing(t *testing.T) {
	a := newAnalysisAPI(t)
	c := a.incident(Demo)
	local := newOllamaLab(t, "desk", false)
	if err := a.store.configureServices(t.Context(), providerConfig{Workspace: Demo, Tokens: 256, Providers: []providerSpec{local.spec}}); err != nil {
		t.Fatal(err)
	}
	// Simulate an incident revision withdrawing the last citation while
	// inference is in flight. The provider must not hold the SQLite writer.
	local.beforeReply <- func() {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		_, err := a.store.DB.ExecContext(ctx, `UPDATE incidents SET version=version+1,
			data=json_set(json_remove(data,'$.event_ids[#-1]'),'$.version',version+1)
			WHERE w=? AND id=?`, Demo, c.ID)
		if err != nil {
			t.Error(err)
		}
	}
	req := obj{"case": c.ID, "question": "Which DNS query followed e06?", "routes": []choice{{ID: "desk", Model: labModel}}}
	msg := a.call("jade", Demo, "analyst/run", req, 409, nil)
	j := a.journal("jade", Demo, c.ID)
	if local.runs.Load() != 1 || strings.Contains(msg, "findings") || j.Version != c.Version+1 || len(j.History) != 0 {
		t.Fatal("stale inference was disclosed or committed")
	}
}
