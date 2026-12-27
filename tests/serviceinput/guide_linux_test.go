//go:build linux && bluesoc_service_lab && bluesoc_node_guide

package serviceinput_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The package tests compare these fixed examples with both languages.
// Never execute instructions extracted from a supplied Markdown file.
var agentSteps = []string{
	`umask 077 &&
archive=blue-soc-node-linux-arm64.tar.gz &&
sha256sum -c "$archive.sha256" &&
mkdir -m 700 "$HOME/bluesoc-node" &&
tar -xzf "$archive" -C "$HOME/bluesoc-node" &&
cd "$HOME/bluesoc-node" &&
mv -T blue-soc-node-linux-arm64 kit &&
(cd kit && sha256sum -c SHA256SUMS) &&
./kit/bluesoc-setup version &&
./kit/bluesoc-setup install -dir ./tools &&
./kit/bluesoc-setup verify -dir ./tools`,
	`cd "$HOME/bluesoc-node" &&
chmod 600 ./enroll.json &&
./tools/bluesoc-agent check -grant ./enroll.json &&
./tools/bluesoc-agent enroll -state ./device -grant ./enroll.json &&
./tools/bluesoc-agent verify -state ./device &&
./kit/bluesoc-service review ./tools ./device`,
	`./kit/bluesoc-service start ./tools ./device --allow-health &&
./kit/bluesoc-service status ./tools ./device`,
	`./kit/bluesoc-service restart ./tools ./device --allow-health`,
	`./kit/bluesoc-service pause ./tools ./device &&
./kit/bluesoc-service status ./tools ./device`,
	`./kit/bluesoc-service resume ./tools ./device &&
./kit/bluesoc-service review ./tools ./device`,
	`./tools/bluesoc-agent flush -state ./device &&
./tools/bluesoc-agent queue -state ./device`,
	`(cd upgrade && sha256sum -c SHA256SUMS) &&
./upgrade/bluesoc-setup update -from ./tools -dir ./next &&
./upgrade/bluesoc-setup verify -dir ./next &&
./upgrade/bluesoc-service review ./next ./device`,
	`./upgrade/bluesoc-service start ./next ./device --allow-health`,
	`./upgrade/bluesoc-setup remove -dir ./next`,
	`./kit/bluesoc-setup remove -dir ./tools`,
}

var fleetSteps = []string{
	`cd "$HOME/bluesoc-node" &&
umask 077 &&
chmod 600 ./custom.json &&
./tools/bluesoc-agent check -grant ./custom.json &&
./tools/bluesoc-agent enroll -state ./custom-device -grant ./custom.json &&
./tools/bluesoc-agent verify -state ./custom-device &&
./tools/bluesoc-agent status -state ./custom-device`,
	`mkdir -m 700 ./exports &&
export_file="$PWD/exports/shop.log" &&
(set -C && printf '%s\n' 'systemd[1]: Started shop.service' > "$export_file") &&
./kit/bluesoc-service review ./tools ./custom-device --system-export "$export_file"`,
	`./kit/bluesoc-service start ./tools ./custom-device --allow-system-export "$export_file" &&
./kit/bluesoc-service status ./tools ./custom-device`,
	`test "$export_file" = "$PWD/exports/shop.log" &&
test -f "$export_file" &&
test ! -L "$export_file" &&
printf '%s\n' 'systemd[1]: Stopped shop.service.' >> "$export_file"`,
	`./kit/bluesoc-service restart ./tools ./custom-device --allow-system-export "$export_file"`,
	`./kit/bluesoc-service pause ./tools ./custom-device &&
./kit/bluesoc-service status ./tools ./custom-device`,
}

type nodeGuide struct {
	*trial
	home, root string
}

func (g nodeGuide) run(steps []string, index int, success bool) []byte {
	g.t.Helper()
	// Deliberately omit -e so each pasted group must stop on its own.
	command := strings.ReplaceAll(steps[index], "linux-arm64", "linux-"+runtime.GOARCH)
	ctx, cancel := context.WithTimeout(g.t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = g.root
	if index == 0 {
		cmd.Dir = g.home
	}
	cmd.Env = append(os.Environ(), "HOME="+g.home, "PWD="+cmd.Dir, "export_file="+g.root+"/exports/shop.log")
	cmd.WaitDelay = 2 * time.Second
	data, err := cmd.CombinedOutput()
	if ctx.Err() != nil || cmd.ProcessState == nil || !cmd.ProcessState.Exited() || (err == nil) != success {
		// Child output may include private information, never print it.
		g.t.Fatalf("%s guide step %d expected success %t, got %v", g.r.profile, index+1, success, err)
	}
	return data
}

func (g nodeGuide) install() {
	g.t.Helper()
	name := "blue-soc-node-linux-" + runtime.GOARCH + ".tar.gz"
	original := filepath.Join(os.Getenv("HOME"), name)
	data, err := os.ReadFile(original)
	g.must(err == nil, "missing verified node archive")
	sidecar := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name))
	trusted, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "inputs.sha256"))
	g.must(err == nil && bytes.Contains(trusted, sidecar), "unexpected node archive")
	tar := filepath.Join(g.home, name)
	g.must(os.Link(original, tar) == nil, "cannot stage verified archive")
	mismatch := []byte(strings.Repeat("0", 64) + "  " + name + "\n")
	g.must(os.WriteFile(tar+".sha256", mismatch, 0600) == nil, "cannot stage incorrect digest")
	g.run(agentSteps, 0, false)
	_, err = os.Lstat(g.root)
	g.must(os.IsNotExist(err), "incorrect digest reached extraction")
	prior := []byte("existing installation\n")
	marker := filepath.Join(g.root, "earlier")
	g.must(os.WriteFile(tar+".sha256", sidecar, 0600) == nil && os.Mkdir(g.root, 0700) == nil &&
		os.WriteFile(marker, prior, 0600) == nil, "cannot stage earlier installation")
	g.run(agentSteps, 0, false)
	entries, err := os.ReadDir(g.root)
	old, readErr := os.ReadFile(marker)
	g.must(err == nil && len(entries) == 1 && readErr == nil && bytes.Equal(old, prior), "changed an existing installation")
	g.must(os.Rename(g.root, g.root+"-preserved") == nil, "cannot retain the prior directory")
	g.run(agentSteps, 0, true)
	g.checkPair()
	_, err = os.Lstat(g.state)
	g.must(os.IsNotExist(err), "installation started device setup")
	g.t.Log("plain shell refused a wrong digest, preserved an existing directory, then installed and verified both programs")
	// A second extraction of the same kit exercises the documented
	// replacement commands. The earlier RC2 installer is checked in A13.
	upgrade := filepath.Join(g.root, "upgrade")
	g.must(os.Mkdir(upgrade, 0700) == nil, "cannot stage the verified replacement")
	g.command(true, "tar", "-xzf", tar, "--strip-components=1", "-C", upgrade)
}

func (g nodeGuide) register(steps []string, index int, name string) {
	g.t.Helper()
	path := filepath.Join(g.root, name)
	token := g.writeGrant(workspace, g.r.profile, path)
	data := g.run(steps, index, true)
	g.must(!bytes.Contains(data, []byte(token)) && os.Remove(path) == nil, "grant was displayed or cleanup failed")
	c := g.r.counts(g.t)
	g.must(c.accepted == 2 && c.health == 0 && !g.active(), "enrollment must stop before collection")
}

func (g nodeGuide) revoke() {
	g.t.Helper()
	devices := g.manager.Devices(workspace)
	g.must(len(devices) == 1 && g.manager.Revoke(workspace, devices[0].ID) == nil, "cannot revoke the synthetic device")
}

func (g nodeGuide) minimal() {
	g.t.Helper()
	g.register(agentSteps, 1, "enroll.json")
	start := func(index int) {
		before := g.r.counts(g.t).health
		g.run(agentSteps, index, true)
		g.until("a fresh Minimal receipt", func() bool { return g.r.counts(g.t).health > before })
		g.must(g.active(), "guide start left an inactive manager")
	}
	start(2)
	start(3)
	g.run(agentSteps, 4, true)
	g.must(!g.active() && g.queue().Paused, "pause did not stop collection")
	g.run(agentSteps, 5, true)
	g.must(!g.active() && !g.queue().Paused, "resume started collection")
	g.run(agentSteps, 6, true)
	q := g.queue()
	g.must(q.Pending == 0 && !q.Approximate, "guide did not drain the stopped queue")
	prior := g.snapshot()
	g.run(agentSteps, 7, true)
	g.must(!g.active() && maps.Equal(prior, g.snapshot()), "replacement changed state or started collection")
	old := g.tools
	g.tools = filepath.Join(g.root, "next")
	g.checkPair()
	start(8)
	g.pauseAndDrain()
	g.revoke()
	before := g.snapshot()
	g.run(agentSteps, 9, true)
	g.must(maps.Equal(before, g.snapshot()), "removal changed Minimal state")
	g.tools = old
	g.t.Log("Minimal registration, review, start, restart, pause, approval and same-kit replacement with a new receipt")
}

func (g nodeGuide) custom() {
	g.t.Helper()
	g.register(fleetSteps, 0, "custom.json")
	g.run(fleetSteps, 1, true)
	g.must(!g.active() && g.r.counts(g.t).health == 0, "export review started collection")
	wait := func(expected int, change string) {
		g.until("a selected service receipt", func() bool {
			c := g.r.counts(g.t)
			return c.health > 0 && c.changes >= expected
		})
		g.r.Lock()
		ok := g.r.changes == expected && g.r.lastChange == change
		g.r.Unlock()
		g.must(ok && g.active(), "missing, repeated or reordered unit change")
	}
	g.run(fleetSteps, 2, true)
	wait(1, "started")
	g.run(fleetSteps, 3, true)
	g.run(fleetSteps, 4, true)
	wait(2, "stopped")
	g.run(fleetSteps, 5, true)
	g.must(!g.active() && g.queue().Paused, "Custom worker did not stop")
	g.command(true, service, "resume", g.tools, g.state)
	g.command(true, g.agent(), "flush", "-state", g.state)
	g.must(g.queue().Pending == 0 && g.r.counts(g.t).changes == 2, "unexpected Custom queue or extra receipt")
	g.revoke()
	before := g.snapshot()
	g.run(agentSteps, 10, true)
	g.must(maps.Equal(before, g.snapshot()), "removal changed Custom state")
	g.t.Log("Custom export only, one start and one stop across restart, no collection after pause, both installations removed")
}

func TestLinuxNodeGuide(t *testing.T) {
	requireGuest(t)
	if os.Getenv("CHECK_GUIDE") != "yes" {
		t.Fatal("authorize the independent guide exercise")
	}
	for name, steps := range map[string][]string{"README": agentSteps, "FLEET": fleetSteps} {
		for _, suffix := range []string{".md", ".ru.md"} {
			page, err := os.ReadFile("./kit/" + name + suffix)
			sections := bytes.Split(page, []byte("```sh\n"))
			if err != nil || len(sections) != len(steps)+1 {
				t.Fatal("packaged instructions do not match this exercise")
			}
			for i, section := range sections[1:] {
				block, _, ok := bytes.Cut(section, []byte("\n```"))
				if !ok || string(block) != steps[i] {
					t.Fatalf("unexpected %s guide step %d", name, i+1)
				}
			}
		}
	}
	home := t.TempDir()
	root := filepath.Join(home, "bluesoc-node")
	tools := filepath.Join(root, "tools")
	guide := nodeGuide{isolated(t, tools, filepath.Join(root, "device"), "minimal"), home, root}
	guide.install()
	guide.minimal()
	custom := nodeGuide{isolatedUnit(t, tools, filepath.Join(root, "custom-device"), "custom", "shop.service"), home, root}
	custom.custom()
}
