package app

import (
	"bytes"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

// Only exercise questions and event records are sent to the learner. The key
// is loaded separately, after an explicit hint, submission or replay request.
//
//go:embed lessons
var lessonFiles embed.FS

type exercise struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Prompt      string        `json:"prompt"`
	Conclusions []string      `json:"conclusions"`
	Checks      []string      `json:"checks"`
	Events      []model.Event `json:"events"`
	Completed   bool          `json:"completed"`
}

type lessonAnswer struct {
	Evidence   []string `json:"evidence"`
	Conclusion string   `json:"conclusion"`
	Check      string   `json:"check"`
}

type lessonKey struct {
	Evidence          []string
	Conclusion, Check int
	Hint, Explanation string
	Labels            map[string]bool
}

type lessonScores struct {
	Evidence    bool `json:"evidence"`
	Timeline    bool `json:"timeline"`
	Uncertainty bool `json:"uncertainty"`
	Next        bool `json:"next"`
}

type labelCounts struct {
	TP int `json:"tp"`
	FP int `json:"fp"`
	FN int `json:"fn"`
}

type lessonReview struct {
	Answer      lessonAnswer           `json:"answer"`
	Scores      lessonScores           `json:"scores"`
	Explanation string                 `json:"explanation"`
	Rules       map[string]labelCounts `json:"rules,omitempty"`
	Candidates  int                    `json:"candidates,omitempty"`
}

func lessonData(name string, v any) error {
	data, err := lessonFiles.ReadFile("lessons/" + name)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func exerciseEvents(tx *sql.Tx, id string) ([]model.Event, error) {
	// Preserve arrival order here. Grade chronology using the case replay engine.
	if id == "export" {
		return readRows[model.Event](tx, "SELECT data FROM events WHERE w=? ORDER BY rowid", Demo)
	}
	data, err := lessonFiles.ReadFile("lessons/" + id + ".jsonl")
	if err != nil {
		return nil, err
	}
	cfg := ingest.Settings{Workspace: Demo, Source: "lesson-" + id, Host: "Training-" + id, Product: "windows"}
	var rows []model.Event
	result, err := ingest.Read(bytes.NewReader(data), cfg, time.Now(), func(e model.Event, _ []byte) (string, error) {
		rows = append(rows, e)
		return "accepted", nil
	})
	if err != nil {
		return nil, err
	}
	if result.Invalid > 0 || result.Accepted == 0 {
		return nil, errors.New("exercise data unavailable")
	}
	return rows, nil
}

func academy(tx *sql.Tx, w string, r *http.Request) (any, error) {
	if w != Demo {
		return nil, errors.New("open the demo workspace for local self-study")
	}
	var lessons []exercise
	if err := lessonData("questions.json", &lessons); err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet {
		for i := range lessons {
			x := &lessons[i]
			ev, err := exerciseEvents(tx, x.ID)
			if err != nil {
				return nil, err
			}
			x.Events = ev
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM submissions WHERE w=? AND id=?)", w, x.ID).Scan(&x.Completed); err != nil {
				return nil, err
			}
		}
		return lessons, nil
	}
	if r.Method != http.MethodPost {
		return nil, errors.New("unsupported academy operation")
	}
	var req struct {
		ID     string       `json:"id"`
		Action string       `json:"action"`
		Answer lessonAnswer `json:"answer"`
	}
	if err := body(r, &req); err != nil {
		return nil, err
	}
	idx := slices.IndexFunc(lessons, func(x exercise) bool { return x.ID == req.ID })
	if idx < 0 {
		return nil, sql.ErrNoRows
	}
	x := lessons[idx]
	var keys map[string]lessonKey
	if err := lessonData("keys.json", &keys); err != nil {
		return nil, err
	}
	key, ok := keys[x.ID]
	if !ok {
		return nil, errors.New("exercise unavailable")
	}
	switch req.Action {
	case "hint":
		return obj{"hint": key.Hint}, nil
	case "review":
		var raw string
		if err := tx.QueryRow("SELECT data FROM submissions WHERE w=? AND id=?", w, x.ID).Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &req.Answer); err != nil {
			return nil, err
		}
	case "submit":
	default:
		return nil, errors.New("choose hint, review or submit")
	}
	rows, err := exerciseEvents(tx, x.ID)
	if err != nil {
		return nil, err
	}
	x.Events = investigate.Snapshot(rows, nil, "").Events
	scores, err := gradeLesson(x, req.Answer, key)
	if err != nil {
		return nil, err
	}
	review := lessonReview{Answer: req.Answer, Scores: scores, Explanation: key.Explanation}
	if len(key.Labels) > 0 {
		review.Candidates = len(key.Labels)
		review.Rules, err = labelMetrics(tx, x.Events, key.Labels)
		if err != nil {
			return nil, err
		}
	}
	if req.Action == "submit" {
		_, err = tx.Exec("INSERT OR REPLACE INTO submissions(w,id,data) VALUES(?,?,?)", w, x.ID, encode(req.Answer))
	}
	return review, err
}

func gradeLesson(x exercise, a lessonAnswer, key lessonKey) (lessonScores, error) {
	var s lessonScores
	if len(a.Evidence) < 2 || len(a.Evidence) > len(x.Events) || !slices.Contains(x.Conclusions, a.Conclusion) || !slices.Contains(x.Checks, a.Check) {
		return s, errors.New("cite at least two records, choose a conclusion and select a next check")
	}
	order := map[string]int{}
	for i, e := range x.Events {
		order[e.ID] = i
	}
	seen := map[string]bool{}
	last := -1
	s.Timeline = true
	for _, id := range a.Evidence {
		at, exists := order[id]
		if !exists || seen[id] {
			return lessonScores{}, errors.New("cite unique event IDs from this exercise")
		}
		seen[id] = true
		s.Timeline = s.Timeline && at > last
		last = at
	}
	s.Evidence = len(key.Evidence) == len(a.Evidence)
	for _, id := range key.Evidence {
		s.Evidence = s.Evidence && seen[id]
	}
	s.Uncertainty = a.Conclusion == x.Conclusions[key.Conclusion]
	s.Next = a.Check == x.Checks[key.Check]
	return s, nil
}

func labelMetrics(tx *sql.Tx, rows []model.Event, labels map[string]bool) (map[string]labelCounts, error) {
	var a, b string
	if err := tx.QueryRow("SELECT a,b FROM spaces WHERE w=?", Demo).Scan(&a, &b); err != nil {
		return nil, err
	}
	out := map[string]labelCounts{}
	for name, text := range map[string]string{"A": a, "B": b} {
		rule, err := detect.Parse(text)
		if err != nil {
			return nil, err
		}
		// The evaluator receives only telemetry. Labels apply to its completed output.
		evaluation := evaluate(rule, rows)
		var counts labelCounts
		for id, positive := range labels {
			trace, ok := evaluation.Traces[id]
			if !ok {
				return nil, errors.New("labeled evidence unavailable")
			}
			switch {
			case positive && trace.Match:
				counts.TP++
			case positive:
				counts.FN++
			case trace.Match:
				counts.FP++
			}
		}
		out[name] = counts
	}
	return out, nil
}
