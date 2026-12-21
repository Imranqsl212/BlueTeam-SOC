package teamapi_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/team"
)

const grantsPath = "team/grants"
const grantsStream = "team/audit?stream=grants"

// A and B have independent SQLite snapshots and connection pools. Only
// A's policy knows the promoted workspace. Both share the demo assignments.
func grantNodes(t *testing.T) (api, api, *sql.DB, string) {
	t.Helper()
	main, other := pools(t)
	data := seed(t)
	dir := t.TempDir()
	first := node(t, filepath.Join(dir, "main.db"), data)
	local := api{first.Handler("127.0.0.1", nil)}
	local.call(t, "", demo, "GET", grantsPath, nil, 404)
	var review struct{ Snapshot, Digest string }
	check(t, json.Unmarshal(local.call(t, "", demo, "POST", "revisions", object{"rule": data.B}, 200), &review))
	var promoted struct{ Workspace string }
	check(t, json.Unmarshal(local.call(t, "", demo, "POST", "revisions", object{
		"rule": data.B, "activate": true, "snapshot": review.Snapshot,
	}, 200, review.Digest), &promoted))
	if !strings.HasPrefix(promoted.Workspace, "local-") {
		t.Fatal("missing comparison workspace")
	}
	p := policy(t, promoted.Workspace)
	check(t, first.EnableTeam(t.Context(), main, p))
	second := node(t, filepath.Join(dir, "replica.db"), data)
	p2 := policy(t, "")
	check(t, second.EnableTeam(t.Context(), other, p2))
	return api{p.Wrap(first.Handler("127.0.0.1", nil))}, api{p2.Wrap(second.Handler("127.0.0.1", nil))}, other, promoted.Workspace
}

func grantMembers(t *testing.T, a api, w string) map[string]team.Member {
	t.Helper()
	var list []team.Member
	raw := a.call(t, "admin", w, "GET", grantsPath, nil, 200)
	check(t, json.Unmarshal(raw, &list))
	members := map[string]team.Member{}
	for i, m := range list {
		revision, err := strconv.ParseInt(m.Revision, 10, 64)
		if err != nil || revision < 0 || strconv.FormatInt(revision, 10) != m.Revision {
			t.Fatal("invalid grant revision")
		}
		if m.Actor == "" || i > 0 && list[i-1].Actor >= m.Actor {
			t.Fatal("expected unique sorted subjects")
		}
		if bytes.Contains(raw, []byte(digest(m.Actor))) || bytes.Contains(raw, []byte(digest(digest(m.Actor)))) || bytes.Contains(raw, []byte("token_sha256")) {
			t.Fatal("member response included authentication material")
		}
		members[m.Actor] = m
	}
	return members
}

func grantAudit(t *testing.T, a api, w, before string) team.AuditPage {
	t.Helper()
	path := grantsStream
	if before != "" {
		path += "&before=" + before
	}
	var page team.AuditPage
	check(t, json.Unmarshal(a.call(t, "admin", w, "GET", path, nil, 200), &page))
	if page.Entries == nil || len(page.Entries) > 25 {
		t.Fatal("expected bounded audit page")
	}
	for _, e := range page.Entries {
		if _, err := time.Parse(time.RFC3339Nano, e.At); err != nil || !strings.HasSuffix(e.At, "Z") || e.User == "" || e.Actor == "" || e.Operator == "" {
			t.Fatal("grant entry lacks UTC timestamp or attribution")
		}
	}
	return page
}

func grantChange(m team.Member, role, reason string) team.AccessChange {
	return team.AccessChange{Actor: m.Actor, Revision: m.Revision, Role: role, Reason: reason}
}

func commitGrant(t *testing.T, a api, w string, p team.AccessChange) team.Member {
	t.Helper()
	var m team.Member
	check(t, json.Unmarshal(a.call(t, "admin", w, "POST", grantsPath, p, 200), &m))
	want := p.Role
	if want == "revoked" {
		want = ""
	}
	if m.Actor != p.Actor || m.Role != want || m.Revision == "" || m.Revision == p.Revision {
		t.Fatal("unexpected committed membership")
	}
	return m
}

func TestGrantAuthorizationAndInput(t *testing.T) {
	a, b, db, other := grantNodes(t)
	list := grantMembers(t, a, demo)
	if len(list) != 5 || len(grantMembers(t, a, other)) != 3 || list["admin"].Role != "admin" {
		t.Fatal("local policy scope mismatch")
	}
	m := list["reader"]
	revoke := grantChange(m, "revoked", "training complete")
	for _, actor := range []string{"", "reader", "editor", "reviewer"} {
		status := 403
		if actor == "" {
			status = 401
		}
		a.call(t, actor, demo, "GET", grantsPath, nil, status)
		a.call(t, actor, demo, "GET", grantsStream, nil, status)
		a.call(t, actor, demo, "POST", grantsPath, revoke, status)
	}
	b.call(t, "admin", other, "GET", grantsPath, nil, 403)
	b.call(t, "admin", other, "GET", grantsStream, nil, 403)
	b.call(t, "admin", other, "POST", grantsPath, revoke, 403)
	for _, p := range []team.AccessChange{
		grantChange(list["admin"], "revoked", "self"),
		grantChange(m, "admin", "not permitted"),
		grantChange(m, "analyst", "policy mismatch"),
		{Actor: "absent", Role: "viewer", Revision: "0", Reason: "not in access policy"},
	} {
		a.call(t, "admin", demo, "POST", grantsPath, p, 403)
	}
	for _, reason := range []string{"", "  ", "line\nbreak", strings.Repeat("é", 257)} {
		a.call(t, "admin", demo, "POST", grantsPath, grantChange(m, "revoked", reason), 400)
	}
	for _, revision := range []string{"", "-1", "01", "9223372036854775808"} {
		bad := revoke
		bad.Revision = revision
		a.call(t, "admin", demo, "POST", grantsPath, bad, 400)
	}
	a.call(t, "admin", demo, "POST", grantsPath, grantChange(m, "viewer", "unchanged"), 400)
	for _, raw := range []string{
		`{"actor":"reader","role":"revoked","revision":"` + m.Revision + `"}`,
		`{"actor":"reader","role":"revoked","revision":"` + m.Revision + `","reason":"a","reason":"b"}`,
		`{"actor":"reader","role":"revoked","revision":"` + m.Revision + `","Reason":"a"}`,
		`{"actor":"reader","role":"revoked","revision":"` + m.Revision + `","reason":null}`,
		`{"actor":"reader","role":"revoked","revision":"` + m.Revision + `","reason":"a","operator":"reader"}`,
	} {
		a.call(t, "admin", demo, "POST", grantsPath, json.RawMessage(raw), 400)
	}
	a.call(t, "admin", demo, "POST", grantsPath+"?workspace="+other, revoke, 400)
	for _, q := range []string{
		"team/audit", "team/audit?stream=wrong",
		grantsStream + "&before=0", grantsStream + "&before=-1", grantsStream + "&before=01",
		grantsStream + "&before=9223372036854775808", grantsStream + "&before=2&before=3",
		grantsStream + "&stream=retention", grantsStream + "&workspace=" + other,
	} {
		a.call(t, "admin", demo, "GET", q, nil, 400)
	}
	if grantMembers(t, b, demo)["reader"] != m || len(grantAudit(t, a, demo, "").Entries) != len(list) {
		t.Fatal("invalid request affected grant state or journal")
	}
	changeGrant(t, db, `UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='admin' AND workspace=$1`, demo)
	a.call(t, "admin", demo, "GET", grantsPath, nil, 403)
	a.call(t, "admin", demo, "GET", grantsStream, nil, 403)
	a.call(t, "admin", demo, "POST", grantsPath, revoke, 403)
	a.call(t, "admin", other, "GET", grantsPath, nil, 200)
}

func TestGrantRoleDriftRevocationAndIsolation(t *testing.T) {
	a, b, db, other := grantNodes(t)
	initial := grantMembers(t, a, demo)["editor"]
	before := grantMembers(t, a, other)["editor"]
	if before.Revision == initial.Revision {
		t.Fatal("different workspace grants shared a revision")
	}
	changeGrant(t, db, `UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='editor' AND workspace=$1`, other)
	a.call(t, "editor", other, "GET", "state", nil, 403)
	current := grantMembers(t, a, other)["editor"]
	if current.Role != "viewer" || current.Policy != "analyst" || current.Revision == before.Revision {
		t.Fatal("role drift hidden")
	}
	a.call(t, "admin", other, "POST", grantsPath, grantChange(before, "analyst", "stale"), 409)
	corrected := commitGrant(t, a, other, grantChange(current, "analyst", " restore assignment "))
	a.call(t, "editor", other, "GET", "state", nil, 200)
	revoked := commitGrant(t, a, other, grantChange(corrected, "revoked", "end of shift"))
	a.call(t, "editor", other, "GET", "state", nil, 403)
	if denied := grantMembers(t, a, other)["editor"]; denied != revoked || denied.Role != "" || denied.Policy != "analyst" {
		t.Fatal("revoked subject lost current policy or revision")
	}
	a.call(t, "admin", other, "POST", grantsPath, grantChange(corrected, "analyst", "stale"), 409)
	restored := commitGrant(t, a, other, grantChange(revoked, "analyst", "new shift"))
	if grantMembers(t, a, other)["editor"] != restored {
		t.Fatal("restored assignment missing")
	}
	a.call(t, "editor", other, "GET", "state", nil, 200)
	// Same role as before the revoke. The old revision must remain stale.
	a.call(t, "admin", other, "POST", grantsPath, grantChange(corrected, "revoked", "expired request"), 409)
	journal := grantAudit(t, a, other, "").Entries
	if len(journal) != 7 {
		t.Fatal("rejected changes reached the audit log")
	}
	for i, want := range []struct{ id, action, old, newRole, reason string }{
		{restored.Revision, "grant", "", "analyst", "new shift"},
		{revoked.Revision, "revoke", "analyst", "", "end of shift"},
		{corrected.Revision, "change", "viewer", "analyst", "restore assignment"},
		{current.Revision, "change", "analyst", "viewer", ""},
	} {
		got := journal[i]
		actor := "admin"
		if i == 3 {
			actor = got.User
		}
		if got.ID != want.id || got.Actor != "editor" || got.Operator != actor || got.Action != want.action ||
			got.Old != want.old || got.New != want.newRole || got.Reason != want.reason {
			t.Fatalf("wrong grant audit ID, principal, role transition or reason at %d", i)
		}
	}
	if grantMembers(t, b, demo)["editor"] != initial || len(grantAudit(t, b, demo, "").Entries) != 5 {
		t.Fatal("grant change crossed workspace boundary")
	}
	b.call(t, "editor", demo, "GET", "state", nil, 200)
	// An orphaned grant can be removed. Its prior existence is no basis
	// for re-adding a subject missing from this workspace's local policy.
	changeGrant(t, db, `INSERT INTO bluesoc_team.grants(actor,workspace,role) VALUES('reader',$1,'viewer')`, other)
	orphan := grantMembers(t, a, other)["reader"]
	if orphan.Role != "viewer" || orphan.Policy != "" {
		t.Fatal("orphaned grant missing")
	}
	a.call(t, "reader", other, "GET", "state", nil, 403)
	removed := commitGrant(t, a, other, grantChange(orphan, "revoked", "orphan cleanup"))
	a.call(t, "admin", other, "POST", grantsPath, grantChange(removed, "viewer", "not allowed"), 403)
	if _, ok := grantMembers(t, a, other)["reader"]; ok {
		t.Fatal("removed orphan remains selectable")
	}
}

func TestGrantAuditCursor(t *testing.T) {
	a, b, db, other := grantNodes(t)
	first := grantAudit(t, a, demo, "")
	if len(first.Entries) != 5 || first.Next != "" {
		t.Fatal("unexpected initial scope")
	}
	var expected []string
	for _, e := range first.Entries {
		if e.Action != "seed" || e.Operator != e.User || e.Old != "" || e.New == "" {
			t.Fatal("incorrect seed attribution")
		}
		expected = append(expected, e.ID)
	}
	slices.Reverse(expected)
	// Use IDs beyond JavaScript's exact integer range to exercise text
	// revisions and cursors. This database and sequence belong to this test.
	if _, err := db.ExecContext(t.Context(), `SELECT setval(pg_get_serial_sequence('bluesoc_team.grant_audit','id'),9007199254740993,false)`); err != nil {
		t.Fatal("numeric-order fixture preparation failed")
	}
	m := grantMembers(t, a, demo)["reader"]
	for n := 1; n <= 46; n++ {
		role := "revoked"
		if n%2 == 0 {
			role = "viewer"
		}
		m = commitGrant(t, b, demo, grantChange(m, role, fmt.Sprintf("review %d", n)))
		if n == 1 && m.Revision != "9007199254740993" {
			t.Fatal("revision lost numeric precision")
		}
		expected = append(expected, m.Revision)
		if n == 20 {
			full := grantAudit(t, a, demo, "")
			if len(full.Entries) != 25 || full.Next != "" {
				t.Fatal("exactly 25 entries should have no next page")
			}
			changeGrant(t, db, `UPDATE bluesoc_team.grants SET role='viewer' WHERE actor='editor' AND workspace=$1`, other)
		}
	}
	slices.Reverse(expected)
	var got []string
	cursor := ""
	for i, size := range []int{25, 25, 1} {
		page := grantAudit(t, a, demo, cursor)
		if len(page.Entries) != size {
			t.Fatalf("incorrect page size at %d", i)
		}
		for _, e := range page.Entries {
			got = append(got, e.ID)
		}
		cursor = page.Next
		if i < 2 && cursor != page.Entries[size-1].ID || i == 2 && cursor != "" {
			t.Fatal("wrong continuation cursor")
		}
		if i == 0 {
			// A concurrent newer event must not shift older pages.
			commitGrant(t, b, demo, grantChange(m, "revoked", "after first page"))
		}
	}
	if !slices.Equal(got, expected) {
		t.Fatal("missing, reordered, duplicated or cross-workspace audit revision")
	}
	empty := grantAudit(t, b, demo, got[len(got)-1])
	if empty.Next != "" || len(empty.Entries) != 0 {
		t.Fatal("cursor is not exclusive")
	}
}

func TestGrantConcurrentWriters(t *testing.T) {
	a, b, _, _ := grantNodes(t)
	m := grantMembers(t, a, demo)["reader"]
	if grantMembers(t, b, demo)["reader"] != m {
		t.Fatal("replicas disagree before write")
	}
	type result struct {
		status int
		reason string
		body   []byte
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for i, client := range []api{a, b} {
		reason := fmt.Sprintf("concurrent change %d", i)
		data, err := json.Marshal(grantChange(m, "revoked", reason))
		check(t, err)
		req := httptest.NewRequestWithContext(t.Context(), "POST", "http://127.0.0.1/api/v1/"+grantsPath, bytes.NewReader(data))
		req.Header.Set("X-Workspace", demo)
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+digest("admin"))
		go func() {
			rec := httptest.NewRecorder()
			<-start
			client.handler.ServeHTTP(rec, req)
			results <- result{rec.Code, reason, rec.Body.Bytes()}
		}()
	}
	close(start)
	win, conflict := <-results, <-results
	if conflict.status == 200 {
		win, conflict = conflict, win
	}
	if win.status != 200 || conflict.status != 409 {
		t.Fatalf("expected one successful mutation and one conflict, got %d and %d", win.status, conflict.status)
	}
	var updated team.Member
	check(t, json.Unmarshal(win.body, &updated))
	if updated.Role != "" || updated.Actor != m.Actor || updated.Revision == m.Revision {
		t.Fatal("missing winning grant change")
	}
	for _, client := range []api{a, b} {
		if grantMembers(t, client, demo)["reader"] != updated {
			t.Fatal("replica missed revocation")
		}
		entries := grantAudit(t, client, demo, "").Entries
		if len(entries) != 6 || entries[0].ID != updated.Revision || entries[0].Reason != win.reason ||
			entries[0].Action != "revoke" || entries[0].Old != "viewer" || entries[0].New != "" {
			t.Fatal("journal failed to isolate the winning grant change")
		}
		client.call(t, "reader", demo, "GET", "state", nil, 403)
	}
}
