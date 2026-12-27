package app

import (
	"bluesoc/internal/ingest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceExportBindingFiltersAndMinimization(t *testing.T) {
	const space = serviceTestSpace
	f := serviceFixture(t)
	f.setup(space, "docker", "cloudtrail")
	f.setup("svc-shadow", "docker", "cloudtrail")
	for format, n := range map[string]int{"docker": 5, "cloudtrail": 3} {
		data, err := os.ReadFile(filepath.Join("..", "serviceinput", "testdata", format+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{space, "svc-shadow"} {
			var answer ingest.Summary
			path := "services/shop/sources/" + format + "/import"
			f.call(w, path, obj{"data": string(data)}, 200, &answer)
			if answer.Accepted != n || answer.Invalid != 0 {
				t.Fatal(format, answer)
			}
			f.call(w, path, obj{"data": string(data)}, 200, &answer)
			if answer.Duplicates != n || answer.Accepted != 0 {
				t.Fatal("unstable export key", answer)
			}
		}
	}
	const logs = "services/shop/events?"
	for _, test := range []struct {
		filter, ref string
		count       int
	}{
		{"source_id=cloudtrail&region=us-east-1&action=GetRole", "actor_ref", 2},
		{"action=UpdateRole&kind=cloud_management", "resource_ref", 3},
		{"source_id=docker&action=die", "container_ref", 5},
	} {
		var page servicePage
		f.call(space, logs+test.filter, nil, 200, &page)
		if len(page.Events) == 0 {
			t.Fatal(test.filter)
		}
		ref, _ := page.Events[0].Attrs[test.ref].(string)
		if len(ref) != 32 {
			t.Fatal("missing resource alias", test.ref)
		}
		path := logs + test.ref + "=" + ref
		body := f.call(space, path, nil, 200, &page)
		if len(page.Events) != test.count {
			t.Fatal(test.filter, len(page.Events))
		}
		for _, field := range []string{"AROATEST", "arn:aws", "00112233", "example\"", "AIDATEST"} {
			if strings.Contains(body, field) {
				t.Fatal("retained external identity")
			}
		}
		f.call("svc-shadow", path, nil, 200, &page)
		if len(page.Events) != 0 {
			t.Fatal("identifier followed across workspaces")
		}
	}
}
