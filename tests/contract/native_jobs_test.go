package contract_test

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Validate the dormant job definition in the source distribution. A syntax
// check never counts as an installation on any of the listed platforms.
func TestPrivateNativeJobs(t *testing.T) {
	data, err := os.ReadFile("../../ops/ci/services-native.yml")
	if err != nil {
		t.Fatal(err)
	}
	var definition struct {
		On          map[string]any
		Permissions map[string]string
		Jobs        map[string]struct {
			Strategy struct {
				Matrix struct {
					Include []struct{ Runner, Target string }
				}
			}
			Steps []struct {
				Uses, Shell, Run string
				With             map[string]any
			}
		}
	}
	if err := yaml.Unmarshal(data, &definition); err != nil {
		t.Fatal(err)
	}
	if _, ok := definition.On["workflow_dispatch"]; !ok || len(definition.On) != 1 ||
		len(definition.Permissions) != 1 || definition.Permissions["contents"] != "read" || len(definition.Jobs) != 1 {
		t.Fatal("private jobs must be manually dispatched and read-only")
	}
	job := definition.Jobs["lite"]
	var targets []string
	for _, runner := range job.Strategy.Matrix.Include {
		if runner.Runner == "" {
			t.Fatal("missing runner")
		}
		targets = append(targets, runner.Target)
	}
	slices.Sort(targets)
	if !slices.Equal(targets, strings.Fields("darwin-amd64 darwin-arm64 linux-amd64 linux-arm64 windows-amd64")) {
		t.Fatal("native targets", targets)
	}
	allowed := regexp.MustCompile("^actions/(checkout|setup-node|setup-go|setup-python)@[a-f0-9]{40}$")
	commands := ""
	for _, step := range job.Steps {
		if step.Uses != "" {
			if !allowed.MatchString(step.Uses) || strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["persist-credentials"] != false {
				t.Fatalf("unreviewed runner step %s", step.Uses)
			}
			continue
		}
		if step.Run == "" || step.Shell != "bash" && step.Shell != "powershell" {
			t.Fatal("expected a named script interpreter")
		}
		commands += step.Run
		if step.Shell == "bash" && runtime.GOOS != "windows" {
			cmd := exec.Command("bash", "-n")
			cmd.Env = []string{"LC_ALL=C"}
			cmd.Stdin = strings.NewReader(step.Run)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("shell syntax: %s %v", out, err)
			}
		}
	}
	for _, expected := range []string{"GOHOSTARCH", "--candidate", "--offline", "-LocalKit", "-ExpectedRevision", "npm run typecheck"} {
		if !strings.Contains(commands, expected) {
			t.Fatal("missing native check", expected)
		}
	}
	for _, unsafe := range []string{"--online", "-Online", "git push", "gh release", "soc-observe start"} {
		if strings.Contains(commands, unsafe) {
			t.Fatal("unexpected external or collector step", unsafe)
		}
	}
}
