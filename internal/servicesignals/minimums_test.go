package servicesignals

import (
	"bluesoc/internal/model"
	"testing"
)

func TestMinimumsNeverLowerBaseOrDisableLatencyAndRecovery(t *testing.T) {
	for _, m := range []Minimums{{3, 3}, {4, 2}, {21, 3}, {20, 21}, {0, 0}} {
		if m.Valid() {
			t.Fatal(m)
		}
	}
	for _, m := range []Minimums{StandardMinimums(), {4, 20}, {20, 3}, {20, 20}} {
		if !m.Valid() {
			t.Fatal(m)
		}
	}
	var refusal, server, slow, normal []model.Event
	for i := 0; i < 8; i++ {
		for _, source := range []string{"nginx", "app"} {
			status, auth := 200, "success"
			if i < 6 {
				status, auth = 401, "denied"
			}
			refusal = append(refusal, httpHalf(i, source, auth, status, 18))
			if i < 3 {
				status = 503
			} else {
				status = 200
			}
			server = append(server, httpHalf(i, source, "", status, 15))
			slow = append(slow, httpHalf(i, source, "", 200, 60), httpHalf(62+i, source, "", 200, 1300))
			normal = append(normal, httpHalf(i, source, "success", 200, 35))
		}
	}
	eval := func(s Scope, rows []model.Event, rule string) Finding {
		t.Helper()
		for _, v := range Evaluate(s, rows) {
			if v.Rule == rule {
				return v
			}
		}
		t.Fatal("no finding", rule)
		return Finding{}
	}
	raised := scope
	raised.Minimums = Minimums{7, 5}
	raised.Profile = "second"
	for k, rows := range map[string][]model.Event{AuthDenials: refusal, APIErrors: server} {
		before, after := eval(scope, rows, k), eval(raised, rows, k)
		if !before.Active || after.Active || after.Conclusive || after.Minimum <= before.Minimum || after.Profile != "second" || before.Profile != "" {
			t.Fatal(k, before, after)
		}
		recovered := eval(raised, normal, k)
		if recovered.Active || !recovered.Conclusive {
			t.Fatal(recovered)
		}
	}
	if r := eval(raised, slow, APIErrors); !r.Active {
		t.Fatal("latency branch was silenced")
	}
}
