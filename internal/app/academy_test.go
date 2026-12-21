package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcademy(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := Open(filepath.Join(t.TempDir(), "academy.db"), Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec("INSERT INTO spaces VALUES('other','other','','','{}')"); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8137"
	h := s.Handler(host, http.NotFoundHandler())
	call := func(w, path string, data any, status int, out any) string {
		t.Helper()
		method, raw := "GET", ""
		if data != nil {
			method, raw = "POST", encode(data)
		}
		req := httptest.NewRequest(method, "http://"+host+"/api/v1/"+path, strings.NewReader(raw))
		req.Header.Set("X-Workspace", w)
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s expected %d, got %d: %s", method, path, status, rec.Code, rec.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Body.String()
	}
	var lessons []exercise
	assertNoKey := func(raw string) {
		t.Helper()
		for _, hidden := range []string{`"labels"`, `"hint"`, `"explanation"`, `"scores"`, `"candidates"`, "labeled routine"} {
			if strings.Contains(raw, hidden) {
				t.Fatal("answer leak", hidden)
			}
		}
	}
	assertNoKey(call(Demo, "academy", nil, 200, &lessons))
	if len(lessons) != 3 || len(lessons[0].Events) != 8 || lessons[0].Events[4].ID != "e06" {
		t.Fatal("expected 3 lessons and original arrival order")
	}
	call("other", "academy", nil, 400, nil)
	call("other", "academy", obj{"id": "export", "action": "hint"}, 400, nil)
	call(Demo, "academy", obj{"id": "unknown", "action": "submit"}, 404, nil)
	call(Demo, "academy", obj{"id": "export", "action": "review"}, 404, nil)
	call(Demo, "academy", obj{"id": "export", "action": "submit"}, 400, nil)
	var hint map[string]string
	call(Demo, "academy", obj{"id": "export", "action": "hint"}, 200, &hint)
	if len(hint) != 1 || hint["hint"] == "" {
		t.Fatal(hint)
	}
	submit := func(i int, ids []string, conclusion, check, status int) lessonReview {
		t.Helper()
		x := lessons[i]
		var review lessonReview
		call(Demo, "academy", obj{"id": x.ID, "action": "submit", "answer": lessonAnswer{ids, x.Conclusions[conclusion], x.Checks[check]}}, status, &review)
		return review
	}
	submit(0, []string{"e06", "e06"}, 0, 0, 400)
	submit(0, []string{"e06", "m1"}, 0, 0, 400)
	call(Demo, "academy", obj{"id": "export", "action": "review"}, 404, nil)
	bad := submit(0, []string{"e08", "e01"}, 0, 1, 200)
	if bad.Scores != (lessonScores{}) || bad.Explanation == "" {
		t.Fatal(bad)
	}
	wrongOrder := submit(0, []string{"e06", "e05", "e07", "e08"}, 1, 0, 200)
	if wrongOrder.Scores != (lessonScores{true, false, true, true}) {
		t.Fatal(wrongOrder)
	}
	reviews := []lessonReview{
		submit(0, []string{"e05", "e06", "e07", "e08"}, 1, 0, 200),
		submit(1, []string{"m4", "m1", "m5", "m3"}, 2, 1, 200),
		submit(2, []string{"a3", "a4", "a1"}, 0, 2, 200),
	}
	for i, review := range reviews {
		if review.Scores != (lessonScores{true, true, true, true}) || review.Explanation == "" {
			t.Fatal(i, review)
		}
		if i != 0 && (review.Candidates != 0 || review.Rules != nil) {
			t.Fatal("metrics without labels")
		}
		var repeat lessonReview
		call(Demo, "academy", obj{"id": lessons[i].ID, "action": "review"}, 200, &repeat)
		if encode(repeat) != encode(review) {
			t.Fatal("saved submission changed")
		}
	}
	if reviews[0].Candidates != 3 || reviews[0].Rules["A"] != (labelCounts{1, 2, 0}) || reviews[0].Rules["B"] != (labelCounts{1, 0, 0}) {
		t.Fatal(reviews[0])
	}
	assertNoKey(call(Demo, "state", nil, 200, nil))
	assertNoKey(call(Demo, "academy", nil, 200, &lessons))
	for _, x := range lessons {
		if !x.Completed {
			t.Fatal("completion missing", x.ID)
		}
	}
	// Check that the metric is computed from the actual rule, and data in
	// submissions consists solely of the learner's selected answers.
	var raw string
	if err = s.DB.QueryRow("SELECT data FROM submissions WHERE w=? AND id='export'", Demo).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != encode(reviews[0].Answer) {
		t.Fatal("unexpected saved data")
	}
	if _, err = s.DB.Exec("UPDATE spaces SET b=replace(b,'SheetViewer.exe','Other.exe') WHERE w=?", Demo); err != nil {
		t.Fatal(err)
	}
	var changed lessonReview
	call(Demo, "academy", obj{"id": "export", "action": "review"}, 200, &changed)
	if changed.Rules["B"] != (labelCounts{0, 0, 1}) {
		t.Fatal(changed)
	}
}
