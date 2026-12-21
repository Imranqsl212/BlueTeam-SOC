// Package analytics_test exercises the persisted training workflow without
// starting the endpoint collector, a server or any external service.
package analytics_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

const origin = "http://127.0.0.1:8195"

type object = map[string]any
type state struct {
	Cases []model.Case
	Tests []app.Test
	Count int
	A     string `json:"rule_a"`
	B     string `json:"rule_b"`
}

func request[T any](t *testing.T, h http.Handler, path string, input object) T {
	t.Helper()
	method := http.MethodGet
	var b bytes.Buffer
	if input != nil {
		method = http.MethodPost
		if err := json.NewEncoder(&b).Encode(input); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, origin+"/api/v1/"+path, &b)
	r.Header.Set("Origin", origin)
	r.Header.Set("X-Workspace", app.Demo)
	r.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, r)
	if res.Code != http.StatusOK {
		t.Fatalf("%s: %d %.200s", path, res.Code, res.Body.String())
	}
	var result T
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func seed(t *testing.T) app.Seed {
	t.Helper()
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return app.Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}
}

func openDemo(t *testing.T, path string, fixtures app.Seed) (*app.Store, http.Handler, state) {
	t.Helper()
	s, err := app.Open(path, fixtures, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := s.Handler(strings.TrimPrefix(origin, "http://"), http.NotFoundHandler())
	st := request[state](t, h, "state", nil)
	if st.Count != 8 || len(st.Cases) != 1 || len(st.Cases[0].Alerts) != 3 {
		t.Fatal("training incident changed")
	}
	return s, h, st
}

func TestThirdExportMissingParentTelemetry(t *testing.T) {
	fixtures := seed(t)
	fixtures.Data = strings.Replace(fixtures.Data, `,"ParentImage":"C:\\Lab\\SheetViewer.exe"`, "", 1)
	_, h, st := openDemo(t, filepath.Join(t.TempDir(), "missing.db"), fixtures)
	p := request[app.Preview](t, h, "preview", object{"case_id": st.Cases[0].ID, "rule": st.B})
	trace := p.Candidate.Traces["e06"]
	if trace.Match || len(trace.Predicates) != 2 || trace.Predicates[0].State != "pass" ||
		trace.Predicates[1].Field != "ParentImage" || trace.Predicates[1].State != "missing" ||
		!strings.Contains(trace.Reason, "Missing telemetry for ParentImage") || len(p.Candidate.Matches) != 0 {
		t.Fatalf("missing field reported as an ordinary mismatch: %+v", trace)
	}
	t.Logf("e06: %s", trace.Reason)
}

func TestThirdExportFrozenRegression(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "demo.db")
	fixtures := seed(t)
	s, h, st := openDemo(t, db, fixtures)
	caseID := st.Cases[0].ID
	p := request[app.Preview](t, h, "preview", object{"case_id": caseID, "rule": st.B})
	if !slices.Equal(p.Base.Matches, []string{"e03", "e04", "e06"}) || !slices.Equal(p.Candidate.Matches, []string{"e06"}) ||
		!slices.Equal(p.Removed, []string{"e03", "e04"}) || !slices.Equal(p.Retained, []string{"e06"}) || len(p.Added) != 0 ||
		p.Base.Snapshot != p.Candidate.Snapshot || len(p.Candidate.Snapshot) != 64 {
		t.Fatal("training diff or evidence snapshot changed")
	}
	for event, want := range map[string]string{"e03": "fail", "e04": "fail", "e06": "pass"} {
		preds := p.Candidate.Traces[event].Predicates
		if len(preds) != 2 || preds[0].Field != "Image" || preds[0].State != "pass" || preds[1].Field != "ParentImage" || preds[1].State != want {
			t.Fatalf("%s unexpected trace %+v", event, preds)
		}
	}
	saved := request[app.Test](t, h, "tests", object{"case_id": caseID, "rule": st.B, "snapshot": p.Candidate.Snapshot, "positive": p.Retained, "negative": p.Removed})
	check := func(h http.Handler) {
		t.Helper()
		got := request[app.Result](t, h, "tests/"+saved.ID+"/run", object{})
		if !got.Pass || !slices.Equal(got.Matches, []string{"e06"}) || len(got.Missed)+len(got.Unexpected) != 0 {
			t.Fatal(got)
		}
	}
	check(h)
	t.Run("HTTP overrides leave the saved rule unchanged", func(t *testing.T) {
		url := "tests/" + saved.ID + "/run"
		narrow := request[app.Result](t, h, url, object{"rule": strings.Replace(st.B, "SheetViewer.exe", "Other.exe", 1)})
		if narrow.Pass || !slices.Equal(narrow.Missed, []string{"e06"}) || len(narrow.Unexpected) != 0 {
			t.Fatal("lost required match", narrow)
		}
		broad := request[app.Result](t, h, url, object{"rule": st.A})
		if broad.Pass || !slices.Equal(broad.Unexpected, []string{"e03", "e04"}) || len(broad.Missed) != 0 {
			t.Fatal("unexpected matches", broad)
		}
		for _, data := range []string{`{"rule": ""}`, `{"rule":null}`, `{"rule":"bad: ["}`, `{"positive":[]}`, `null`} {
			r := httptest.NewRequest("POST", origin+"/api/v1/"+url, strings.NewReader(data))
			r.Header.Set("Origin", origin)
			r.Header.Set("X-Workspace", app.Demo)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("bad revision received %d", w.Code)
			}
		}
		check(h)
	})
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("A %v, B %v, required %v, excluded %v", p.Base.Matches, p.Candidate.Matches, saved.Positive, saved.Negative)
	t.Run("CLI", func(t *testing.T) {
		if os.Getenv("BLUE_SOC_TEST_ANALYTICS_CLI") != "1" {
			t.Skip("set BLUE_SOC_TEST_ANALYTICS_CLI=1 after building bin/bluesoc")
		}
		binary, err := filepath.Abs("../../bin/bluesoc")
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			name, rule         string
			code               int
			missed, unexpected []string
		}{
			{"saved", "", 0, nil, nil},
			{"wrong-parent", strings.Replace(st.B, "SheetViewer.exe", "Other.exe", 1), 1, []string{"e06"}, nil},
			{"too-broad", st.A, 1, nil, []string{"e03", "e04"}},
			{"invalid", "not: [", 2, nil, nil},
			{"restored", st.B, 0, nil, nil},
			{"saved-after-override", "", 0, nil, nil},
		} {
			args := []string{"test", "-workspace", app.Demo, "-db", db, "-id", saved.ID}
			if step.rule != "" {
				path := filepath.Join(dir, step.name+".yml")
				if err := os.WriteFile(path, []byte(step.rule), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-rule", path)
			}
			cmd := exec.CommandContext(t.Context(), binary, args...)
			cmd.Dir = dir
			cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != step.code || (step.code == 0 && err != nil) {
				t.Fatalf("%s: want exit %d, got %v: %.200s", step.name, step.code, err, stderr.String())
			}
			if step.code == 2 {
				if len(output) != 0 || stderr.Len() == 0 {
					t.Fatal("missing parser diagnostic")
				}
				t.Logf("%s exit 2 with parser diagnostic", step.name)
				continue
			}
			var got app.Result
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatal(err)
			}
			if got.ID != saved.ID || got.Pass != (step.code == 0) || !slices.Equal(got.Missed, step.missed) ||
				!slices.Equal(got.Unexpected, step.unexpected) || step.code == 0 && !slices.Equal(got.Matches, []string{"e06"}) {
				t.Fatal(got)
			}
			t.Logf("%s exit %d, matches %v, missed %v, unexpected %v", step.name, step.code, got.Matches, got.Missed, got.Unexpected)
		}
	})
	_, after, reloaded := openDemo(t, db, fixtures)
	if !reflect.DeepEqual(st.Cases, reloaded.Cases) || !reflect.DeepEqual(reloaded.Tests, []app.Test{saved}) {
		t.Fatal("replay or CLI overrides changed the incident or the frozen regression")
	}
	check(after)
}
