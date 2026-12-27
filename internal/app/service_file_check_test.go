package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
)

// Use signed enrollment and actual mTLS receipts, but supply only original
// synthetic records to the receiver. No filesystem watcher is run.
func TestFleetFileReviewFromConsentThroughRecovery(t *testing.T) {
	const w = serviceTestSpace
	f := startFleetLab(t, t.TempDir())
	id := f.enroll(fleet.Spec{Alias: "file-node", OS: "linux", Arch: "amd64", Profile: "custom"})
	b := integrityBinding(id.Device)
	check := b.Fleet.FileCheck
	cfg := serviceConfig{Workspaces: []string{w}, Inputs: []fileBinding{b},
		Receivers: []serviceReceiver{{Workspace: w, Service: "shop", ID: "duty", Port: 53670, Channel: "webhook"}}}
	config := filepath.Join(t.TempDir(), "fleet-site.json")
	projectionCheck(t, os.WriteFile(config, []byte(encode(cfg)), 0600))
	projectionCheck(t, f.store.ConfigureServices(t.Context(), config, "lite", false, nil))
	api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
	base := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
	seq := 1
	f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealthAt(id.Device, seq, "disabled", base))
	input := obj{"id": b.Source, "resource": b.Resource, "format": "linux", "mode": "live", "trusted_request_id": false}
	api.call(w, connectPath, connectionRequest(true, connectionInput("logs"), input), 400, nil)
	checkConnectionState(t, f.store, w, 0, 0)
	input["confirm_file_label"] = check.Label
	api.call(w, connectPath, connectionRequest(true, input), 200, nil)
	api.call(w, dutyPath+"/configure", noticeOption(true, "medium"), 200, nil)
	fileRow := func(sec int, result string) json.RawMessage {
		seq++
		kind, digest := "file_integrity_change", check.ExpectedSHA256
		switch result {
		case "different":
			digest = hash("alternate-release")
		case "unavailable":
			kind, digest = "file_integrity_error", ""
		case "match":
		default:
			t.Fatal(result)
		}
		at := base.Add(time.Duration(sec)*time.Second - time.Duration(seq)*time.Millisecond)
		return syntheticIntegrityRow(id.Device, at, seq, kind, serviceIntegrityPath, digest)
	}
	publish := func(rows ...json.RawMessage) storedSource {
		t.Helper()
		f.send(id, fleet.Receipt{Accepted: len(rows)}, nil, rows...)
		return pollBoundFleet(t, f.store, b, len(rows))
	}
	checkFile := func(sec int, result string) {
		t.Helper()
		v := api.readerState(b.Source)
		if v.FileLabel != check.Label || v.FileIntegrity != result || v.FileObservedAt != serviceStamp(base.Add(time.Duration(sec)*time.Second)) {
			t.Fatalf("unexpected result %s recorded at %s", v.FileIntegrity, v.FileObservedAt)
		}
	}
	// The first match must survive a late, older difference even when
	// there is no old case to consult.
	publish(fileRow(3, "match"), fileRow(2, "different"))
	checkFile(3, "match")
	if len(api.readerIssues()) != 0 {
		t.Fatal("late result opened a case")
	}
	missed := fileRow(4, "unavailable")
	publish(missed)
	f.send(id, fleet.Receipt{Duplicates: 1}, nil, missed)
	pollBoundFleet(t, f.store, b, 0)
	checkFile(4, "unavailable")
	opened := api.readerIssues()
	if len(opened) != 1 || opened[0].Rule != servicesignals.FileReview || opened[0].Subject != b.Source+"/"+check.Label ||
		opened[0].Status != "open" || opened[0].Case.Version != 1 || opened[0].Count != 1 {
		t.Fatal("missing file review", opened)
	}
	issue := opened[0]
	const note = "Confirm the staged release"
	saved := inferenceRequest(t.Context(), api.h, w, http.MethodPatch, "cases/"+issue.ID, "", obj{"version": issue.Case.Version, "note": note})
	if saved.Code != 200 {
		t.Fatal("cannot save note", saved.Code)
	}
	publish(fileRow(5, "unavailable"))
	checkFile(5, "unavailable")
	if got := api.readerIssues(); len(got) != 1 || got[0].ID != issue.ID || got[0].Case.Version != 2 {
		t.Fatal("a repeated read error revised the case", got)
	}
	// A newer heartbeat, a clock outlier and a simultaneous match all
	// leave the most recent real difference active.
	publish(fileRow(6, "different"), fileRow(6, "match"))
	seq++
	publish(serviceFleetHealthAt(id.Device, seq, "disabled", base.Add(12*time.Second)))
	publish(fileRow(7200, "match"))
	checkFile(6, "different")
	changed := api.readerIssues()
	if len(changed) != 1 || changed[0].ID != issue.ID || changed[0].Status != "open" || changed[0].Count != 2 ||
		!strings.Contains(changed[0].Reason, "differs") || changed[0].Case.Version != 3 {
		t.Fatal("an error or tie masked a difference", changed)
	}
	publish(fileRow(7, "match"), fileRow(6, "different"))
	checkFile(7, "match")
	after := api.readerIssues()
	if len(after) != 1 || after[0].ID != issue.ID || after[0].Status != "recovered" || after[0].Count != 2 ||
		after[0].Case.Version != 4 || after[0].Case.Disposition != "open" || !slices.Equal(after[0].Case.Notes, []string{note}) ||
		!slices.Equal(after[0].Case.EventIDs, changed[0].Case.EventIDs) {
		t.Fatal("recovery lost the incident or changed the human decision", after)
	}
	var q servicenotify.Snapshot
	raw := api.call(w, dutyPath, nil, 200, &q)
	if q.Pending != 2 || len(q.Deliveries) != 2 || q.Deliveries[0].Kind == q.Deliveries[1].Kind || strings.Contains(raw, check.Label) {
		t.Fatal("wrong notification count or file label in delivery history")
	}
	var evidence struct{ Events []struct{ TS time.Time } }
	raw = api.call(w, "services/shop/events?kind=file_check&source_id="+b.Source, nil, 200, &evidence)
	// All nine observations remain searchable, including the clock outlier.
	// Only the eight observations within the window can affect the reader.
	if len(evidence.Events) != 9 {
		t.Fatal("expected full file receipt history", len(evidence.Events))
	}
	if !evidence.Events[0].TS.Equal(base.Add(2*time.Hour)) || !evidence.Events[1].TS.Equal(base.Add(7*time.Second)) {
		t.Fatal("unexpected observation times", evidence.Events[:2])
	}
	if strings.Contains(raw, check.ExpectedSHA256) || strings.Contains(raw, serviceIntegrityPath) ||
		strings.Contains(raw, check.PathSHA256) || strings.Contains(raw, "OMIT") {
		t.Fatal("file properties included in the service history")
	}
	// A new difference can open a separate review after recovery.
	publish(fileRow(8, "different"))
	if issues := api.readerIssues(); len(issues) != 2 || issues[0].Status != "open" || issues[0].ID == issue.ID {
		t.Fatal("a new episode did not get an independent case", issues)
	}
}

func TestFileConsentIsExclusiveToTheSelectedSource(t *testing.T) {
	f := serviceFixture(t)
	f.setup(serviceTestSpace)
	for _, label := range []any{nil, "", "release", true} {
		bad := obj{"id": "file", "resource": "node", "mode": "import", "format": "linux", "confirm_file_label": label}
		f.call(serviceTestSpace, connectPath, connectionRequest(false, bad), 400, nil)
	}
	checkConnectionState(t, f.s, serviceTestSpace, 1, 0)
}

// Verify the original journal and the minimized service journal separately.
// Restart both ends of the connection between decisions and exercise a
// temporary gap in the two independent workspace grants.
func TestFleetFileReviewTeamRestartAndRevocation(t *testing.T) {
	p := newProjectionLab(t)
	p.tokens["outgoing"] = hash(uid())
	const w = serviceTestSpace
	var device fleet.Identity
	var binding fileBinding
	var prior storedSource
	var incidentID string
	if !t.Run("enrollment", func(t *testing.T) {
		f := startPairFleet(t, p, nil, true)
		device = f.enroll(fleet.Spec{Alias: "release-node", OS: "linux", Arch: "amd64", Profile: "custom"})
		f.send(device, fleet.Receipt{Accepted: 1}, nil, fleetRow(device.Device, 1, "connection_test", nil))
		binding = integrityBinding(device.Device)
		binding.Fleet.Admin = outgoingTransferAdmin
	}) {
		return
	}
	check := binding.Fleet.FileCheck
	base := time.Now().UTC().Add(-10 * time.Second)
	alternate := hash("test-green")
	post := func(f *fleetLab, data obj, want int) {
		f.t.Helper()
		r := f.request("admin", "POST", connectPath, data)
		r.Header.Set("X-Workspace", w)
		f.expect(r, want, nil)
	}
	issues := func(f *fleetLab) []serviceIncident {
		f.t.Helper()
		var d serviceDetail
		r := f.request("admin", "GET", "services/shop", nil)
		r.Header.Set("X-Workspace", w)
		f.expect(r, 200, &d)
		return d.Cases
	}
	inspect := func(t *testing.T, f *fleetLab, n int) {
		t.Helper()
		rows := verifyPairJournal(t, f.store, w, n)
		for _, r := range rows {
			s := string(r.Raw)
			for _, secret := range []string{device.Device.ID, serviceIntegrityPath, check.ExpectedSHA256, check.PathSHA256, alternate, "OMIT", `"path"`, `"sha256"`} {
				if strings.Contains(s, secret) {
					t.Fatal("private Fleet property in service journal")
				}
			}
			if !strings.Contains(s, `"file_label":"release_marker"`) || !strings.Contains(s, `"kind":"file_check"`) {
				t.Fatal("wrong service observation")
			}
		}
	}
	if !t.Run("review", func(t *testing.T) {
		f := startPairFleet(t, p, []fileBinding{binding}, true)
		input := obj{"id": binding.Source, "mode": "live", "format": "linux", "resource": binding.Resource, "trusted_request_id": false}
		post(f, connectionRequest(true, input), 400)
		checkConnectionState(t, f.store, w, 0, 0)
		input["confirm_file_label"] = check.Label
		post(f, connectionRequest(true, input), 200)
		changed := syntheticIntegrityRow(device.Device, base, 2, "file_integrity_change", serviceIntegrityPath, alternate)
		f.send(device, fleet.Receipt{Accepted: 1}, nil, changed)
		prior = pollBoundFleet(t, f.store, binding, 1)
		got := issues(f)
		if len(got) != 1 || got[0].Rule != servicesignals.FileReview || got[0].Status != "open" || prior.FileIntegrity != "different" {
			t.Fatal("the approved Fleet receipt did not open one file case")
		}
		incidentID = got[0].ID
		inspect(t, f, 1)
	}) {
		return
	}
	t.Run("restart", func(t *testing.T) {
		f := startPairFleet(t, p, []fileBinding{binding}, true)
		if next := pollBoundFleet(t, f.store, binding, 0); next.FileIntegrity != "different" || next.FileObservedAt != prior.FileObservedAt || next.checkpoint != prior.checkpoint {
			t.Fatal("file status or reader position changed on restart")
		}
		changePairGrant(f, fleetTestSpace, "revoked")
		restored := syntheticIntegrityRow(device.Device, base, 3, "file_integrity_observation", serviceIntegrityPath, check.ExpectedSHA256)
		f.send(device, fleet.Receipt{Accepted: 1}, nil, restored)
		held := pollBoundFleet(t, f.store, binding, 0)
		if held.Reason != "fleet_access_denied" || held.FileIntegrity != "different" || held.checkpoint != prior.checkpoint {
			t.Fatal("the service read a file result after revocation")
		}
		inspect(t, f, 1)
		changePairGrant(f, fleetTestSpace, "admin")
		resumed := pollBoundFleet(t, f.store, binding, 1)
		got := issues(f)
		if resumed.FileIntegrity != "match" || len(got) != 1 || got[0].ID != incidentID || got[0].Status != "recovered" ||
			got[0].Case.Disposition != "open" {
			t.Fatal("failed to reconcile the same issue after restoration")
		}
		inspect(t, f, 2)
		f.send(device, fleet.Receipt{Duplicates: 1}, nil, restored)
		pollBoundFleet(t, f.store, binding, 0)
		inspect(t, f, 2)
		verifyPairJournal(t, f.store, fleetTestSpace, 3)
	})
}
