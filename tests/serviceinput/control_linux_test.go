//go:build linux && bluesoc_service_lab && cgo && bluesoc_synthetic_file

package serviceinput_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

const (
	controlSpace = "fleet-control"
	firstRecord  = "fixture-only-record=A\n"
	nextRecord   = "fixture-only-record=B\n"
)

type controlSample struct {
	health int
	files  []model.Event
	alerts []model.Alert
}

func (x *trial) controlSample(store *app.Store, file string) controlSample {
	x.t.Helper()
	var sample controlSample
	tx, err := store.DB.BeginTx(x.t.Context(), nil)
	x.must(err == nil, "cannot inspect the private Fleet journal")
	defer tx.Rollback()
	rows, err := tx.Query("SELECT e.data,o.raw FROM events e LEFT JOIN originals o USING(w,id) WHERE e.w=? ORDER BY e.rowid", controlSpace)
	x.must(err == nil, "cannot inspect test observations")
	defer rows.Close()
	for rows.Next() {
		var raw, data string
		var e model.Event
		x.must(rows.Scan(&data, &raw) == nil && raw != "" && json.Unmarshal([]byte(data), &e) == nil &&
			!strings.Contains(data+raw, "fixture-only-record"), "unexpected file contents in Fleet")
		switch e.Kind {
		case "endpoint_registration", "connection_test":
		case "endpoint_health":
			sample.health++
			x.must(e.Attrs["collection_profile"] == "custom" && e.Attrs["process_visibility"] == "disabled" &&
				e.Attrs["network_visibility"] == "disabled" && e.Attrs["security_event_visibility"] == "disabled" &&
				e.Attrs["software_visibility"] == "disabled" && e.Attrs["metrics_visibility"] == "disabled",
				"file selection enabled an unrelated source")
		case "file_integrity_observation", "file_integrity_change":
			x.must(e.Attrs["path"] == file && e.Attrs["bytes"] == float64(len(firstRecord)) &&
				e.Attrs["modified_unix_ms"] != nil && e.TS != "" && e.ID != "", "unexpected file selection or observation")
			sample.files = append(sample.files, e)
		default:
			x.t.Fatal("received a record outside the one-file profile")
		}
	}
	x.must(rows.Err() == nil && rows.Close() == nil, "incomplete test observations")
	alerts, err := tx.Query("SELECT data FROM incidents WHERE w=?", controlSpace)
	x.must(err == nil, "cannot inspect private incidents")
	defer alerts.Close()
	for alerts.Next() {
		var data string
		var item model.Case
		x.must(alerts.Scan(&data) == nil && json.Unmarshal([]byte(data), &item) == nil &&
			!strings.Contains(data, "fixture-only-record"), "invalid private incident")
		if !item.Superseded {
			sample.alerts = append(sample.alerts, item.Alerts...)
		}
	}
	x.must(alerts.Err() == nil && alerts.Close() == nil, "incomplete incident result")
	return sample
}

// Execute the installed agent only for the exact file reviewed in this
// disposable guest. No service launcher or system service is changed.
func (x *trial) watchControl(file string, exercise func()) {
	x.t.Helper()
	args := []string{"run", "-state", x.state, "-interval", "1s", "-watch-file", file}
	before := x.snapshot()
	preview := x.command(true, x.agent(), append(args, "-dry-run")...)
	x.must(bytes.Contains(preview, []byte("Profile custom on linux.")) && bytes.Contains(preview, []byte("1 selected files.")) &&
		bytes.Contains(preview, []byte("No process inventory.")) && bytes.Contains(preview, []byte("File contents stay local.")) &&
		!bytes.Contains(preview, []byte(file)) && !bytes.Contains(preview, []byte("fixture-only-record")),
		"dry run omitted the collection boundary or exposed a private value")
	x.must(maps.Equal(before, x.snapshot()), "dry run changed private device state")
	ctx, cancel := context.WithTimeout(x.t.Context(), 55*time.Second)
	cmd := exec.CommandContext(ctx, x.agent(), args...)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		x.t.Fatal("cannot start the installed Custom agent")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	defer func() { cancel(); <-done }()
	exercise()
	x.command(true, x.agent(), "pause", "-state", x.state)
	select {
	case err := <-done:
		x.must(err == nil && ctx.Err() == nil, "the selected agent failed to pause")
	case <-time.After(5 * time.Second):
		x.t.Fatal("the selected agent did not stop")
	}
	q := x.queue()
	x.must(q.Paused && !q.Approximate, "pause left a writer active")
	x.command(true, x.agent(), "resume", "-state", x.state)
	x.command(true, x.agent(), "flush", "-state", x.state)
	x.must(x.queue().Pending == 0, "the synthetic file queue did not drain")
}

func TestCustomControlRecord(t *testing.T) {
	requireGuest(t)
	if os.Getenv("CHECK_CONTROL") != "yes" || os.Getenv("CHECK_STORE") != "yes" {
		t.Fatal("authorize only the separate synthetic control file exercise")
	}
	x, store, _ := installedJournal(t, "control", controlSpace)
	file := filepath.Join(t.TempDir(), "deployment.marker")
	handle, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	x.must(err == nil, "cannot create a private synthetic marker")
	defer handle.Close()
	_, err = handle.WriteString(firstRecord)
	x.must(err == nil && handle.Sync() == nil, "cannot initialize the synthetic record")

	// An independent Minimal enrollment may never add a file selection.
	minimal := isolated(t, x.tools, "./control-minimal", "minimal")
	minimal.enroll()
	minimal.command(false, minimal.agent(), "run", "-state", minimal.state, "-watch-file", file, "-dry-run")
	registered := minimal.manager.Devices(workspace)
	x.must(len(registered) == 1 && minimal.r.counts(t).health == 0 &&
		minimal.manager.Revoke(workspace, registered[0].ID) == nil, "Minimal consent boundary changed")

	device := x.enrollDevice(controlSpace, "custom")
	initial := x.controlSample(store, file)
	x.must(initial.health == 0 && len(initial.files) == 0 && len(initial.alerts) == 0, "enrollment started collection")
	hash := func(record string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(record))) }
	var baseline, change string
	x.watchControl(file, func() {
		x.until("two polls of the unchanged marker", func() bool { return x.controlSample(store, file).health >= 2 })
		stable := x.controlSample(store, file)
		x.must(len(stable.files) == 1 && stable.files[0].Kind == "file_integrity_observation" &&
			stable.files[0].Attrs["sha256"] == hash(firstRecord) && len(stable.alerts) == 0,
			"an unchanged file triggered an alert or lost its baseline")
		baseline = stable.files[0].ID
		// Keep the length fixed. Change exactly one byte in the sole row.
		n, err := handle.WriteAt([]byte{'B'}, int64(len(firstRecord)-2))
		x.must(err == nil && n == 1 && handle.Sync() == nil, "cannot update the synthetic record")
		x.until("a single Fleet file-change alert", func() bool {
			s := x.controlSample(store, file)
			return len(s.alerts) > 0 && s.health >= stable.health+2
		})
		s := x.controlSample(store, file)
		x.must(len(s.files) == 2 && s.files[1].Kind == "file_integrity_change" && s.files[1].Attrs["sha256"] == hash(nextRecord),
			"the edited record did not match the expected digest")
		change = s.files[1].ID
	})
	current := x.controlSample(store, file)
	before := current.health
	x.watchControl(file, func() {
		x.until("the new baseline after a separately approved restart", func() bool { return x.controlSample(store, file).health >= before+2 })
	})
	final := x.controlSample(store, file)
	x.must(len(final.files) == 3 && final.files[2].Kind == "file_integrity_observation" &&
		final.files[2].Attrs["sha256"] == hash(nextRecord), "restart lost the baseline or repeated a change")
	for _, s := range []controlSample{current, final} {
		x.must(len(s.alerts) == 1 && s.alerts[0].RuleID == "fleet-file-integrity" && s.alerts[0].Confidence == "high" &&
			s.alerts[0].EventID == change && slices.Equal(s.alerts[0].EvidenceIDs, []string{baseline, change}),
			"expected one alert referencing the initial and changed observations")
	}
	x.must(x.manager.Revoke(controlSpace, device.ID) == nil, "cannot revoke the synthetic device")
	x.command(true, setup, "remove", "-dir", x.tools)
	t.Log("Minimal refused, Custom file only, unchanged control quiet, one edit and one Fleet alert with both event IDs, fresh baseline after restart")
}
