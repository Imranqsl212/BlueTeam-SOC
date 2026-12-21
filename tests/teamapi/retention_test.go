package teamapi_test

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bluesoc/internal/team"
)

func TestTeamAdminRetention(t *testing.T) {
	primary, other := pools(t)
	s := node(t, filepath.Join(t.TempDir(), "evidence.db"), seed(t))
	path := "team/retention"
	journal := "team/audit?stream=retention"
	api{s.Handler("127.0.0.1", nil)}.call(t, "", demo, "POST", path, object{}, 404)
	p := policy(t, "")
	check(t, s.EnableTeam(t.Context(), primary, p))
	client := api{p.Wrap(s.Handler("127.0.0.1", nil))}
	q := object{"keep_days": 90, "keep_latest": 2}
	for _, actor := range []string{"editor", "reader", "reviewer"} {
		client.call(t, actor, demo, "POST", path, q, 403)
		client.call(t, actor, demo, "GET", journal, nil, 403)
	}
	client.call(t, "admin", "other", "POST", path, q, 403)
	for _, raw := range []string{
		`{"keep_days":90,"keep_days":30,"keep_latest":2}`,
		`{"keep_days":90,"keep_latest":2,"CONFIRM":""}`,
		`{"keep_days":90,"keep_latest":2,"cutoff":null}`,
		`{"keep_days":90,"keep_latest":2,"operator":"fake"}`,
		`{"keep_days":90,"keep_latest":2}{}`,
		strings.Repeat(" ", 4096) + `{"keep_days":90,"keep_latest":2}`,
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://127.0.0.1/api/v1/"+path, strings.NewReader(raw))
		r.Header.Set("X-Workspace", demo)
		r.Header.Set("Authorization", "Bearer "+digest("admin"))
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		client.handler.ServeHTTP(rec, r)
		if rec.Code != 400 {
			t.Fatalf("ambiguous request status %d", rec.Code)
		}
	}
	query := func(b object) team.RetentionResult {
		var result team.RetentionResult
		data := client.call(t, "admin", demo, "POST", path, b, 200)
		if strings.Contains(string(data), "private text") {
			t.Fatal("note leaked to preview")
		}
		check(t, json.Unmarshal(data, &result))
		return result
	}
	events := func() []team.AuditEntry {
		var page team.AuditPage
		check(t, json.Unmarshal(client.call(t, "admin", demo, "GET", journal, nil, 200), &page))
		return page.Entries
	}
	if result := query(q); result.Applied || result.Eligible != 0 || len(events()) != 0 {
		t.Fatal("new workspace has cleanup activity")
	}
	c := client.state(t, "editor").Cases[0]
	route := "cases/" + c.ID
	for i := 1; i <= 5; i++ {
		client.call(t, "editor", demo, "PATCH", route, object{"version": i, "note": "private text"}, 200)
	}
	if result := query(q); result.Eligible != 0 {
		t.Fatal("fresh decisions selected")
	}
	_, err := other.ExecContext(t.Context(), `UPDATE bluesoc_team.history SET at=clock_timestamp()-interval '120 days' WHERE workspace=$1`, demo)
	check(t, err)
	initial := client.state(t, "admin")
	preview := query(q)
	if preview.Applied || preview.Eligible != 3 || len(preview.Digest) != 64 || preview.Removed != 0 {
		t.Fatal("incorrect preview", preview)
	}
	apply := object{"keep_days": 90, "keep_latest": 2, "confirm": preview.Digest, "cutoff": preview.Cutoff}
	apply["keep_latest"] = 1
	client.call(t, "admin", demo, "POST", path, apply, 409)
	apply["keep_latest"] = 2
	client.call(t, "reader", demo, "POST", path, apply, 403)
	if len(events()) != 0 {
		t.Fatal("rejected plan wrote a receipt")
	}
	done := query(apply)
	if !done.Applied || done.Removed != 3 || done.Digest != preview.Digest {
		t.Fatal("wrong committed count")
	}
	client.call(t, "admin", demo, "POST", path, apply, 409)
	rows := events()
	if len(rows) != 1 || rows[0].Operator != "admin" || rows[0].Removed != 3 || rows[0].Digest != preview.Digest || rows[0].Cutoff != preview.Cutoff {
		t.Fatal("incorrect retention audit")
	}
	if !reflect.DeepEqual(client.state(t, "admin"), initial) {
		t.Fatal("cleanup changed active case state")
	}
	var history []team.Change
	check(t, json.Unmarshal(client.call(t, "reader", demo, "GET", route+"/history", nil, 200), &history))
	if len(history) != 2 || history[0].Version != 5 || history[1].Version != 6 {
		t.Fatal("latest revisions lost")
	}
	if next := query(q); next.Eligible != 0 {
		t.Fatal("preview was not recomputed")
	}
}
