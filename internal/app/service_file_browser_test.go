//go:build servicebrowser

package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

// This opt-in exercise never launches a collector. The fleet fixture uses a
// private mTLS receiver and an enrolled test identity. Each visit starts a
// new browser, so the case and its recovery must outlive the preceding page.
func TestServiceFileBrowser(t *testing.T) {
	const w = serviceTestSpace
	f := startFleetLab(t, t.TempDir())
	device := f.enroll(fleet.Spec{Alias: "file-node", OS: "linux", Arch: "amd64", Profile: "custom"})
	b := integrityBinding(device.Device)
	projectionCheck(t, f.store.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "lite", false, nil))
	f.send(device, fleet.Receipt{Accepted: 1}, nil, fleetRow(device.Device, 1, "connection_test", nil))
	client := filepath.Join("..", "..", "web", "dist")
	if _, err := os.Stat(filepath.Join(client, "app.js")); err != nil {
		t.Fatal("build the web client first")
	}
	ui := httptest.NewUnstartedServer(nil)
	t.Cleanup(ui.Close)
	ui.Config.Handler = f.store.Handler(ui.Listener.Addr().String(), http.FileServer(http.Dir(client)))
	ui.Start()
	visit := func(step string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "node", "tests/browser/services-file-live.mjs", ui.URL, step)
		cmd.Dir = filepath.Join("..", "..")
		cmd.WaitDelay = 3 * time.Second
		output, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "PASS Fleet file "+step) {
			t.Fatalf("%s browser check: %v\n%.500s", step, err, output)
		}
		t.Logf("PASS Fleet file %s", step)
	}

	visit("register")
	checkConnectionState(t, f.store, w, 1, 1)
	if initial := pollBoundFleet(t, f.store, b, 0); initial.FileLabel != b.fileLabel() || initial.FileObservedAt != "" {
		t.Fatal("expected explicit registration and no earlier observations")
	}
	at := time.Now().UTC().Add(-5 * time.Second)
	file := func(sequence int, digest string) {
		kind := "file_integrity_change"
		if sequence == 2 {
			kind = "file_integrity_observation"
		}
		row := syntheticIntegrityRow(device.Device, at, sequence, kind, serviceIntegrityPath, digest)
		f.send(device, fleet.Receipt{Accepted: 1}, nil, row)
		f.send(device, fleet.Receipt{Duplicates: 1}, nil, row)
		pollBoundFleet(t, f.store, b, 1)
	}
	file(2, b.Fleet.FileCheck.ExpectedSHA256)
	file(3, hash("release=other\n"))
	f.send(device, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealthAt(device.Device, 4, "disabled", at.Add(time.Second)))
	if active := pollBoundFleet(t, f.store, b, 1); active.FileIntegrity != "different" {
		t.Fatal("heartbeat replaced the file result")
	}
	visit("review")
	file(5, b.Fleet.FileCheck.ExpectedSHA256)
	visit("restored")
	api := serviceTest{t, f.store, f.store.Handler("127.0.0.1", http.NotFoundHandler())}
	issues := api.readerIssues()
	if len(issues) != 1 || issues[0].Status != "recovered" || issues[0].Case.Disposition != "open" ||
		api.readerState(b.Source).Accepted != 4 {
		t.Fatal("unexpected recovery, human disposition or receipt count")
	}
}
