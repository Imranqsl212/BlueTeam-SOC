package servicesignals

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

func TestCatalogEachDetectorHasReviewGuidance(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Catalog() {
		if seen[r.ID] || r.ID == "" || r.Revision != Revision || len(r.Required) == 0 || r.Severity == "" ||
			r.GroupBy == "" || r.Condition == "" || r.Reason == "" || r.Next == "" || r.Positive == "" || r.Negative == "" || r.Late == "" {
			t.Fatalf("missing guidance or duplicate ID: %+v", r)
		}
		seen[r.ID] = true
		fromCase, ok := Definition(r.ID)
		if !ok || !reflect.DeepEqual(r, fromCase) {
			t.Fatal("inconsistent catalog", r.ID)
		}
		r.Required[0] = "changed"
		if again, _ := Definition(r.ID); again.Required[0] == "changed" {
			t.Fatal("shared catalog")
		}
	}
	if _, ok := Definition("other"); ok || len(seen) != 10 || !seen[Availability] || !seen[FileReview] {
		t.Fatal(seen)
	}
}

func TestCloudExplicitUnconfirmedWriteOnly(t *testing.T) {
	change := func(at int, source string, read any, outcome, ref, action string) model.Event {
		return fact(at, "cloud_management", source, map[string]any{"read_only": read, "action": action, "outcome": outcome, "resource_ref": ref})
	}
	neg := []model.Event{
		change(1, "cloud", nil, "unconfirmed", "x", "Edit"),
		change(2, "cloud", "false", "unconfirmed", "x", "Edit"),
		change(3, "cloud", true, "unconfirmed", "x", "Edit"),
		change(4, "cloud", false, "error_reported", "x", "Edit"),
		change(5, "cloud", false, "unconfirmed", "", "Edit"),
		change(6, "cloud", false, "unconfirmed", "x", ""),
		change(7, "cloud", false, "", "x", "Edit"),
	}
	if f := Evaluate(scope, neg); len(f) != 0 {
		t.Fatal(f)
	}
	e := append(neg, change(9, "cloud", false, "unconfirmed", "x", "Edit"), change(8, "cloud", false, "unconfirmed", "x", "Edit"),
		change(1, "cloud-2", false, "unconfirmed", "x", "Edit"), change(2, "cloud-2", false, "unconfirmed", "x", "Update"))
	a := Evaluate(scope, e)
	slices.Reverse(e)
	if len(a) != 3 || !reflect.DeepEqual(a, Evaluate(scope, e)) {
		t.Fatal(a)
	}
	for _, f := range a {
		if f.Subject == "cloud/x/Edit" && f.Trigger != "cloud-009" || f.Confidence != "requested" || !strings.Contains(f.Reason, "unconfirmed") ||
			f.Severity != "medium" || f.Rule != CloudChange || !f.Active {
			t.Fatal(f)
		}
	}
}

func TestRestartsSeparateSourceDeduplicateAndRespectEdges(t *testing.T) {
	r := func(at int, source, ref string) model.Event {
		return fact(at, "container_restart", source, map[string]any{"container_ref": ref, "action": "restart"})
	}
	e := []model.Event{r(1, "docker", "a"), r(2, "docker", "a"), r(2, "docker", "a"), r(3, "docker", "b"),
		r(3, "docker-2", "a"), r(5, "docker", ""), r(61, "docker", "a"), r(123, "docker", "a")}
	if fs := Evaluate(scope, e); len(fs) > 0 {
		t.Fatal("matched after 60 s or duplicated an id", fs)
	}
	e = append(e, r(60, "docker", "a"))
	fs := Evaluate(scope, e)
	slices.Reverse(e)
	if len(fs) != 1 || !reflect.DeepEqual(fs, Evaluate(scope, e)) {
		t.Fatal(fs)
	}
	f := fs[0]
	if f.Rule != ContainerRestarts || f.Subject != "docker/a" || f.Count != 3 || !slices.Equal(f.Evidence, []string{"docker-002", "docker-060", "docker-061"}) || f.Trigger != "docker-061" || !f.Active {
		t.Fatal(f)
	}
}

func TestServiceFailureAndStart(t *testing.T) {
	stopped := fact(2, "service_failed", "node", map[string]any{"unit": "api.service"})
	f := Evaluate(scope, []model.Event{stopped})
	if len(f) != 1 || !f[0].Active || f[0].Rule != Stopped || !strings.Contains(f[0].Reason, "failure") {
		t.Fatal(f)
	}
	f = Evaluate(scope, []model.Event{fact(3, "service_start", "node", map[string]any{"unit": "api.service"}), stopped})
	if len(f) != 1 || f[0].Active || !f[0].Conclusive {
		t.Fatal(f)
	}
}

func TestTrainingCannotCompleteOrObscureOrdinaryRequest(t *testing.T) {
	p, a := httpHalf(1, "nginx", "", 401, 4), httpHalf(1, "app", "denied", 401, 3)
	ep, ea := httpHalf(1, "nginx", "", 401, 5), httpHalf(1, "app", "denied", 401, 6)
	ep.ID, ea.ID = "training-proxy", "training-app"
	ep.Attrs["source_id"], ea.Attrs["source_id"] = "example-nginx", "example-app"
	p.Attrs["decision"] = "REJECTED_DRY_RUN"
	paired := serviceinput.Correlate([]model.Event{p, ea})
	if len(paired) != 2 || paired[0].Confidence == "paired" || paired[1].Confidence == "paired" {
		t.Fatal(paired)
	}
	both := serviceinput.Correlate([]model.Event{a, ea, p, ep})
	report, _ := Summarize(both, origin, origin.Add(time.Minute), "", 1)
	if report.Paired != 2 || report.Requests != 2 || report.TrainingRequests != 1 || report.Denied != 2 ||
		!reflect.DeepEqual(report.ByDecision, map[string]int{"REJECTED_DRY_RUN": 1}) {
		t.Fatal(both, report)
	}
}
