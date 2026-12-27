package app

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServiceCasesPagePriorityClosedFiltersAndStaleNavigation(t *testing.T) {
	const w = serviceTestSpace
	const path = "services/shop/cases"
	f := liveFixture(t, "app", "nginx")
	training := f.incidentTraining()
	f.call(w, "services/shop/sources", sourceDefinition{ID: "linux", Resource: "worker", Mode: "import", Format: "linux"}, 200, nil)
	now := time.Now().UTC().Truncate(time.Second)
	var lines []string
	for i := range 105 {
		unit := fmt.Sprintf("worker-%03d.service", i)
		e := obj{"id": fmt.Sprintf("example-%04d", i), "ts": serviceStamp(now.Add(-time.Duration(i%5) * time.Second)), "kind": "service_failed", "unit": unit}
		lines = append(lines, encode(e))
	}
	var answer struct{ Accepted int }
	f.call(w, "services/shop/sources/linux/import", obj{"data": strings.Join(lines, "\n") + "\n"}, 200, &answer)
	if answer.Accepted != 105 {
		t.Fatal(answer)
	}
	read := func(q string) casePage {
		t.Helper()
		var page casePage
		f.call(w, path+q, nil, 200, &page)
		return page
	}
	first := read("")
	if first.Total != 106 || len(first.Cases) != 50 || len(first.Next) != 64 {
		t.Fatal(first.Total, len(first.Cases), first.Next)
	}
	// The working set omits this historical case. Its reviewed evidence
	// must still lead back to it, including when every newer case is open.
	evidenceID := training.Case.EventIDs[0]
	var context servicePage
	f.call(w, "services/shop/events?context="+evidenceID, nil, 200, &context)
	if context.Related == nil || context.Related.Total != 1 || len(context.Related.IDs) != 1 || context.Related.IDs[0] != training.ID {
		t.Fatal("older case lost its evidence link")
	}
	if links := read("?scope=training&event_id=" + evidenceID); links.Total != 1 || len(links.Cases) != 1 || links.Cases[0].ID != training.ID {
		t.Fatal("wrong incident for older evidence")
	}
	if links := read("?scope=service&state=open&event_id=" + evidenceID); links.Total != 0 {
		t.Fatal("training case mixed with live scope")
	}
	f.call(w, path+"?cursor="+first.Next+"&event_id="+evidenceID, nil, 409, nil)
	second := read("?state=all&scope=all&cursor=" + first.Next)
	third := read("?cursor=" + second.Next)
	if len(second.Cases) != 50 || third.Next != "" || len(third.Cases) != 6 || third.Cases[5].ID != training.ID {
		t.Fatal("unexpected training position")
	}
	all := map[string]bool{}
	for _, page := range []casePage{first, second, third} {
		for _, c := range page.Cases {
			if all[c.ID] || c.Case == nil || c.Case.Workspace != w || c.Case.Host != "shop" || c.Case.ID != c.ID || c.Status != "open" {
				t.Fatal("case linkage", c.ID)
			}
			all[c.ID] = true
		}
	}
	if len(all) != 106 {
		t.Fatal(len(all))
	}
	var overview serviceDetail
	f.call(w, "services/shop", nil, 200, &overview)
	if len(overview.Cases) != 50 || overview.Service.OpenCases != 106 || overview.Cases[0].ID != first.Cases[0].ID {
		t.Fatal("inconsistent overview")
	}
	examples := read("?scope=training")
	if examples.Total != 1 || examples.Cases[0].ID != training.ID || examples.Next != "" {
		t.Fatal(examples)
	}
	if read("?scope=service&state=open").Total != 105 {
		t.Fatal("wrong open count")
	}
	for _, q := range []string{"?cursor=x", "?state=closed", "?scope=shop", "?state=open&state=all", "?workspace=svc-lab", "?scope="} {
		f.call(w, path+q, nil, 400, nil)
	}
	f.call(w, path+"?state=open&cursor="+first.Next, nil, 409, nil)
	f.setup("svc-separate")
	f.call("svc-separate", path+"?cursor="+first.Next, nil, 409, nil)
	issue := first.Cases[0]
	response := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+issue.ID, "", obj{"version": issue.Case.Version, "disposition": "closed"})
	if response.Code != 200 {
		t.Fatal(response.Code)
	}
	f.call(w, path+"?cursor="+first.Next, nil, 409, nil)
	if v := read("?state=open&scope=service"); v.Total != 104 || v.Cases[0].ID == issue.ID {
		t.Fatal(v.Total)
	}
	page := read("")
	if page.Cases[0].ID == issue.ID || page.Next == first.Next {
		t.Fatal("closed decision still first")
	}
}
