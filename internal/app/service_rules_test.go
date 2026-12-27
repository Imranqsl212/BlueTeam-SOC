package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/serviceexample"
	"bluesoc/internal/servicesignals"
)

const shopRules = "services/shop/rules"

func (f *serviceTest) currentProfile() serviceProfile {
	f.t.Helper()
	var r struct {
		Tuning serviceProfile
		Rules  []servicesignals.Rule
	}
	f.call(serviceTestSpace, shopRules, nil, 200, &r)
	if len(r.Rules) != 10 || !r.Tuning.Valid() || len(r.Tuning.Revision) != 64 {
		f.t.Fatal(r.Tuning)
	}
	return r.Tuning
}

func (f *serviceTest) compareRules(profile serviceProfile, d, e int) serviceComparison {
	f.t.Helper()
	var got serviceComparison
	f.call(serviceTestSpace, shopRules+"/preview", obj{"min_denied": d, "min_errors": e, "revision": profile.Revision}, 200, &got)
	if got.Denied != d || got.Errors != e || got.Revision != profile.Revision || got.Expires == "" || len(got.ID) != 24 {
		f.t.Fatal(got)
	}
	return got
}

func confirmMinimums(preview serviceComparison) obj {
	return obj{"confirm": true, "preview_id": preview.ID, "revision": preview.Revision, "min_denied": preview.Denied, "min_errors": preview.Errors}
}

func TestServiceRulesChangeFutureTrafficAndRetainReview(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "nginx", "app")
	a := f.currentProfile()
	if a.Minimums != servicesignals.StandardMinimums() || a.Changed != "" || !a.CanChange {
		t.Fatal(a)
	}
	end := time.Now().UTC().Truncate(time.Second).Add(-12 * time.Minute)
	f.importSamples(w, "shop", serviceexample.Scenario(end), "app", "nginx")
	read := func() serviceDetail {
		var result serviceDetail
		f.call(w, "services/shop", nil, 200, &result)
		return result
	}
	d := read()
	if len(d.Cases) != 1 {
		t.Fatal(d.Cases)
	}
	original := d.Cases[0]
	saved := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+original.ID, "", obj{"version": original.Case.Version, "note": "Keep this decision"})
	if saved.Code != 200 {
		t.Fatal(saved.Code)
	}
	review := f.compareRules(a, 7, 5)
	if review.Observations != 20 || review.Truncated || len(review.Rows) != 4 {
		t.Fatal(review)
	}
	hit := false
	for _, r := range review.Rows {
		if r.Rule == servicesignals.AuthDenials && r.Route == "/api/login" {
			hit = r.Before && !r.After && r.Requests == 8 && r.Reason == "raised_minimum" && !r.Training
		}
	}
	if !hit {
		t.Fatal(review.Rows)
	}
	f.call(w, shopRules+"/apply", confirmMinimums(review), 200, nil)
	b := f.currentProfile()
	if b.Denied != 7 || b.Errors != 5 || b.Revision == a.Revision || b.Actor != "local" {
		t.Fatal(b)
	}
	f.call(w, shopRules+"/apply", confirmMinimums(review), 409, nil)
	f.importSamples(w, "shop", serviceexample.Scenario(end.Add(3*time.Minute)), "nginx", "app")
	d = read()
	if len(d.Cases) != 1 || d.Cases[0].Case.Version != original.Case.Version+1 || d.Cases[0].Case.Alerts[0].RuleDigest != original.Case.Alerts[0].RuleDigest ||
		!slices.Equal(d.Cases[0].Case.EventIDs, original.Case.EventIDs) || !slices.Equal(d.Cases[0].Case.Notes, []string{"Keep this decision"}) {
		t.Fatal(d.Cases)
	}
	f.importSamples(w, "shop", serviceexample.Control(end.Add(6*time.Minute)), "app", "nginx")
	d = read()
	if len(d.Cases) != 1 || d.Cases[0].Status != "recovered" {
		t.Fatal("new observations required for recovery", d.Cases)
	}
	restore := f.compareRules(b, 4, 3)
	f.call(w, shopRules+"/apply", confirmMinimums(restore), 200, nil)
	a2 := f.currentProfile()
	if a2.Revision == a.Revision || a2.Minimums != a.Minimums {
		t.Fatal(a, a2)
	}
	f.call(w, shopRules+"/apply", confirmMinimums(review), 409, nil)
	f.importSamples(w, "shop", serviceexample.Scenario(end.Add(9*time.Minute)), "nginx", "app")
	d = read()
	if len(d.Cases) != 2 || d.Cases[0].Status != "open" || d.Cases[0].Profile != a2.Revision || d.Cases[0].Minimum != 4 || d.Cases[1].ID != original.ID ||
		!slices.Equal(d.Cases[1].Case.Notes, []string{"Keep this decision"}) || d.Cases[0].Case.Alerts[0].RuleDigest == original.Case.Alerts[0].RuleDigest {
		t.Fatal(d.Cases)
	}
	var count int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_history WHERE w=? AND action='rules_changed'", w).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestServiceRulesBoundReviewGrantAndExpiry(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w)
	f.setup("svc-second")
	a := f.currentProfile()
	for _, req := range []obj{{}, {"revision": a.Revision, "min_denied": 3, "min_errors": 3}, {"revision": a.Revision, "min_denied": 4, "min_errors": 21},
		{"revision": a.Revision, "min_denied": 8, "min_errors": 3.2}, {"revision": a.Revision, "min_denied": 5, "min_errors": 5, "route": "/api/login"},
		{"revision": a.Revision, "min_denied": 4, "min_errors": 3}} {
		f.call(w, shopRules+"/preview", req, 400, nil)
	}
	one := f.compareRules(a, 5, 4)
	two := f.compareRules(a, 5, 4)
	if one.ID == two.ID || two.Observations != 0 || len(two.Rows) != 0 {
		t.Fatal(one, two)
	}
	f.call(w, shopRules+"/apply", confirmMinimums(one), 409, nil)
	f.call("svc-second", shopRules+"/apply", confirmMinimums(two), 409, nil)
	no := confirmMinimums(two)
	no["confirm"] = false
	f.call(w, shopRules+"/apply", no, 400, nil)
	changed := confirmMinimums(two)
	changed["min_errors"] = 7
	f.call(w, shopRules+"/apply", changed, 409, nil)
	var stored string
	if err := f.s.DB.QueryRow("SELECT token_hash FROM service_rule_reviews WHERE w=?", w).Scan(&stored); err != nil || strings.Contains(stored, two.ID) {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec("UPDATE service_rule_reviews SET expires=? WHERE w=?", serviceStamp(time.Now().Add(-time.Minute)), w); err != nil {
		t.Fatal(err)
	}
	f.call(w, shopRules+"/apply", confirmMinimums(two), 409, nil)
	three := f.compareRules(a, 6, 4)
	viewer, admin := hash(uid()), hash(uid())
	policy := filepath.Join(t.TempDir(), "roles.json")
	if err := os.WriteFile(policy, []byte(encode([]obj{
		{"id": "viewer", "role": "viewer", "token_sha256": hash(viewer), "workspaces": []string{w}},
		{"id": "other", "role": "admin", "token_sha256": hash(admin), "workspaces": []string{w}},
	})), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := access.Load(policy)
	if err != nil {
		t.Fatal(err)
	}
	h := p.Wrap(f.h)
	read := inferenceRequest(t.Context(), h, w, http.MethodGet, shopRules, viewer, nil)
	if read.Code != 200 || !strings.Contains(read.Body.String(), `"can_change":false`) {
		t.Fatal(read.Code)
	}
	for _, v := range []struct {
		token  string
		status int
	}{{viewer, 403}, {admin, 409}} {
		got := inferenceRequest(t.Context(), h, w, http.MethodPost, shopRules+"/apply", v.token, confirmMinimums(three))
		if got.Code != v.status {
			t.Fatal(got.Code, v.status)
		}
	}
	if f.currentProfile() != a {
		t.Fatal("profile changed without confirmation")
	}
}

func TestServiceRulesKeepTrainingFixedAndPendingActionStable(t *testing.T) {
	f, _, issue := controlFixture(t)
	a := f.currentProfile()
	preview := f.compareRules(a, 7, 5)
	found := false
	for _, r := range preview.Rows {
		if r.Training && r.Rule == servicesignals.AuthDenials && r.Route == "/api/login" {
			found = r.Before && r.After && r.Reason == "training"
		}
	}
	if !found {
		t.Fatal(preview.Rows)
	}
	p := f.proposeProtection(issue.ID)
	if f.currentProfile().CanChange {
		t.Fatal("allowed noise settings while an action was pending")
	}
	f.call(serviceTestSpace, shopRules+"/apply", confirmMinimums(preview), 409, nil)
	f.call(serviceTestSpace, shopProtection+"/cancel", confirmService(p), 200, nil)
	f.call(serviceTestSpace, shopRules+"/apply", confirmMinimums(preview), 200, nil)
	if err := f.s.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.currentProfile(); got.Denied != 7 || got.Errors != 5 || !got.CanChange {
		t.Fatal(got)
	}
}
