package app

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/servicenotify"
)

const dutyPath = "services/shop/notifications"

func noticeOption(enabled bool, minimum string) obj {
	return obj{"enabled": enabled, "receiver": "duty", "min_severity": minimum}
}

func (f *serviceTest) planNotice(enabled bool, minimum string) noticePlan {
	f.t.Helper()
	var p noticePlan
	raw := f.call(serviceTestSpace, dutyPath+"/preview", noticeOption(enabled, minimum), 200, &p)
	lo, e1 := time.Parse(time.RFC3339Nano, p.From)
	hi, e2 := time.Parse(time.RFC3339Nano, p.To)
	if e1 != nil || e2 != nil || hi.Sub(lo) != 24*time.Hour-time.Nanosecond ||
		p.Service != "shop" || p.Workspace != serviceTestSpace || p.Proposed.Enabled != enabled || p.Proposed.MinSeverity != minimum ||
		p.Proposed.Receiver != "duty" || p.Current.Receiver != "duty" || p.Current.Channel != "webhook" ||
		len(p.Revision) != 64 || len(p.Rules) != 10 || p.Examples == nil || p.Capacity != 256 {
		f.t.Fatal("invalid route preview")
	}
	for _, v := range []string{`"port"`, `"binding"`, "control.sock", ".jsonl", "127.0.0.1", "test-annotation", "operation_id", "event_id", "request_id"} {
		if strings.Contains(raw, v) {
			f.t.Fatal("unexpected detail", v)
		}
	}
	return p
}

func (p noticePlan) saveRequest() obj {
	return obj{"enabled": p.Proposed.Enabled, "receiver": p.Proposed.Receiver, "min_severity": p.Proposed.MinSeverity, "revision": p.Revision}
}

func TestServiceNotificationPreviewIsReadOnlyAndNoBackfill(t *testing.T) {
	const w = serviceTestSpace
	f := liveFixture(t, "nginx", "app")
	counts := func() [4]int {
		var n [4]int
		projectionCheck(t, f.s.DB.QueryRow(`SELECT (SELECT count(*) FROM service_notify_outbox),
            (SELECT count(*) FROM service_notify_routes),(SELECT count(*) FROM service_history),(SELECT count(*) FROM audit)`).Scan(&n[0], &n[1], &n[2], &n[3]))
		return n
	}
	start := counts()
	high := f.planNotice(true, "high")
	if high.Current.Enabled || high.Reviewed != 0 || len(high.Examples) > 0 || high.Pending != 0 {
		t.Fatal("imaginary activity")
	}
	matches := 0
	for _, r := range high.Rules {
		if r.Eligible != (r.Severity == "high") {
			t.Fatal(r)
		}
		if r.Eligible {
			matches++
		}
	}
	if matches == 0 || matches >= len(high.Rules) || counts() != start {
		t.Fatal("preview mutated an empty service")
	}
	issue := f.incidentTraining()
	before := counts()
	p := f.planNotice(true, "high")
	if p.Revision != high.Revision || p.Reviewed != 1 || p.Eligible != 1 || p.Training != 1 || p.EligibleTraining != 1 || p.Truncated ||
		p.Examples[0].Case != issue.ID || !p.Examples[0].Eligible || p.Examples[0].Reason != "above_threshold" || p.Examples[0].Action != "opened" {
		t.Fatal("opening transition missing", p)
	}
	off := f.planNotice(false, "low")
	if off.Eligible != 0 || off.Examples[0].Reason != "paused" || counts() != before {
		t.Fatal("preview changed a disabled route")
	}
	var q servicenotify.Snapshot
	f.call(w, dutyPath+"/configure", p.saveRequest(), 200, &q)
	if q.Total != 0 || q.Pending != 0 || len(q.Routes) != 1 || q.Routes[0] != p.Proposed {
		t.Fatal("unexpected backfill")
	}
	f.call(w, dutyPath+"/configure", p.saveRequest(), 409, nil)
	var report serviceReport
	raw := f.call(w, shopReport, nil, 200, &report)
	if !slices.ContainsFunc(report.History, func(h actionEntry) bool { return h.Action == "notification_route" && h.Actor == "local" }) ||
		strings.Contains(raw, "duty") || strings.Contains(raw, p.Revision) {
		t.Fatal("incorrect route history")
	}
}

func TestServiceNotificationPreviewUsesTransitionSeverityAndRetainedIncident(t *testing.T) {
	const w = serviceTestSpace
	f := liveFixture(t, "nginx", "app")
	f.call(w, dutyPath+"/configure", noticeOption(true, "medium"), 200, nil)
	issue := f.incidentTraining()
	anchor := time.Now().UTC().Add(-time.Minute)
	insert := func(action, severity string, at time.Time) {
		t.Helper()
		_, err := f.s.DB.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
         VALUES(?,'shop',?,?,'service-rules',?,?)`, w, issue.ID, serviceStamp(at), action, encode(obj{"severity": severity, "reason": "test-annotation"}))
		projectionCheck(t, err)
	}
	insert("opened", "high", anchor.Add(-25*time.Hour))
	insert("opened", "high", anchor.Add(time.Hour))
	insert("updated", "high", anchor)
	insert("corrected", "low", anchor.Add(time.Second))
	insert("recovered", "low", anchor.Add(2*time.Second))
	insert("opened", "medium", anchor.Add(3*time.Second))
	p := f.planNotice(true, "high")
	if p.Reviewed != 5 || p.Eligible != 2 || p.Waiting != 1 || p.Pending != 1 || p.Sending != 0 || p.Training != 5 ||
		p.EligibleTraining != 2 || len(p.Examples) != 5 {
		t.Fatal(p)
	}
	for i, reason := range []string{"above_threshold", "below_threshold", "prior_incident", "update_only", "update_only"} {
		if p.Examples[i].Reason != reason {
			t.Fatal(i, p.Examples[i])
		}
	}
	_, err := f.s.DB.Exec("UPDATE service_notify_outbox SET status='failed',attempts=12 WHERE w=? AND case_id=?", w, issue.ID)
	projectionCheck(t, err)
	next := f.planNotice(true, "high")
	if next.Revision != p.Revision || next.Eligible != 1 || next.Examples[2].Reason != "no_prior_incident" || next.Waiting != 0 {
		t.Fatal("failed original forecast an eligible recovery")
	}
	for i := 0; i < 105; i++ {
		insert("updated", "high", anchor.Add(4*time.Second))
	}
	capped := f.planNotice(true, "high")
	if capped.Reviewed != 100 || len(capped.Examples) != 5 || capped.Eligible != 1 || !capped.Truncated {
		t.Fatal("history cap", capped)
	}
}

func TestServiceNotificationPreviewChecksExactRecipientAndCurrentSelection(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	const w = serviceTestSpace
	const configure = dutyPath + "/configure"
	f.setup("svc-separated")
	p := f.planNotice(true, "medium")
	f.call("svc-separated", dutyPath+"/preview", noticeOption(true, "medium"), 400, nil)
	f.call("svc-separated", configure, p.saveRequest(), 400, nil)
	changed := p.saveRequest()
	changed["enabled"] = false
	f.call(w, configure, changed, 409, nil)
	f.call(w, dutyPath+"/preview", p.saveRequest(), 400, nil)
	f.call(w, dutyPath+"/preview?other=1", noticeOption(true, "high"), 400, nil)
	for _, v := range []obj{
		noticeOption(true, "unknown"), {"min_severity": "high", "receiver": "duty"},
		{"enabled": false, "min_severity": "high", "receiver": "duty", "port": 1},
		{"enabled": true, "min_severity": "high", "receiver": "missing"},
	} {
		f.call(w, dutyPath+"/preview", v, 400, nil)
		f.call(w, configure, v, 400, nil)
	}
	for _, bad := range []string{"", strings.Repeat("x", 64), hash("x") + "0"} {
		changed := p.saveRequest()
		changed["revision"] = bad
		f.call(w, configure, changed, 400, nil)
	}
	f.s.services.Receivers[0].Port++
	f.call(w, configure, p.saveRequest(), 409, nil)
	q := f.planNotice(true, "medium")
	if q.Revision == p.Revision {
		t.Fatal("changed binding ignored")
	}
	f.s.noticeSession = uid()
	f.call(w, configure, q.saveRequest(), 409, nil)
	r := f.planNotice(true, "medium")
	f.call(w, configure, noticeOption(true, "low"), 200, nil)
	f.call(w, configure, noticeOption(false, "high"), 200, nil)
	f.call(w, configure, r.saveRequest(), 409, nil)
	fresh := f.planNotice(true, "medium")
	if fresh.Current != r.Current || fresh.Revision == r.Revision {
		t.Fatal("missed intervening changes")
	}
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		_, err := servicenotify.Test(tx, f.s.services.Receivers, w, "shop", "duty")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	pending := f.planNotice(true, "medium")
	if pending.Revision != fresh.Revision || pending.Pending != 1 || pending.Waiting != 0 {
		t.Fatal("test confused with case")
	}
	f.call(w, configure, fresh.saveRequest(), 200, nil)
}
func TestServiceNotificationTeamReviewChecksGrantAndOwner(t *testing.T) {
	env := serviceReviewFixture(t)
	const preview = dutyPath + "/preview"
	const save = dutyPath + "/configure"
	input := noticeOption(true, "high")
	review := func() noticePlan {
		t.Helper()
		var p noticePlan
		projectionCheck(t, json.Unmarshal(env.request("operator", preview, input, 200), &p))
		if p.Current.Enabled || !p.Proposed.Enabled || p.Pending != 0 || p.Reviewed != 0 {
			t.Fatal("incorrect initial settings")
		}
		return p
	}
	original := review()
	for _, other := range []string{"analyst", "approver", "viewer"} {
		env.request(other, preview, input, 403)
		env.request(other, save, original.saveRequest(), 403)
	}
	env.request("owner", save, original.saveRequest(), 409)
	env.grant("revoked")
	env.request("operator", preview, input, 403)
	env.request("operator", save, original.saveRequest(), 403)
	env.grant("admin")
	env.request("operator", save, original.saveRequest(), 409)
	current := review()
	if current.Revision == original.Revision {
		t.Fatal("same revision after role regrant")
	}
	env.request("operator", save, current.saveRequest(), 200)
	env.request("operator", save, current.saveRequest(), 409)
	var history, entries int
	projectionCheck(t, env.store.DB.QueryRow(`SELECT (SELECT count(*) FROM service_history WHERE action='notification_route' AND actor='operator'),
        (SELECT count(*) FROM service_notify_outbox)`).Scan(&history, &entries))
	if history != 1 || entries != 0 {
		t.Fatal("expected one configuration update and zero sends")
	}
}
