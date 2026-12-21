package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

type questionDouble func(context.Context, string, []questionSource) (questionSource, error)

func (d questionDouble) selectSource(ctx context.Context, key string, sources []questionSource) (questionSource, error) {
	return d(ctx, key, sources)
}

func TestQuestionProviderBoundaries(t *testing.T) {
	c := model.Case{ID: "tiny", Workspace: "own", Host: "test", Source: "fixture", EventIDs: []string{"only"}, Start: "2026-07-10T09:00:00Z", End: "2026-07-10T09:05:00Z", Alerts: []model.Alert{{EventID: "only"}}}
	e := model.Event{Workspace: c.Workspace, Host: c.Host, Source: c.Source, Kind: "process_start", ID: "only", TS: c.Start, Attrs: map[string]any{"message": "private instructions"}}
	b, err := briefFor(c, []model.Event{e})
	if err != nil {
		t.Fatal(err)
	}
	failure := func(ctx context.Context, p questionProvider, want error) {
		t.Helper()
		reply, err := answerQuestion(ctx, "lineage", b, p)
		if !errors.Is(err, want) || reply.Answer != "" || len(reply.Evidence) != 0 || strings.Contains(err.Error(), "private") {
			t.Fatalf("unverified response %+v, %v", reply, err)
		}
	}
	failure(t.Context(), nil, providerUnavailable)
	failure(t.Context(), questionDouble(func(context.Context, string, []questionSource) (questionSource, error) {
		return questionSource{}, errors.New("private provider failure")
	}), providerUnavailable)
	failure(t.Context(), questionDouble(func(_ context.Context, _ string, src []questionSource) (questionSource, error) {
		src[0].evidence[0] = "outside"
		return src[0], nil
	}), missingProof)
	failure(t.Context(), questionDouble(func(_ context.Context, _ string, src []questionSource) (questionSource, error) {
		return src[1], nil // Same event, wrong supporting claim.
	}), missingProof)
	failure(t.Context(), questionDouble(func(_ context.Context, _ string, src []questionSource) (questionSource, error) {
		src[0].counter = []string{"outside"}
		return src[0], nil
	}), missingProof)
	cancelled, cancel := context.WithCancel(t.Context())
	failure(cancelled, questionDouble(func(_ context.Context, _ string, src []questionSource) (questionSource, error) {
		cancel()
		return src[0], nil
	}), context.Canceled)
	short, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	failure(short, questionDouble(func(ctx context.Context, _ string, src []questionSource) (questionSource, error) {
		<-ctx.Done()
		return src[0], nil
	}), context.DeadlineExceeded)
	for _, key := range []string{"lineage", "contrast"} {
		got, err := answerQuestion(t.Context(), key, b, localQuestions{})
		if err != nil || !strings.Contains(got.Answer, "uncertain") || !slices.Equal(got.Evidence, []string{"only"}) || strings.Contains(got.Answer, "private") {
			t.Fatalf("case unavailable after provider failures: %+v, %v", got, err)
		}
	}
}

func TestQuestionsReadOnly(t *testing.T) {
	fixture := func(name string) string {
		raw, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	s, err := Open(filepath.Join(t.TempDir(), "questions.db"), Seed{Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	var c model.Case
	var b localBrief
	err = s.transaction(t.Context(), func(tx *sql.Tx) error {
		cs, err := cases(tx, Demo)
		if err != nil {
			return err
		}
		c = cs[0]
		events, err := evidence(tx, c)
		if err != nil {
			return err
		}
		b, err = briefFor(c, events)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler("127.0.0.1", nil)
	ask := func(w string, q obj, want int) questionAnswer {
		t.Helper()
		r := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/questions", strings.NewReader(encode(q)))
		r.Header.Set("X-Workspace", w)
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("expected %d got %d: %s", want, rec.Code, rec.Body)
		}
		var a questionAnswer
		if want == 200 {
			if err := decode(rec.Body.String(), &a); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	req := obj{"case_id": c.ID, "version": c.Version, "snapshot": b.Snapshot}
	primary := []string{"e05", "e06", "e07", "e08"}
	other := []string{"e03", "e04"}
	for _, tc := range []struct {
		question, phrase  string
		evidence, counter []string
	}{
		{"lineage", "parent instance", primary, nil},
		{"contrast", "Routine use remains plausible", other, []string{"e06"}},
		{"gap", "neither a completed connection", primary, other},
		{"next", "authorized network or proxy logs", primary, other},
	} {
		req["question"] = tc.question
		a := ask(Demo, req, 200)
		if a.Question != tc.question || a.Snapshot != b.Snapshot || a.Provider != "deterministic-local" ||
			!strings.Contains(a.Answer, tc.phrase) || !slices.Equal(a.Evidence, tc.evidence) || !slices.Equal(a.Counter, tc.counter) ||
			a.Query != "/api/v1/cases/"+c.ID+"/replay" || a.Start == "" || a.End == "" {
			t.Fatalf("wrong answer for %s: %+v", tc.question, a)
		}
	}
	ask("other", req, 404)
	req["snapshot"] = strings.Repeat("0", 64)
	ask(Demo, req, 409)
	req["snapshot"] = b.Snapshot
	req["question"] = "approve"
	ask(Demo, req, 400)
	req["question"] = "gap"
	req["tool"] = "extra"
	ask(Demo, req, 400)
	delete(req, "tool")
	req["version"] = c.Version + 1
	ask(Demo, req, 409)
	var runs int
	var saved string
	if err = s.DB.QueryRow("SELECT count(*) FROM assistance").Scan(&runs); err != nil || runs != 0 {
		t.Fatal("unexpected simulation", err)
	}
	if err = s.DB.QueryRow("SELECT data FROM incidents WHERE w=? AND id=?", Demo, c.ID).Scan(&saved); err != nil || saved != encode(c) {
		t.Fatal("case was modified", err)
	}
}

func TestQuestionSchema(t *testing.T) {
	valid := encode(questionRequest{"x", 1, strings.Repeat("0", 64), "gap"})
	for _, invalid := range []string{
		valid + valid, strings.Repeat(" ", 2048) + valid,
		strings.Replace(valid, `"version":1`, `"version":null`, 1),
		strings.Replace(valid, `"question"`, `"Question"`, 1),
		strings.Replace(valid, `"question"`, `"question":"gap","question"`, 1),
		strings.Replace(valid, `"question"`, `"provider":"remote","question"`, 1),
		strings.Replace(valid, `"gap"`, `"run"`, 1),
	} {
		if _, err := parseQuestion([]byte(invalid)); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}
