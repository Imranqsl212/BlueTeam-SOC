//go:build bluesoc_docker_export

package serviceinput_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

// TestDockerGuestExport reads a one-time export for this test's own container.
// Filters and the closed time window are sent to the local daemon. No product
// code invokes Docker or needs access to the socket.
func TestDockerGuestExport(t *testing.T) {
	local := "default"
	if runtime.GOOS == "darwin" {
		local = "desktop-linux"
	}
	docker := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", append([]string{"--context", local}, args...)...).Output()
		if err != nil {
			t.Fatalf("local Docker %s failed (%v)", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	if !strings.HasPrefix(docker("context", "inspect", local, "--format", "{{.Endpoints.docker.Host}}"), "unix:///") {
		t.Fatal("expected a local context")
	}
	const image = "debian:bookworm-slim"
	info := strings.Fields(docker("image", "inspect", image, "--format", "{{.Id}} {{.Os}} {{json .Config.Volumes}}"))
	if len(info) != 3 || !regexp.MustCompile("^sha256:[a-f0-9]{64}$").MatchString(info[0]) ||
		info[1] != "linux" || info[2] != "null" && info[2] != "{}" {
		t.Fatal("expected a cached Linux Debian image without volumes")
	}
	start := time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	id := docker("create", "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--user=12000:12000", "--memory=32m", "--memory-swap=32m",
		"--pids-limit=16", "--cpus=0.25", "--log-driver=json-file", "--log-opt=max-size=64k",
		"--entrypoint=/bin/echo", info[0], `{"level":"info"}`)
	if !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(id) {
		t.Fatal("missing full ID for the test guest")
	}
	t.Cleanup(func() { docker("rm", "--force", id) })
	for _, command := range []string{"start", "restart"} {
		docker(command, id)
		if docker("wait", id) != "0" {
			t.Fatal("expected the guest to exit cleanly")
		}
	}
	end := time.Now().UTC().Format(time.RFC3339Nano)
	lifecycle := docker("events", "--since", start, "--until", end, "--format", "json",
		"--filter", "type=container", "--filter", "container="+id,
		"--filter", "event=create", "--filter", "event=start", "--filter", "event=die",
		"--filter", "event=restart", "--filter", "event=stop")
	b := serviceinput.Binding{Workspace: "exercise", Service: "shop", Environment: "lab",
		Source: "lifecycle", Host: "guest-one", Format: "docker"}
	var cleaned bytes.Buffer
	project := func(row string) {
		t.Helper()
		original := []byte(row)
		review, jsonl, err := serviceinput.PrepareExport("docker", original, nil)
		if err != nil || review.Rows != 1 || review.Repeated != 0 || string(original) != row ||
			bytes.Contains(jsonl, []byte("debian")) || bytes.Contains(jsonl, []byte(`"name"`)) {
			t.Fatalf("offline preparation changed the source or retained extra fields (%v)", err)
		}
		record, err := serviceinput.Normalize(b, bytes.TrimSuffix(jsonl, []byte{'\n'}))
		if err != nil || bytes.Contains(record, []byte(id)) || bytes.Contains(record, []byte("debian")) {
			t.Fatalf("Docker projection failed or retained unapproved fields (%v)", err)
		}
		direct, err := serviceinput.Normalize(b, original)
		if err != nil || !bytes.Equal(direct, record) {
			t.Fatal("offline review changed the normalized observation")
		}
		cleaned.Write(record)
		cleaned.WriteByte('\n')
	}
	for _, row := range strings.Split(lifecycle, "\n") {
		var message struct{ Actor struct{ ID string } }
		if json.Unmarshal([]byte(row), &message) != nil || message.Actor.ID != id {
			t.Fatal("missing or unexpected lifecycle record in the bounded export")
		}
		project(row)
	}
	// This stdout-only guest emits a single JSON level per run. Docker's
	// timestamped CLI output needs a wrapper before parsing as JSONL.
	b.Source = "stdout"
	for _, row := range strings.Split(docker("logs", "--timestamps", "--tail", "2", id), "\n") {
		at, level, ok := strings.Cut(row, " ")
		if !ok || level != `{"level":"info"}` {
			t.Fatal("unexpected stdout from the test guest")
		}
		data, _ := json.Marshal(map[string]string{"time": at, "stream": "stdout", "log": level, "container_id": id})
		project(string(data))
	}
	counts := map[string]int{}
	ids := map[string]bool{}
	var ref string
	sum, err := ingest.Read(&cleaned, ingest.Settings{Workspace: b.Workspace, Source: serviceid.Source}, time.Now(),
		func(e model.Event, _ []byte) (string, error) {
			if ref == "" {
				ref, _ = e.Attrs["container_ref"].(string)
			}
			if ref == "" || ids[e.ID] || !serviceinput.Match(e, serviceinput.Filter{Service: b.Service, ContainerRef: ref}) {
				t.Fatal("expected distinct events linked to one resource")
			}
			if e.Kind == "container_log" && e.Attrs["level"] != "info" {
				t.Fatal("missing normalized log level")
			}
			ids[e.ID] = true
			counts[e.Kind]++
			return "accepted", nil
		})
	if err != nil || sum.Invalid != 0 || sum.Accepted != len(ids) || counts["container_start"] != 2 ||
		counts["container_restart"] != 1 || counts["container_die"] != 2 ||
		counts["container_log"] != 2 || counts["container_create"] != 1 {
		t.Fatalf("unexpected lifecycle %+v, accepted %d, invalid %d", counts, sum.Accepted, sum.Invalid)
	}
	t.Logf("isolated guest, one scoped reference, %d distinct rows, %v", sum.Accepted, counts)
}
