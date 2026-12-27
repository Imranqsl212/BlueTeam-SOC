//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/fleet"
)

// These are the only command lines this exercise can launch from a unit.
// Compare the shipped directive literally, then use the fixed test text.
// No shell evaluation, service manager, unit installation or boot changes.
const (
	panelLine   = `ExecStart=%h/bluesoc-vps/bluesoc-vps run %h/bluesoc-data --approve REPLACE_AFTER_REVIEW`
	agentLine   = `ExecStart="%h/bluesoc-node/kit/bluesoc-service" foreground "%h/bluesoc-node/tools" "%h/bluesoc-node/device" --allow-health`
	unitNode    = home + "/bluesoc-node"
	unitTools   = unitNode + "/tools"
	unitState   = unitNode + "/device"
	unitService = unitNode + "/kit/bluesoc-service"
)

func (x *trial) unitCommand(path, want string) []string {
	x.t.Helper()
	data, err := os.ReadFile(path)
	x.check(err == nil && (want == panelLine || want == agentLine), "missing or unsupported unit template")
	section := ""
	starts := 0
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
		}
		if strings.HasPrefix(line, "ExecStart") {
			x.check(section == "[Service]" && line == want, "unexpected startup directive")
			starts++
		}
	}
	x.check(starts == 1 && len(x.approval) == 64 && x.approval != x.token, "missing command or review")
	fixed := strings.TrimPrefix(want, "ExecStart=")
	fixed = strings.NewReplacer("%h", home, `"`, "", "REPLACE_AFTER_REVIEW", x.approval).Replace(fixed)
	return strings.Fields(fixed)
}

type unitJob struct {
	t    *testing.T
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func (x *trial) startCommand(args []string) *unitJob {
	x.t.Helper()
	cmd := exec.CommandContext(x.t.Context(), args[0], args[1:]...)
	cmd.Dir = home
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second
	j := &unitJob{t: x.t, cmd: cmd, done: make(chan struct{})}
	x.check(cmd.Start() == nil, "cannot execute a verified service command")
	go func() { j.err = cmd.Wait(); close(j.done) }()
	x.t.Cleanup(func() {
		select {
		case <-j.done:
		default:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-j.done:
			case <-time.After(15 * time.Second):
				_ = cmd.Process.Kill()
			}
		}
	})
	return j
}

func (j *unitJob) finish(term bool, limit time.Duration) {
	j.t.Helper()
	if term && j.cmd.Process.Signal(syscall.SIGTERM) != nil {
		j.t.Fatal("command exited before SIGTERM")
	}
	select {
	case <-j.done:
		if j.err != nil {
			j.t.Fatal("service command did not exit cleanly")
		}
	case <-time.After(limit):
		j.t.Fatal("service command exceeded its stop timeout")
	}
}

func (x *trial) runPanel(args []string) *unitJob {
	x.t.Helper()
	panel := x.startCommand(args)
	x.until("the approved foreground panel", func() bool {
		select {
		case <-panel.done:
			x.t.Fatal("foreground panel exited before readiness")
		default:
		}
		status := exec.CommandContext(x.t.Context(), args[0], "status", x.root)
		data, err := status.Output()
		return err == nil && strings.TrimSpace(string(data)) == "ready "+x.origin+" "+space
	})
	return panel
}

func (n *localNode) unitReceipts() int {
	n.t.Helper()
	var response struct {
		Devices []struct {
			fleet.Device
			Events int
		}
	}
	n.check(json.Unmarshal(n.fleet("", nil), &response) == nil && len(response.Devices) == 1, "expected the enrolled node")
	d := response.Devices[0]
	n.check(d.ID == n.device.ID && d.Profile == "minimal" && d.LastSeen != "" && !d.Revoked, "device or scope changed")
	return d.Events
}

func (n *localNode) unitStatus(paused bool) {
	n.t.Helper()
	n.until("an idle, drained device", func() bool {
		output := n.runKit(true, nil, unitService, "status", unitTools, unitState)
		head, body, ok := bytes.Cut(output, []byte("\n"))
		var q struct {
			Pending             *int `json:"pending_records"`
			Paused, Approximate *bool
		}
		n.check(ok && json.Unmarshal(body, &q) == nil && q.Pending != nil && q.Paused != nil && q.Approximate != nil,
			"invalid supervisor status")
		return string(head) == "supervisor=inactive" && *q.Pending == 0 && *q.Paused == paused && !*q.Approximate
	})
}

func TestUserUnitCommands(t *testing.T) {
	if os.Getenv("CHECK_UNIT_COMMANDS") != "yes" || os.Getenv("CHECK_NODE") != "yes" {
		t.Fatal("use the independent --unit-commands-only exercise with matching node and VPS kits")
	}
	x := newTrial(t, "bluesoc-data", 8147)
	x.init("--port", "8147", "--local-agent", "18447")
	x.runKit(true, nil, nodeSetup, "install", "-dir", nodeTools)
	x.start("start")
	x.freshReceiver(18447)
	x.register()
	n := x.enrollNode("minimal")
	x.call(true, "stop")
	const source = "linux-health"
	n.bind(true, source)
	x.call(true, "stop")
	x.review()
	// Prepare the documented home layout only after the reusable enrollment
	// fixture has stopped, with no writer active or outstanding records.
	x.check(!n.active() && n.pending() == 0 && os.Mkdir(unitNode, 0700) == nil &&
		os.Rename(home+"/node-kit", unitNode+"/kit") == nil && os.Rename(nodeTools, unitTools) == nil &&
		os.Rename(n.state, unitState) == nil, "cannot stage the idle synthetic node")
	x.runKit(true, nil, unitNode+"/kit/bluesoc-setup", "verify", "-dir", unitTools)
	review := x.runKit(true, nil, unitService, "review", unitTools, unitState)
	x.check(bytes.Contains(review, []byte("Profile minimal on linux.")), "wrong node scope")
	x.call(false, "run", "--approve", "REPLACE_AFTER_REVIEW")
	x.runKit(false, nil, unitService, "foreground", unitTools, unitState)
	n.unitStatus(false)
	x.check(x.call(true, "status") == "stopped", "unapproved panel started")
	panelArgs := x.unitCommand(x.kit+"/blue-soc-vps.service", panelLine)
	agentArgs := x.unitCommand(unitNode+"/kit/agent.service", agentLine)
	panel := x.runPanel(panelArgs)
	x.send("nginx", "owner-check", object{"method": "GET", "route": "/api/orders", "status": 200, "request_time": 0.024, "request_id": strings.Repeat("a", 32)})
	edgeID := func() string {
		var page struct{ Events []struct{ ID string } }
		x.check(json.Unmarshal(x.service("/site/events?source_id=edge&kind=http_request", nil), &page) == nil && len(page.Events) <= 1,
			"invalid or repeated owner observation")
		if len(page.Events) == 1 {
			return page.Events[0].ID
		}
		return ""
	}
	x.until("one owner observation", func() bool { return edgeID() != "" })
	original := edgeID()
	next := func() *unitJob {
		old, prior := n.unitReceipts(), n.count(source, "heartbeat")
		cmd := x.startCommand(agentArgs)
		x.until("a fresh mTLS receipt and its service heartbeat", func() bool {
			select {
			case <-cmd.done:
				x.t.Fatal("foreground agent exited before the receipt")
			default:
			}
			r := x.readers()[source]
			x.check(r.Invalid+r.Conflicts+r.Duplicates == 0, "invalid or repeated service delivery")
			return n.unitReceipts() > old && n.count(source, "heartbeat") > prior
		})
		return cmd
	}
	agent := next()
	agent.finish(true, 15*time.Second)
	n.unitStatus(false)
	agent = next()
	x.runKit(true, nil, unitService, "pause", unitTools, unitState)
	agent.finish(false, 15*time.Second)
	n.unitStatus(true)
	received := n.unitReceipts()
	panel.finish(true, 40*time.Second)
	x.check(x.call(true, "status") == "stopped", "panel remained active after SIGTERM")
	panel = x.runPanel(panelArgs)
	x.check(edgeID() == original, "panel restart lost the owner observation")
	paused := x.startCommand(agentArgs)
	paused.finish(false, 15*time.Second)
	n.unitStatus(true)
	// Observe a full normal poll after a paused start attempt.
	time.Sleep(6 * time.Second)
	x.check(n.unitReceipts() == received && edgeID() == original, "paused command delivered or panel duplicated a record")
	x.fleet("/revoke", object{"id": n.device.ID})
	panel.finish(true, 40*time.Second)
	x.check(x.call(true, "status") == "stopped", "foreground panel did not stop")
	t.Log("two exact ExecStart commands, explicit approval, mTLS before and after SIGTERM, paused startup, retained owner event")
	t.Log("systemd static verification, user manager and reboot NOT RUN")
}
