package serviceinbox

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLocalReadinessNoticesAreScopedAndSurviveRestart(t *testing.T) {
	checkLocalNotices(t, "availability_failed", []string{
		"Two consecutive local application checks did not confirm readiness. Public availability is unknown.",
		"The local application confirmed readiness again. Public availability is unknown.",
	})
}

func TestFileReviewNoticesAreScopedAndSurviveRestart(t *testing.T) {
	checkLocalNotices(t, "file_review", []string{
		"A monitored file needs review. Check the release and file access with the service owner.",
		"A later file observation matched the approved digest. Review the case before closure.",
	})
}

func checkLocalNotices(t *testing.T, rule string, titles []string) {
	t.Helper()
	box := fixture(t)
	for i, kind := range []string{"incident", "recovery"} {
		id := key(100 + i)
		row := map[string]any{
			"version": 1, "delivery_id": id, "workspace": "svc-site", "service": "site", "receiver": "duty",
			"kind": kind, "severity": []string{"medium", "low"}[i], "case_id": "case-" + strings.Repeat("a", 24),
			"rule": rule, "route": "", "created_at": epoch.Format(time.RFC3339Nano), "summary": titles[i],
		}
		for field, value := range map[string]string{"route": "/healthz", "severity": "high", "reason": "timeout", "summary": titles[1-i], "file_label": "release", "sha256": strings.Repeat("a", 64), "path": "/fixture"} {
			previous, present := row[field]
			row[field] = value
			data, err := json.Marshal(row)
			must(t, err)
			if accepted, err := box.Accept(id, data); !errors.Is(err, ErrMessage) || accepted {
				t.Fatal("unexpected local detail accepted", rule, field, err)
			}
			if present {
				row[field] = previous
			} else {
				delete(row, field)
			}
		}
		data, err := json.Marshal(row)
		must(t, err)
		if accepted, err := box.Accept(id, data); err != nil || !accepted {
			t.Fatal("missing local notice", rule, kind, err)
		}
	}
	reopened, err := Open(box.dir)
	must(t, err)
	state, entries, err := reopened.List(2, false)
	must(t, err)
	if state.Unread != 2 || len(entries) != 2 || entries[0].Kind != "recovery" || entries[1].Kind != "incident" {
		t.Fatal("incomplete notice history")
	}
	for i, entry := range entries {
		if !strings.Contains(entry.Text, titles[1-i]) || strings.Contains(entry.Text, "Route ") ||
			strings.Contains(entry.Text, "/healthz") || strings.Contains(entry.Text, "timeout") {
			t.Fatal(entry)
		}
	}
}
