package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
)

// Exercise the reviewed-file contract through the manual service API, the
// rule engine and both directions of the evidence link. No producer is live.
func TestServiceExportReviewCases(t *testing.T) {
	const w = serviceTestSpace
	const base = "services/shop/"
	f := serviceFixture(t)
	f.setup(w, "docker", "cloudtrail")
	f.setup("svc-separate")
	f.call(w, base+"sources", sourceDefinition{
		ID: "docker-logs", Format: "docker", Mode: "import", Resource: "test-app",
	}, 200, nil)
	put := func(sourceID, source string, refs []byte, accepted, replayed, conflicts int) {
		t.Helper()
		format := sourceID
		if sourceID == "docker-logs" {
			format = "docker"
		}
		review, page, err := serviceinput.PrepareExport(format, []byte(source), refs)
		if err != nil || review.Rows != accepted+replayed+conflicts {
			t.Fatal("unexpected review", review, err)
		}
		var sum ingest.Summary
		f.call(w, base+"sources/"+sourceID+"/import", obj{"data": string(page)}, 200, &sum)
		if sum.Accepted != accepted || sum.Duplicates != replayed || sum.Conflicts != conflicts || sum.Invalid != 0 {
			t.Fatal("unexpected import", sum)
		}
	}
	cases := func(want int) []serviceIncident {
		t.Helper()
		var page casePage
		f.call(w, base+"cases?scope=service", nil, 200, &page)
		if page.Total != want || len(page.Cases) != want || page.Next != "" {
			t.Fatal("case count", page.Total, want)
		}
		return page.Cases
	}
	at := time.Date(2026, 3, 10, 11, 0, 0, 0, time.UTC)
	const principal = "AROATEST0000000000001"
	const arn = "arn:aws:iam::000000000000:role/example"
	refs := []byte(encode(obj{"principal_ids": []string{principal}, "resource_arns": []string{arn}}))
	cloud := func(n int) obj {
		return obj{
			"eventTime":    at.Add(time.Duration(n) * time.Second).Format(time.RFC3339Nano),
			"eventID":      fmt.Sprintf("07f46df8-e647-47fe-b001-%012d", n),
			"eventVersion": "1.10", "eventCategory": "Management", "eventSource": "iam.amazonaws.com",
			"eventName": "UpdateRole", "awsRegion": "us-east-1", "readOnly": false,
			"userIdentity": obj{"type": "AssumedRole", "principalId": principal + ":OMIT"},
			"resources":    []obj{{"ARN": arn}},
		}
	}
	// Enriching the same ID later is a conflict. It cannot rewrite the
	// original minimized snapshot or silently create a retroactive case.
	put("cloudtrail", encode(cloud(1)), nil, 1, 0, 0)
	put("cloudtrail", encode(cloud(1)), refs, 0, 0, 1)
	read, failed, many, unknown := cloud(2), cloud(3), cloud(4), cloud(5)
	read["readOnly"] = true
	failed["errorCode"] = "OMIT"
	many["resources"] = []obj{{"ARN": arn}, {"ARN": "arn:aws:iam::000000000000:role/other"}}
	delete(unknown, "readOnly")
	put("cloudtrail", encode(obj{"Records": []obj{read, failed, many, unknown}}), refs, 4, 0, 0)
	cases(0)
	write := encode(cloud(6))
	put("cloudtrail", write, refs, 1, 0, 0)
	issue := cases(1)[0]
	if issue.Rule != servicesignals.CloudChange || issue.Count != 1 || issue.Confidence != "requested" ||
		issue.Case == nil || len(issue.Case.EventIDs) != 1 {
		t.Fatal("expected one unconfirmed write for the selected resource")
	}

	// The second restart arrives late. The other container, a repeated
	// first observation and a normal start must not satisfy the threshold.
	first, other := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	when := at.Add(20 * time.Second)
	docker := func(id, action string, n int64) string {
		return encode(obj{
			"Type": "container", "Action": action, "timeNano": when.UnixNano() + n,
			"Actor": obj{"ID": id, "Attributes": obj{"name": "OMIT"}},
		})
	}
	batch := strings.Join([]string{
		docker(first, "restart", 0), docker(other, "restart", 7), docker(first, "restart", 2),
		docker(first, "start", 4), docker(first, "restart", 0),
	}, "\n")
	put("docker", batch, nil, 4, 1, 0)
	cases(1)
	late := docker(first, "restart", 1)
	put("docker", late, nil, 1, 0, 0)
	// The exporter attributes two lines explicitly. Sharing a file, a
	// resource and a nearby timestamp cannot attribute the third line.
	var logs []string
	for i, id := range []string{first, other, ""} {
		record := obj{
			"time":   when.Add(time.Duration(8+i) * time.Nanosecond).Format(time.RFC3339Nano),
			"stream": "stdout", "log": `{"level":"info","message":"OMIT"}`,
		}
		if id != "" {
			record["container_id"] = id
		}
		logs = append(logs, encode(record))
	}
	put("docker-logs", strings.Join(logs, "\n"), nil, 3, 0, 0)
	before := cases(2)
	put("cloudtrail", write, refs, 0, 1, 0)
	put("docker", batch+"\n"+late, nil, 0, 6, 0)
	after := cases(2)
	if encode(before) != encode(after) {
		t.Fatal("replay changed a case")
	}

	var events servicePage
	body := f.call(w, base+"events", nil, 200, &events)
	if len(events.Events) != 14 {
		t.Fatal("unexpected number of distinct observations", len(events.Events))
	}
	byTime := map[string]string{}
	var resource, actor, container string
	for _, e := range events.Events {
		byTime[e.TS] = e.ID
		if e.TS == at.Add(6*time.Second).Format(time.RFC3339Nano) {
			resource, _ = e.Attrs["resource_ref"].(string)
			actor, _ = e.Attrs["actor_ref"].(string)
			if e.Attrs["outcome"] != "unconfirmed" {
				t.Fatal("assumed a successful cloud change")
			}
		}
		if e.TS == when.Format(time.RFC3339Nano) {
			container, _ = e.Attrs["container_ref"].(string)
		}
	}
	if len(resource) != 32 || len(actor) != 32 || len(container) != 32 {
		t.Fatal("missing scoped references")
	}
	var logPage, paired servicePage
	f.call(w, base+"events?source_id=docker-logs", nil, 200, &logPage)
	f.call(w, base+"events?container_ref="+container, nil, 200, &paired)
	if len(logPage.Events) != 3 || len(paired.Events) != 5 ||
		logPage.Events[0].Attrs["container_ref"] != nil ||
		logPage.Events[1].Attrs["container_ref"] == nil || logPage.Events[1].Attrs["container_ref"] == container ||
		logPage.Events[2].Attrs["container_ref"] != container || paired.Events[0].ID != logPage.Events[2].ID {
		t.Fatal("ambiguous Docker log attribution across files")
	}
	for _, private := range []string{first, other, principal, arn, "OMIT", "07f46df8-e647"} {
		if strings.Contains(body+encode(after), private) {
			t.Fatal("event or case exposed an external identifier")
		}
	}
	expected := map[string][]string{
		"cloudtrail/" + resource + "/UpdateRole": {byTime[at.Add(6*time.Second).Format(time.RFC3339Nano)]},
		"docker/" + container: {
			byTime[when.Format(time.RFC3339Nano)],
			byTime[when.Add(time.Nanosecond).Format(time.RFC3339Nano)],
			byTime[when.Add(2*time.Nanosecond).Format(time.RFC3339Nano)],
		},
	}
	for _, item := range after {
		ids, ok := expected[item.Subject]
		if !ok || item.Example || item.Status != "open" || item.Severity != "medium" || item.Case == nil ||
			item.Count != len(ids) || !slices.Equal(item.Case.EventIDs, ids) {
			t.Fatal("case evidence differs from reviewed observations")
		}
		delete(expected, item.Subject)
		if len(ids) == 3 && (item.Rule != servicesignals.ContainerRestarts || item.Confidence != "observed") {
			t.Fatal("expected observed restarts")
		}
		for _, id := range ids {
			var related casePage
			f.call(w, base+"cases?event_id="+id, nil, 200, &related)
			if related.Total != 1 || len(related.Cases) != 1 || related.Cases[0].ID != item.ID {
				t.Fatal("missing or unrelated linked case")
			}
			f.call("svc-separate", base+"cases?event_id="+id, nil, 404, nil)
		}
	}
}
