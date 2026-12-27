//go:build linux && bluesoc_service_lab && cgo && bluesoc_synthetic_file && bluesoc_service_file

package serviceinput_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

type checkedSource struct {
	ID, Status string
	Label      string    `json:"file_label"`
	Result     string    `json:"file_integrity"`
	Observed   time.Time `json:"file_observed_at"`
}

type checkedService struct {
	Service struct {
		Sources []checkedSource
		Open    int `json:"open_cases"`
	}
	Cases []struct {
		ID, Subject, Status, Rule, Severity string
		Case                                model.Case
	}
}

// Only the separate, isolated guest opts into the service comparison.
// The installed agent has exactly one synthetic marker and no system log.
func TestCustomServiceFile(t *testing.T) {
	requireGuest(t)
	if os.Getenv("CHECK_SERVICE_FILE") != "yes" || os.Getenv("CHECK_STORE") != "yes" ||
		os.Getenv("CHECK_CONTROL") != "no" || os.Getenv("CHECK_GUIDE") != "no" {
		t.Fatal("authorize only the separate service file exercise")
	}
	const space, source, label = "svc-control", "release_node", "release_marker"
	x, store, dir := installedJournal(t, "compare", controlSpace)
	device := x.enrollDevice(controlSpace, "custom")
	file := filepath.Join(t.TempDir(), "synthetic.marker")
	handle, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	x.must(err == nil, "cannot create the disposable marker")
	defer handle.Close()
	_, err = handle.WriteString(firstRecord)
	x.must(err == nil && handle.Sync() == nil, "cannot initialize the marker")

	type object = map[string]any
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	config, err := json.Marshal(object{"workspaces": []string{space}, "inputs": []object{{
		"workspace": space, "service": "shop", "environment": "lab", "source": source,
		"format": "linux", "resource": device.Alias, "fleet": object{
			"workspace": controlSpace, "device_id": device.ID,
			"file_check": object{"label": label, "path_sha256": digest(file), "expected_sha256": digest(firstRecord)},
		},
	}}})
	conf := filepath.Join(dir, "comparison.json")
	x.must(err == nil && os.WriteFile(conf, config, 0600) == nil &&
		store.ConfigureServices(t.Context(), conf, "lite", false, nil) == nil, "cannot select the synthetic comparison")

	private := []string{file, "synthetic.marker", "fixture-only-record", digest(file), digest(firstRecord), digest(nextRecord),
		controlSpace, device.ID, `"path"`, `"path_sha256"`, `"expected_sha256"`, `"sha256"`, `"modified_unix_ms"`}
	minimized := func(text string) {
		t.Helper()
		for _, value := range private {
			x.must(!strings.Contains(text, value), "private file or device metadata entered the service")
		}
	}
	handler := store.Handler("127.0.0.1", http.NotFoundHandler())
	call := func(path string, body object, want int, dest any) {
		t.Helper()
		method := http.MethodGet
		var data []byte
		if body != nil {
			method = http.MethodPost
			payload, err := json.Marshal(body)
			x.must(err == nil, "cannot encode synthetic service request")
			data = payload
		}
		req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1/api/v1/services"+path, bytes.NewReader(data))
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workspace", space)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		minimized(resp.Body.String())
		if resp.Code != want {
			t.Fatalf("synthetic service request %s returned %d, expected %d", path, resp.Code, want)
		}
		x.must(dest == nil || json.Unmarshal(resp.Body.Bytes(), dest) == nil, "invalid local service response")
	}
	var catalog struct {
		Connectors []struct {
			Source, Via, Resource string
			Label                 string `json:"file_label"`
		}
	}
	call("", nil, 200, &catalog)
	x.must(len(catalog.Connectors) == 1 && catalog.Connectors[0].Via == "fleet" && catalog.Connectors[0].Source == source &&
		catalog.Connectors[0].Resource == device.Alias && catalog.Connectors[0].Label == label, "unexpected advertised file selection")
	call("", object{"id": "shop", "environment": "lab", "name": "Practice shop", "routes": []string{"/"}}, 200, nil)
	def := object{"id": source, "format": "linux", "mode": "live", "resource": device.Alias, "trusted_request_id": false}
	call("/shop/sources", def, 400, nil)
	def["confirm_file_label"] = "other"
	call("/shop/sources", def, 400, nil)
	def["confirm_file_label"] = label
	var registered checkedSource
	call("/shop/sources", def, 200, &registered)
	initial := x.controlSample(store, file)
	x.must(registered.ID == source && registered.Label == label && registered.Result == "" && registered.Observed.IsZero() &&
		initial.health == 0 && len(initial.files) == 0, "registration read a file or supplied a result")

	var issueID, trigger string
	var ids []string
	observe := func(index int, record, result string) {
		t.Helper()
		x.until("the next committed service comparison", func() bool {
			var count, beats int
			err := store.DB.QueryRow(`SELECT count(*) FILTER(WHERE json_extract(data,'$.kind')='file_check'),
				count(*) FILTER(WHERE json_extract(data,'$.kind')='heartbeat') FROM events WHERE w=?`, space).Scan(&count, &beats)
			x.must(err == nil, "cannot count service observations")
			return count >= index+1 && beats > 0
		})
		fleet := x.controlSample(store, file)
		x.must(len(fleet.files) == index+1 && fleet.files[index].Attrs["sha256"] == digest(record),
			"unexpected number or contents of Fleet samples")
		kind := "file_integrity_change"
		if index == 0 {
			kind = "file_integrity_observation"
		}
		x.must(fleet.files[index].Kind == kind, "the file observation type changed")
		var history struct{ Events []model.Event }
		call("/shop/events?kind=file_check&source_id="+source, nil, 200, &history)
		x.must(len(history.Events) == index+1, "missing or repeated service comparisons")
		latest := history.Events[0]
		x.must(latest.Kind == "file_check" && latest.Attrs["file_label"] == label && latest.Attrs["integrity"] == result &&
			latest.Attrs["source_id"] == source && latest.Attrs["resource"] == device.Alias &&
			latest.ID != "" && !slices.Contains(ids, latest.ID), "wrong result or reused service ID")
		for k, id := range ids {
			x.must(history.Events[index-k].ID == id, "earlier evidence changed order")
		}
		ids = append(ids, latest.ID)
		var detail checkedService
		call("/shop", nil, 200, &detail)
		x.must(len(detail.Service.Sources) == 1, "unexpected service source count")
		state := detail.Service.Sources[0]
		at, e1 := time.Parse(time.RFC3339Nano, latest.TS)
		observed, e2 := time.Parse(time.RFC3339Nano, fleet.files[index].TS)
		x.must(e1 == nil && e2 == nil && at.Equal(observed) && at.Equal(state.Observed) &&
			state.ID == source && state.Label == label && state.Result == result && state.Status == "healthy",
			"file status, observation clock or heartbeat disagrees")
		if index == 0 {
			x.must(detail.Service.Open == 0 && len(detail.Cases) == 0, "the approved baseline opened a case")
			return
		}
		x.must(len(detail.Cases) == 1, "expected exactly one service case")
		issue := detail.Cases[0]
		if index == 1 {
			x.must(detail.Service.Open == 1 && issue.Status == "open" && issue.Severity == "medium",
				"the changed marker failed to open a review")
			issueID, trigger = issue.ID, latest.ID
		} else {
			x.must(detail.Service.Open == 0 && issue.Status == "recovered", "the restored marker did not recover")
		}
		x.must(issueID != "" && issue.ID == issueID && issue.Case.ID == issueID && issue.Rule == "file_review" &&
			issue.Subject == source+"/"+label && issue.Case.Disposition == "open" && slices.Equal(issue.Case.EventIDs, []string{trigger}),
			"the comparison changed the case identity, evidence or human disposition")
	}
	stop := store.StartServiceWorkers(t.Context())
	defer stop()
	x.watchControl(file, func() {
		observe(0, firstRecord, "match")
		for i, record := range []string{nextRecord, firstRecord} {
			pos := len(record) - 2
			n, err := handle.WriteAt([]byte{record[pos]}, int64(pos))
			x.must(err == nil && n == 1 && handle.Sync() == nil, "cannot update the synthetic marker")
			observe(i+1, record, []string{"different", "match"}[i])
		}
	})
	x.must(len(x.controlSample(store, file).files) == 3, "unexpected extra file observation")
	for _, query := range []string{
		"SELECT group_concat(raw) FROM originals WHERE w=?",
		"SELECT group_concat(data) FROM events WHERE w=?",
		"SELECT group_concat(data) FROM incidents WHERE w=?",
		"SELECT group_concat(config || stats || checkpoint) FROM service_inputs WHERE w=?",
	} {
		var stored string
		x.must(store.DB.QueryRow(query, space).Scan(&stored) == nil, "cannot read minimized test data")
		minimized(stored)
	}
	x.must(x.manager.Revoke(controlSpace, device.ID) == nil, "cannot revoke the disposable device")
	x.command(true, setup, "remove", "-dir", x.tools)
	t.Log("one Custom marker, confirmed label, mTLS and SQLite, match -> different -> match, one recovered file_review, analyst disposition open, minimized API and storage")
}
