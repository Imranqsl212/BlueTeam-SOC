package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
	"bluesoc/internal/servicenotify"
)

func liveFixture(t *testing.T, formats ...string) *serviceTest {
	t.Helper()
	f := serviceFixture(t)
	root := t.TempDir()
	const w = serviceTestSpace
	cfg := serviceConfig{Workspaces: []string{w}, Lab: &serviceLab{Workspace: w, ShopPort: 53201, SecondPort: 53202, Socket: filepath.Join(root, "control.sock")},
		Receivers: []serviceReceiver{{Workspace: w, Service: "shop", ID: "duty", Port: 53432, Channel: "webhook"}}}
	for _, format := range formats {
		path := filepath.Join(root, format+".jsonl")
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		cfg.Inputs = append(cfg.Inputs, fileBinding{Workspace: w, Service: "shop", Environment: "production", Source: format, Format: format, Resource: format, Path: path})
	}
	path := filepath.Join(root, "config.json")
	if err := os.WriteFile(path, []byte(encode(cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ConfigureServices(t.Context(), path, "lite", true, nil); err != nil {
		t.Fatal(err)
	}
	f.call(w, "services", shopDefinition(), 200, nil)
	for _, b := range cfg.Inputs {
		f.call(w, "services/shop/sources", sourceDefinition{ID: b.Source, Format: b.Format, Mode: "live", Resource: b.Resource, TrustedRequestID: b.Format == "nginx" || b.Format == "app"}, 200, nil)
	}
	return f
}

func (f *serviceTest) follow(format string, rows []serviceexample.Sample, want int) {
	f.t.Helper()
	b, ok := f.s.services.binding(serviceTestSpace, "shop", format)
	if !ok {
		f.t.Fatal("unconfigured reader")
	}
	var buf bytes.Buffer
	for _, row := range rows {
		if row.Format == format {
			buf.Write(row.Row)
			buf.WriteByte('\n')
		}
	}
	if buf.Len() > 0 {
		file, err := os.OpenFile(b.Path, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			f.t.Fatal(err)
		}
		_, err = file.Write(buf.Bytes())
		if e := file.Close(); err != nil || e != nil {
			f.t.Fatal(err, e)
		}
	}
	if n, err := f.s.pollService(f.t.Context(), b); err != nil || n != want {
		f.t.Fatalf("%s read %d want %d with error %v", format, n, want, err)
	}
}

func (f *serviceTest) incidentTraining() serviceIncident {
	f.t.Helper()
	const w = serviceTestSpace
	traffic := serviceexample.Control(time.Now().Add(-time.Second))
	for _, format := range []string{"nginx", "app"} {
		f.follow(format, traffic, 20)
	}
	f.call(w, "services/shop/exercise", obj{"set": "incident"}, 200, nil)
	var d serviceDetail
	f.call(w, "services/shop", nil, 200, &d)
	if len(d.Cases) != 1 || d.Cases[0].Rule != "auth_denials" || !d.Cases[0].Example {
		f.t.Fatalf("training created %d cases", len(d.Cases))
	}
	return d.Cases[0]
}

func TestServiceTrainingUsesLivePairAndDedicatedEvidence(t *testing.T) {
	const w = serviceTestSpace
	standalone := serviceFixture(t)
	standalone.setup(w, "nginx", "app")
	standalone.call(w, "services/shop/exercise", obj{"set": "incident"}, 403, nil)
	f := liveFixture(t, "nginx", "app")
	const path = "services/shop/exercise"
	f.call(w, path, obj{"set": "unknown"}, 400, nil)
	f.call(w, path, obj{"set": "incident", "url": "invalid"}, 400, nil)
	f.call(w, path, obj{"set": "incident"}, 400, nil)
	traffic := serviceexample.Control(time.Now().UTC().Add(-time.Second))
	f.follow("app", traffic, 20)
	f.call(w, path, obj{"set": "incident"}, 400, nil)
	f.follow("nginx", traffic, 20)
	f.follow("nginx", nil, 0)
	f.follow("nginx", traffic, 0)
	f.call(w, "services/shop/sources", sourceDefinition{ID: "example-app", Format: "app", Resource: "test", Mode: "import"}, 400, nil)
	const notify = "services/shop/notifications"
	f.call(w, notify+"/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	var response struct{ Accepted, Duplicates int }
	f.call(w, path, obj{"set": "control"}, 200, &response)
	if response.Accepted != 40 {
		t.Fatal(response)
	}
	f.call(w, path, obj{"set": "control"}, 200, &response)
	if response.Accepted != 0 || response.Duplicates != 40 {
		t.Fatal("unstable retries", response)
	}
	var d serviceDetail
	f.call(w, "services/shop", nil, 200, &d)
	if len(d.Cases) != 0 || d.Traffic.Paired != 40 {
		t.Fatal("growth created an incident or observations were merged")
	}
	var queue servicenotify.Snapshot
	f.call(w, notify, nil, 200, &queue)
	if len(queue.Deliveries) > 0 {
		t.Fatal("control generated urgent notification")
	}
	f.call(w, path, obj{"set": "incident"}, 200, &response)
	if response.Accepted != 20 {
		t.Fatal(response)
	}
	f.call(w, path, obj{"set": "incident"}, 200, &response)
	if response.Accepted != 0 || response.Duplicates != 20 {
		t.Fatal("incident was appended twice")
	}
	f.call(w, "services/shop", nil, 200, &d)
	if len(d.Cases) != 1 || !d.Cases[0].Example || d.Cases[0].Count != 8 || d.Traffic.Paired != 50 || !strings.Contains(d.Cases[0].Reason, "Training") {
		t.Fatalf("cases %#v", d.Cases)
	}
	// The incident interval ends on the eighth sign-in. It includes one
	// earlier order, never the order one second after the last sign-in.
	if len(d.Cases[0].Case.EventIDs) != 18 {
		t.Fatalf("unexpected training scope, got %d items", len(d.Cases[0].Case.EventIDs))
	}
	for _, id := range d.Cases[0].Case.EventIDs {
		var source string
		if err := f.s.DB.QueryRow("SELECT iid FROM service_events WHERE w=? AND id=?", w, id).Scan(&source); err != nil || !reservedExample(source) {
			t.Fatal("live evidence entered training scope", err)
		}
	}
	f.call(w, notify, nil, 200, &queue)
	if len(queue.Deliveries) != 1 || queue.Pending != 1 || queue.Deliveries[0].CaseID != d.Cases[0].ID {
		t.Fatal(queue)
	}
	f.call(w, "services/shop/sources/example-app/import", obj{"data": "{}"}, 400, nil)
	f.call(w, "services/shop/sources/example-app/revoke", obj{}, 200, nil)
	f.call(w, path, obj{"set": "incident"}, 400, nil)
}

func TestExampleDoesNotCrossReplayBucket(t *testing.T) {
	midnight := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
	for i := range 301 {
		at := midnight.Add(time.Duration(i) * time.Second)
		end := exerciseEnd(at)
		if end.After(at) || !end.Truncate(5*time.Minute).Equal(end.Add(-9*time.Second-time.Millisecond).Truncate(5*time.Minute)) {
			t.Fatal("unexpected incident bounds", i, end)
		}
	}
}
