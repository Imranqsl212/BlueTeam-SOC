package serviceinput_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"bluesoc/internal/serviceinput"
)

const (
	sampleRID    = "0123456789abcdef0123456789abcdef"
	sampleField  = `"request_id":"` + sampleRID + `",`
	sampleAt     = "2026-03-10T11:01:09Z"
	sampleKeys   = `"ts":"` + sampleAt + `",` + sampleField + `"method":"GET","route":"/api/orders","status":200`
	sampleNginx  = `{"id":"edge-OMIT",` + sampleKeys + `,"request_time":0.024,"private":"OMIT"}` + "\n"
	sampleApp    = `{"id":"app-OMIT",` + sampleKeys + `,"latency_ms":18,"private":"OMIT"}` + "\n"
	sampleDeploy = `{"ts":"` + sampleAt + `","id":"deploy-OMIT","kind":"deploy"}` + "\n"
)

func reviewPair(t *testing.T, nginx, app string, trust bool, next string) serviceinput.PairReview {
	t.Helper()
	a, b := []byte(nginx), []byte(app)
	r, err := serviceinput.ReviewPair(a, b, []string{"/api/orders", "/api/login"}, trust)
	if err != nil || r.TrustGateway != trust || r.Next.Code != next || r.Next.Guidance == "" {
		t.Fatalf("unexpected review %+v, %v", r, err)
	}
	if string(a) != nginx || string(b) != app {
		t.Fatal("sample bytes changed")
	}
	report, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{sampleRID, "OMIT", sampleAt, "/api/", "latency_ms", "request_time"} {
		if bytes.Contains(report, []byte(v)) {
			t.Fatal("a source field appeared in the review")
		}
	}
	// Each accepted HTTP record has exactly one outcome. The method and
	// route details can both describe a single disagreement.
	total := r.Reused + r.AppOnly + r.NginxOnly + 2*(r.Paired+r.DifferentRequest+r.ClockGap+r.Rejected)
	for _, s := range []serviceinput.PairSample{r.Nginx, r.App} {
		if s.Rows != s.HTTP+s.Deploy+s.Duplicates+s.Conflicts+s.Invalid {
			t.Fatalf("inconsistent sample counts %+v", s)
		}
		total += s.MissingID + s.IgnoredID
	}
	if total != r.Nginx.HTTP+r.App.HTTP {
		t.Fatalf("projections do not partition the inputs: %+v", r)
	}
	return r
}

func TestPairReviewTrust(t *testing.T) {
	untrusted := reviewPair(t, sampleNginx, sampleApp, false, "verify_gateway")
	if untrusted.Paired != 0 || untrusted.Counted != 1 || untrusted.Nginx.IgnoredID != 1 || untrusted.App.IgnoredID != 1 {
		t.Fatal(untrusted)
	}
	bad := strings.ReplaceAll(sampleApp, sampleRID, "OMIT")
	if reviewPair(t, sampleNginx, bad, false, "verify_gateway") != untrusted {
		t.Fatal("untrusted ID content affected the report")
	}
	trusted := reviewPair(t, sampleNginx, bad, true, "verify_id_format")
	if trusted.App.BadID != 1 || trusted.App.Invalid != 1 || trusted.NginxOnly != 1 || trusted.App.HTTP != 0 {
		t.Fatal(trusted)
	}
	missing := strings.ReplaceAll(sampleApp, sampleField, "")
	oneSide := reviewPair(t, sampleNginx, missing, true, "export_request_id")
	if oneSide.App.MissingID != 1 || oneSide.NginxOnly != 1 || oneSide.Counted != 1 || oneSide.Paired != 0 {
		t.Fatal(oneSide)
	}
	different := strings.ReplaceAll(sampleApp, sampleRID, strings.Repeat("b", 32))
	unmatched := reviewPair(t, sampleNginx, different, true, "compare_samples")
	if unmatched.NginxOnly != 1 || unmatched.AppOnly != 1 || unmatched.Paired != 0 || unmatched.Counted != 2 {
		t.Fatal("different IDs were inferred to be the same request")
	}
	onlyDeploy := reviewPair(t, sampleNginx, sampleDeploy, true, "check_sample")
	if onlyDeploy.App.Deploy != 1 || onlyDeploy.App.MissingID != 0 || onlyDeploy.App.HTTP != 0 {
		t.Fatal(onlyDeploy)
	}
}

func TestPairReviewDisagreements(t *testing.T) {
	method := strings.ReplaceAll(sampleApp, "GET", "POST")
	other := strings.ReplaceAll(sampleApp, "orders", "login")
	both := strings.ReplaceAll(other, "GET", "POST")
	for _, tc := range []struct {
		line, next    string
		method, route int
	}{
		{method, "compare_methods", 1, 0},
		{other, "compare_routes", 0, 1},
		{both, "compare_routes", 1, 1},
	} {
		r := reviewPair(t, sampleNginx, tc.line, true, tc.next)
		if r.DifferentRequest != 1 || r.DifferentMethod != tc.method || r.DifferentRoute != tc.route || r.Paired != 0 || r.Counted != 1 {
			t.Fatal(r)
		}
	}
	for _, clock := range []string{"10:56:09+00:00", "11:06:09Z", "13:01:09+02:00"} {
		app := strings.ReplaceAll(sampleApp, "11:01:09Z", clock)
		if reviewPair(t, sampleNginx, app, true, "review_registration").Paired != 1 {
			t.Fatal("in-range clock rejected")
		}
	}
	for _, clock := range []string{"10:56:08.999999999Z", "11:06:09.000000001Z"} {
		app := strings.ReplaceAll(sampleApp, "11:01:09Z", clock)
		if reviewPair(t, sampleNginx, app, true, "check_clocks").ClockGap != 1 {
			t.Fatal("out-of-range clock accepted")
		}
	}
	rejected := strings.ReplaceAll(sampleNginx, `"status":200`, `"status":429,"decision":"REJECTED"`)
	if reviewPair(t, rejected, sampleApp, true, "check_rejections").Rejected != 1 {
		t.Fatal("joined a rejected request")
	}
	denied := strings.NewReplacer("edge-OMIT", "edge-two", sampleRID, strings.Repeat("e", 32)).Replace(rejected)
	r := reviewPair(t, sampleNginx+denied, sampleApp, true, "review_registration")
	if r.Paired != 1 || r.NginxOnly != 1 || r.RejectedOnly != 1 || r.Counted != 2 {
		t.Fatal(r)
	}
	reused := sampleApp + strings.ReplaceAll(sampleApp, "app-OMIT", "app-two")
	r = reviewPair(t, sampleNginx, reused, true, "check_reuse")
	if r.Reused != 3 || r.Paired != 0 || r.Counted != 1 {
		t.Fatal(r)
	}
}

func TestPairReviewFirstObservation(t *testing.T) {
	fixture := func(format string) string { return strings.Join(rows(t, format), "\r\n") + "\r\n" }
	r := reviewPair(t, fixture("nginx"), fixture("app"), true, "review_registration")
	if r.Paired != 2 || r.Counted != 2 || r.Nginx.Rows != 2 || r.App.Rows != 3 || r.App.Deploy != 1 {
		t.Fatal(r)
	}
	same := strings.ReplaceAll(sampleApp, `"private":"OMIT"`, `"ignored":"OMIT"`)
	changed := strings.ReplaceAll(sampleApp, "orders", "login")
	r = reviewPair(t, sampleNginx, sampleApp+same+changed, true, "verify_event_ids")
	if r.App.Duplicates != 1 || r.App.Conflicts != 1 || r.Paired != 1 || r.DifferentRequest != 0 {
		t.Fatal(r)
	}
	r = reviewPair(t, sampleNginx, changed+same+sampleApp, true, "verify_event_ids")
	if r.App.Duplicates != 0 || r.App.Conflicts != 2 || r.Paired != 0 || r.DifferentRoute != 1 {
		t.Fatal(r)
	}
	malformed := strings.ReplaceAll(sampleApp, `"status":200`, `"status":200,"Status":500`)
	r = reviewPair(t, sampleNginx, malformed+sampleApp, true, "review_format")
	if r.Paired != 1 || r.App.Invalid != 1 || r.App.Conflicts != 0 {
		t.Fatal(r)
	}
	raw := strings.ReplaceAll(sampleApp, "orders", "orders?name=OMIT")
	r = reviewPair(t, sampleNginx, raw, true, "review_routes")
	if r.App.Invalid != 1 || r.App.OutsideRoutes != 1 || r.DifferentRoute != 0 || r.Paired != 0 {
		t.Fatal(r)
	}
}

func TestPairReviewBounds(t *testing.T) {
	const limit = serviceinput.MaxRowBytes
	padded := strings.Repeat(" ", limit+1-len(sampleNginx)) + sampleNginx
	if reviewPair(t, padded, sampleApp, true, "review_registration").Paired != 1 {
		t.Fatal("exact row limit rejected")
	}
	full := strings.Repeat(padded[1:], 16)
	if len(full) != serviceinput.MaxPairBytes || reviewPair(t, full, sampleApp, true, "review_registration").Nginx.Duplicates != 15 {
		t.Fatal("exact file limit rejected")
	}
	if reviewPair(t, strings.Repeat(sampleNginx, 500), sampleApp, true, "review_registration").Nginx.Duplicates != 499 {
		t.Fatal("exact line limit rejected")
	}
	valid := []string{"/api/orders"}
	var max []string
	for i := range 32 {
		max = append(max, fmt.Sprintf("/item/%d", i))
	}
	if serviceinput.ValidatePairRoutes(max) != nil {
		t.Fatal("32 templates rejected")
	}
	for _, tc := range []struct {
		first, second string
		routes        []string
	}{
		{"", sampleApp, valid}, {sampleNginx, sampleNginx, valid},
		{" " + padded, sampleApp, valid}, {" " + full, sampleApp, valid},
		{sampleNginx, strings.Repeat(sampleApp, 501), valid},
		{sampleNginx, strings.TrimSuffix(sampleApp, "\n"), valid},
		{sampleNginx + "\n", sampleApp, valid},
		{sampleNginx, sampleApp + "{OMIT}\n", valid},
		{sampleNginx, sampleApp, nil}, {sampleNginx, sampleApp, []string{"/OMIT?x=1"}},
		{sampleNginx, sampleApp, []string{"/api/orders", "/api/orders"}},
		{sampleNginx, sampleApp, append(max, "/too-many")},
	} {
		r, err := serviceinput.ReviewPair([]byte(tc.first), []byte(tc.second), tc.routes, true)
		if err == nil || strings.Contains(err.Error(), "OMIT") || r != (serviceinput.PairReview{}) {
			t.Fatal("invalid request produced a report or disclosed a value")
		}
	}
}
