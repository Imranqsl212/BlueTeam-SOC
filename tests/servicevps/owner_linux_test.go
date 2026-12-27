//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Keep these fixed snippets identical to both one-site guides. The guest
// executes only these test strings, never arbitrary instructions in Markdown.
var ownerSteps = []string{
	`umask 077 &&
archive=blue-soc-vps-linux-arm64.tar.gz &&
sha256sum -c "$archive.sha256" &&
mkdir -m 700 "$HOME/bluesoc-vps" &&
tar -xzf "$archive" --strip-components=1 -C "$HOME/bluesoc-vps" &&
cd "$HOME/bluesoc-vps" &&
sha256sum -c SHA256SUMS &&
site="$HOME/bluesoc-data" &&
./bluesoc-vps init "$site" &&
./bluesoc-vps review "$site"`,
	`approval=REVIEWED_DIGEST &&
./bluesoc-vps start "$site" --approve "$approval" &&
./bluesoc-vps status "$site"`,
	`now=$(date -u +%Y-%m-%dT%H:%M:%SZ) &&
printf '{"ts":"%s","id":"first-check-1","method":"GET","route":"/api/orders","status":200,"request_time":0.024}\n' "$now" >> "$site/inputs/nginx.jsonl"`,
	`./bluesoc-vps restart "$site" --approve "$approval" &&
./bluesoc-vps diagnose "$site"`,
	`./bluesoc-vps stop "$site" &&
./bluesoc-vps status "$site"`,
}

func (x *trial) ownerStep(index int, dir, cwd string) string {
	x.t.Helper()
	return x.runOwnerStep(index, dir, cwd, true)
}

func (x *trial) runOwnerStep(index int, dir, cwd string, wantOK bool) string {
	x.t.Helper()
	commands := strings.NewReplacer("linux-arm64", "linux-"+runtime.GOARCH, "REVIEWED_DIGEST", x.approval).Replace(ownerSteps[index])
	ctx, cancel := context.WithTimeout(x.t.Context(), 45*time.Second)
	defer cancel()
	// Test the entire pasted block in a regular shell. No implicit errexit
	// may hide a missing link between verification and installation.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", commands)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "HOME="+dir, "site="+x.root, "approval="+x.approval)
	cmd.WaitDelay = 2 * time.Second
	data, err := cmd.CombinedOutput()
	if ctx.Err() != nil || cmd.ProcessState == nil || !cmd.ProcessState.Exited() || (err == nil) != wantOK {
		x.t.Fatalf("guide step %d: expected success %t, got %v", index+1, wantOK, err)
	}
	if x.token != "" {
		x.check(!bytes.Contains(data, []byte(x.token)), "unexpected owner credential in output")
	}
	return strings.TrimSpace(string(data))
}

func (x *trial) ownerInstallRefusals(dir, name string, sidecar []byte) {
	x.t.Helper()
	path := dir + "/" + name + ".sha256"
	wrong := []byte(strings.Repeat("0", 64) + "  " + name + "\n")
	x.check(os.WriteFile(path, wrong, 0600) == nil, "cannot stage an incorrect digest")
	x.runOwnerStep(0, dir, dir, false)
	_, kitErr := os.Lstat(x.kit)
	_, siteErr := os.Lstat(x.root)
	x.check(os.IsNotExist(kitErr) && os.IsNotExist(siteErr), "checksum mismatch reached extraction or initialization")

	prior := []byte("an existing installation\n")
	file := x.kit + "/bluesoc-vps"
	x.check(os.WriteFile(path, sidecar, 0600) == nil && os.Mkdir(x.kit, 0700) == nil &&
		os.WriteFile(file, prior, 0600) == nil, "cannot stage an existing directory")
	x.runOwnerStep(0, dir, dir, false)
	files, err := os.ReadDir(x.kit)
	data, readErr := os.ReadFile(file)
	_, siteErr = os.Lstat(x.root)
	x.check(err == nil && len(files) == 1 && readErr == nil && bytes.Equal(data, prior) && os.IsNotExist(siteErr),
		"existing directory was modified or used for installation")
	x.check(os.Rename(x.kit, x.kit+"-preserved") == nil, "cannot preserve the earlier directory")
	x.t.Log("plain shell stopped before extraction on a wrong digest and preserved a non-empty directory")
}

func TestOneSiteOwnerGuide(t *testing.T) {
	const dir = home + "/new-owner"
	x := newTrial(t, "new-owner/bluesoc-data", 8123)
	x.kit = dir + "/bluesoc-vps"
	name := "blue-soc-vps-linux-" + runtime.GOARCH + ".tar.gz"
	data, err := os.ReadFile(home + "/" + name)
	x.check(err == nil, "cannot read the supplied kit")
	sidecar := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name))
	approved, err := os.ReadFile(home + "/inputs.sha256")
	x.check(err == nil && bytes.Contains(approved, sidecar) && os.Mkdir(dir, 0700) == nil &&
		os.WriteFile(dir+"/"+name, data, 0600) == nil,
		"cannot stage the independently checked kit")
	x.ownerInstallRefusals(dir, name, sidecar)
	review := x.ownerStep(0, dir, dir)
	x.token = strings.TrimSpace(string(x.private("owner.token")))
	x.review()
	x.check(len(x.token) == 64 && !strings.Contains(review, x.token) && strings.Contains(review, "approval "+x.approval),
		"review is missing or exposed a credential")
	x.check(strings.Contains(x.ownerStep(1, dir, x.kit), "ready "+x.origin+" "+space), "site unavailable")
	index := x.request("/", "", "", nil, 200)
	x.check(bytes.Contains(index, []byte("app.js")), "embedded web client unavailable")
	x.service("", object{"id": "site", "environment": "production", "name": "Shop", "routes": []string{"/api/orders"}})
	x.check(os.Remove(x.root+"/owner.token") == nil, "cannot retire the private transfer copy")
	x.service("/site/sources", object{"id": "edge", "format": "nginx", "resource": "edge-vps", "mode": "live", "trusted_request_id": false})
	x.ownerStep(2, dir, x.kit)
	before := x.events(1)
	var page struct {
		Events []struct {
			ID, Kind, TS, Ingested string
			Attrs                  struct {
				Source        string `json:"source_id"`
				Method, Route string
				Status        int
				Latency       int `json:"latency_ms"`
			}
		}
	}
	const filter = "/site/events?source_id=edge&method=GET&route=%2Fapi%2Forders&status=200"
	x.check(json.Unmarshal(x.service(filter, nil), &page) == nil && len(page.Events) == 1, "missing practice record")
	record := page.Events[0]
	x.check(record.Kind == "http_request" && record.Attrs.Source == "edge" && record.Attrs.Method == "GET" &&
		record.Attrs.Route == "/api/orders" && record.Attrs.Status == 200 && record.Attrs.Latency == 24, "practice observation differs")
	occurred, tsErr := time.Parse(time.RFC3339Nano, record.TS)
	received, receiptErr := time.Parse(time.RFC3339Nano, record.Ingested)
	x.check(record.ID != "" && tsErr == nil && receiptErr == nil && !received.Before(occurred), "missing occurrence or receipt")
	contextPath := "/site/events?context=" + url.QueryEscape(record.ID)
	selection := x.service(contextPath, nil)
	var detail struct{ Events []json.RawMessage }
	x.check(json.Unmarshal(selection, &detail) == nil && digestRows(detail.Events) == before, "selection lost the practice record")
	status := x.ownerStep(3, dir, x.kit)
	x.check(strings.Contains(status, "panel=ready") && x.events(1) == before, "restart lost or repeated the observation")
	x.check(strings.Count(status, "services_url=") == 1 && strings.Contains(status, "\nservices_url="+x.origin+"/#services?workspace="+space+"\n"),
		"the ready site omitted or changed its Services URL")
	x.check(bytes.Equal(selection, x.service(contextPath, nil)), "reopening the same ID changed the record")
	x.service("/site/sources/edge/pause", object{})
	x.service("/site/sources/edge/revoke", object{})
	x.check(x.events(1) == before, "revocation changed existing evidence")
	x.check(strings.HasSuffix(x.ownerStep(4, dir, x.kit), "stopped"), "guide left the panel running")
	t.Log("verified website guide commands and owner API, one ordinary 200 response in 24 ms, restart and revocation preserved the same record")
}
