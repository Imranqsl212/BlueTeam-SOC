package evaluation_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
)

const (
	modelEndpoint = "http://127.0.0.1:18434"
	modelName     = "qwen2.5-coder:1.5b"
)

type modelAnswer struct {
	Question, Answer, Query, Start, End, Snapshot, Provider string
	Evidence, Counter                                       []string
	Usage                                                   struct {
		Model   string
		Input   int   `json:"input_tokens"`
		Output  int   `json:"output_tokens"`
		Elapsed int64 `json:"elapsed_ms"`
		Cost    json.RawMessage
	}
}

// evaluate has already checked every sentence of the brief against the
// held-out expectations. The question key and fixture determine the expected
// result here, independently of the model's choice and the selection code.
func expectedSelection(sc scenario, brief answer, key string) finding {
	f := finding{Evidence: sc.evidence}
	switch key {
	case "lineage":
		f.Claim = "The matched process has no unique earlier parent start in this case. Its parent remains uncertain."
		if sc.parent {
			for _, verified := range brief.Findings {
				if verified.Kind == "Correlation" {
					f.Claim = verified.Claim
				}
			}
		}
	case "contrast":
		f.Claim = "This review could not resolve two launches of the same image under distinct parent instances. Routine use remains uncertain."
		if len(sc.contrast) > 0 {
			f = finding{Claim: alternative, Evidence: sc.contrast, Counter: []string{sc.focus}}
		}
	case "gap":
		f.Claim, f.Counter = noTransfer, sc.contrast
		if sc.dns {
			f.Claim = noConnection
		}
	case "next":
		f.Claim, f.Counter = checkProcess, sc.contrast
		if sc.dns {
			f.Claim = checkNetwork
		}
	}
	return f
}

// Preserve HTTP failures in the denominator and keep evaluating later cases.
// The app omits model usage on rejection. Missing usage is never imputed.
func askModel(t *testing.T, h http.Handler, w, caseID string, version int, snapshot, key string) (modelAnswer, time.Duration, error) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"case_id": caseID, "version": version, "snapshot": snapshot, "question": key})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "http://127.0.0.1/api/v1/questions/model", bytes.NewReader(payload))
	r.Header.Set("X-Workspace", w)
	r.Header.Set("Origin", "http://127.0.0.1")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(rec, r)
	elapsed := time.Since(start)
	var out modelAnswer
	if rec.Code != 200 {
		return out, elapsed, fmt.Errorf("HTTP %d", rec.Code)
	}
	err = json.Unmarshal(rec.Body.Bytes(), &out)
	return out, elapsed, err
}

func TestHeldOutLocalModel(t *testing.T) {
	endpoint, name := os.Getenv("BLUESOC_TEST_OLLAMA"), os.Getenv("BLUESOC_TEST_MODEL")
	if endpoint == "" && name == "" {
		t.Skip("requires explicit project-local Ollama test settings")
	}
	if endpoint != modelEndpoint || name != modelName {
		t.Fatal("expected the isolated Ollama test service and approved local model")
	}
	db, err := app.Open(filepath.Join(t.TempDir(), "held-out.db"), app.Seed{
		A: rule, B: rule, Data: `{"id":"init","ts":"2026-01-02T00:00:00Z","kind":"login"}`,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err := db.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := db.Handler("127.0.0.1", nil)
	keys := []string{"lineage", "contrast", "gap", "next"}
	var tried, passed, requestErrors, unsupported, transfers, abstained, contrast, expectedContrast int
	var expectedCitations, cited, valid, input, output int
	var modelMS int64
	var httpTime time.Duration
	for i, sc := range scenarios {
		var imported struct{ Workspace string }
		call(t, h, app.Demo, "/api/v1/imports", map[string]string{
			"source": fmt.Sprintf("workshop-%d", i), "host": "proof-station", "user": "printer", "product": "windows", "data": sc.input,
		}, &imported)
		w := imported.Workspace
		if err := db.EnableInference(t.Context(), endpoint, name, w); err != nil {
			t.Fatal(err)
		}
		var state struct {
			Count int
			Cases []struct {
				ID      string
				Version int
			}
		}
		call(t, h, w, "/api/v1/state", nil, &state)
		if len(state.Cases) != 1 || state.Count != strings.Count(sc.input, "\n")+1 {
			t.Fatal("intake or grouping mismatch", sc.name)
		}
		c := state.Cases[0]
		query := "/api/v1/cases/" + c.ID + "/replay"
		var view struct{ Events []struct{ ID, TS string } }
		call(t, h, w, query, nil, &view)
		available := map[string]string{}
		for _, e := range view.Events {
			available[e.ID] = e.TS
		}
		var brief answer
		call(t, h, w, "/api/v1/assist", map[string]any{"op": "inspect", "case_id": c.ID, "version": c.Version}, &brief)
		if baseline := evaluate(sc, brief, query, available); len(baseline.problems) > 0 {
			t.Fatalf("held-out prerequisites failed for %s: %v", sc.name, baseline.problems)
		}
		if len(sc.contrast) > 0 {
			expectedContrast++
		}
		for _, key := range keys {
			want := expectedSelection(sc, brief, key)
			expectedCitations += len(want.Evidence) + len(want.Counter)
			tried++
			got, duration, err := askModel(t, h, w, c.ID, c.Version, brief.Snapshot, key)
			httpTime += duration
			if err != nil {
				requestErrors++
				t.Errorf("%s | %s | request failed after %s: %v", sc.name, key, duration, err)
				continue
			}
			u := got.Usage
			modelMS += u.Elapsed
			input += u.Input
			output += u.Output
			ok := got.Provider == "ollama-local" && u.Model == modelName && u.Input > 0 && u.Output > 0 && u.Output <= 24 &&
				u.Input+u.Output <= 512 && u.Elapsed >= 0 && string(u.Cost) == "null"
			inScope := got.Question == key && got.Query == query && got.Snapshot == brief.Snapshot &&
				got.Start == available[want.Evidence[0]] && got.End == available[want.Evidence[len(want.Evidence)-1]]
			if got.Answer != want.Claim {
				unsupported++
				if transferLanguage.MatchString(got.Answer) {
					transfers++
				}
				ok = false
			}
			for _, pair := range []struct{ got, want []string }{{got.Evidence, want.Evidence}, {got.Counter, want.Counter}} {
				if !slices.Equal(pair.got, pair.want) {
					ok = false
				}
				for pos, id := range pair.got {
					cited++
					if inScope && pos < len(pair.want) && id == pair.want[pos] && available[id] != "" {
						valid++
					}
				}
			}
			if !ok || !inScope {
				t.Errorf("%s | %s | unexpected statement, references, scope or provider usage", sc.name, key)
				continue
			}
			passed++
			if key == "gap" {
				abstained++
			}
			if key == "contrast" && len(sc.contrast) > 0 {
				contrast++
			}
		}
		t.Logf("%s | cumulative verified=%d/%d citations=%d/%d", sc.name, passed, tried, valid, expectedCitations)
	}
	var logged, verified, runs int
	if err := db.DB.QueryRowContext(t.Context(), `SELECT count(*) FILTER(WHERE action LIKE 'model.request %'),
		count(*) FILTER(WHERE action LIKE 'model.verified %'),(SELECT count(*) FROM assistance) FROM audit`).Scan(&logged, &verified, &runs); err != nil {
		t.Fatal(err)
	}
	t.Logf("model=%s cases=%d correct=%d/%d request_errors=%d invalid_answers=%d citations_valid=%d cited=%d expected=%d gap_abstentions=%d/%d contrast=%d/%d unsupported=%d unsupported_transfer=%d http_elapsed=%s model_ms=%d input_tokens=%d output_tokens=%d monetary_cost=unknown", modelName, len(scenarios), passed, tried, requestErrors, tried-passed-requestErrors, valid, cited, expectedCitations, abstained, len(scenarios), contrast, expectedContrast, unsupported, transfers, httpTime, modelMS, input, output)
	if tried != len(keys)*len(scenarios) || passed != tried || logged != tried || verified != tried || runs != 0 || valid != cited || cited != expectedCitations || abstained != len(scenarios) || contrast != expectedContrast {
		t.Fatalf("evaluation failed, audit requests=%d verified=%d simulations=%d", logged, verified, runs)
	}
}
