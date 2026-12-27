//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"bluesoc/internal/serviceinput"
)

// These are fixed test inputs. A separate test compares them with both
// guides. Never execute arbitrary shell commands extracted from Markdown.
var pairSteps = []string{
	`umask 077 &&
sample="$HOME/blue-pair-sample" &&
mkdir -m 700 "$sample" &&
printf '%s\n' '{"ts":"2026-03-10T11:01:09Z","id":"edge-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"request_time":0.024}' > "$sample/nginx.jsonl" &&
printf '%s\n' '{"ts":"2026-03-10T11:01:08.999Z","id":"app-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"latency_ms":18}' > "$sample/app.jsonl"`,
	`./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders`,
	`./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders -trust-gateway`,
}

// Establish the runtime baseline before the first CLI process. The control
// lists one test without invoking a product, a setup command or a collector.
func (x *trial) reviewControl() reviewHome {
	x.t.Helper()
	x.check(os.Mkdir(x.root, 0700) == nil, "cannot create an empty private review home")
	start, err := inspectReviewHome(x.root, "", false)
	x.check(err == nil, "review home was not initially empty")
	probe, err := os.Executable()
	x.check(err == nil, "cannot locate the list-only control")
	name := x.t.Name()
	control := exec.CommandContext(x.t.Context(), probe, "-test.list", "^"+name+"$")
	control.Dir = x.kit
	control.Env = append(os.Environ(), "HOME="+x.root)
	out, err := control.CombinedOutput()
	x.check(err == nil && string(out) == name+"\n", "list-only review control failed")
	translated := runtime.GOARCH == "amd64" && os.Getenv("GUEST_TRANSLATED") == "yes"
	baseline, err := inspectReviewHome(x.root, "", translated)
	x.check(err == nil && os.SameFile(start.root, baseline.root), "unexpected state from the list-only control")
	x.t.Logf("before CLI: translated=%t empty runtime directories=%t", translated, baseline.cache != nil)
	return baseline
}

func TestPackagedCheckPair(t *testing.T) {
	if os.Getenv("CHECK_PAIR") != "yes" {
		t.Fatal("use the isolated --verify-pair stage")
	}
	x := newTrial(t, "pair-guide", 0)
	baseline := x.reviewControl()
	dir := x.root + "/blue-pair-sample"
	run := func(index, status int) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", pairSteps[index])
		cmd.Dir = x.kit
		cmd.Env = append(os.Environ(), "HOME="+x.root, "sample="+dir)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		x.check(baseline.unchanged(x.root, "blue-pair-sample"), "pair review changed the private home")
		x.check(cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == status && (err != nil) == (status != 0), "unexpected guide command status")
		x.check((status == 0 && stderr.Len() == 0) || (status != 0 && len(output) == 0), "unexpected guide command diagnostics")
		if index > 0 {
			for _, hidden := range []string{home, "1111222233334444", "/api/orders", "edge-1", "app-1", "2026-03-10"} {
				x.check(!strings.Contains(string(output)+stderr.String(), hidden), "command printed a sample value")
			}
		}
		return output
	}
	files := func(path string) []string {
		entries, err := os.ReadDir(path)
		x.check(err == nil, "cannot verify private directory contents")
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}
	kit := strings.Join(files(x.kit), "\n")
	run(0, 0)
	read := func(name string) []byte {
		info, err := os.Lstat(dir + "/" + name)
		x.check(err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0600, "sample file is not private")
		data, err := os.ReadFile(dir + "/" + name)
		x.check(err == nil && len(data) > 0, "cannot verify sample bytes")
		return data
	}
	edge, app := read("nginx.jsonl"), read("app.jsonl")
	run(0, 1)
	review := func(index int) serviceinput.PairReview {
		var report serviceinput.PairReview
		x.check(json.Unmarshal(run(index, 0), &report) == nil && report.Next.Guidance != "", "invalid packaged review")
		return report
	}
	a, b := review(1), review(2)
	x.check(!a.TrustGateway && a.Paired == 0 && a.Nginx.IgnoredID == 1 && a.App.IgnoredID == 1 && a.Next.Code == "verify_gateway", "untrusted package review changed")
	x.check(b.TrustGateway && b.Paired == 1 && b.Counted == 1 && b.Next.Code == "review_registration", "trusted package review did not join both samples")
	x.check(bytes.Equal(edge, read("nginx.jsonl")) && bytes.Equal(app, read("app.jsonl")) && len(files(dir)) == 2 && baseline.unchanged(x.root, "blue-pair-sample") && kit == strings.Join(files(x.kit), "\n"), "review modified an export or created state")
	x.check(os.WriteFile(dir+"/app.jsonl", bytes.TrimSuffix(app, []byte{'\n'}), 0600) == nil, "cannot prepare a partial line")
	run(2, 2)
	t.Log("packaged CLI matched both owner guides, preserved private samples and refused an incomplete line")
}

var firewallSteps = []string{
	`./bluesoc-lite prepare-export -format cloudflare -file "$HOME/blue-export/firewall.jsonl"`,
	`./bluesoc-lite prepare-export -format cloudflare -file "$HOME/blue-export/firewall.jsonl" -out "$HOME/blue-export/ready.jsonl" -confirm REVIEW_SHA256`,
}

func TestPackagedPrepareExport(t *testing.T) {
	if os.Getenv("CHECK_EXPORTS") != "yes" {
		t.Fatal("use the isolated --verify-exports stage")
	}
	x := newTrial(t, "prepare-guide", 0)
	baseline := x.reviewControl()
	dir := x.root + "/blue-export"
	x.check(os.Mkdir(dir, 0700) == nil, "cannot prepare the private sample directory")
	type summary struct {
		Mode string
		serviceinput.ExportReview
	}
	for _, sample := range []struct{ format, kind, ts, suffix, input string }{
		{"docker", "container_start", "2026-03-10T11:00:09.123456789Z", ".jsonl", `{"Type":"container","Action":"start","Actor":{"Attributes":{"name":"OMIT"},"ID":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"},"time":1773140409,"timeNano":1773140409123456789}`},
		{"cloudtrail", "cloud_management", "2026-03-10T11:00:10Z", ".json", `{"Records":[{"eventVersion":"1.10","eventID":"07f46df8-e647-47fe-b001-000000000001","eventTime":"2026-03-10T11:00:10Z","eventCategory":"Management","eventSource":"iam.amazonaws.com","eventName":"UpdateRole","awsRegion":"us-east-1","userIdentity":{"type":"AssumedRole","principalId":"AROATEST0000000000001:example"},"resources":[{"ARN":"arn:aws:iam::000000000000:role/example"}],"readOnly":false}]}`},
		{"cloudflare", "edge_decision", "2026-03-10T11:00:00.000000001Z", ".jsonl", `{"Kind":"firewall","Datetime":1773140400000000001,"Source":"waf","Action":"block","MatchIndex":0,"RayID":"0123456789abcdef","ClientIP":"192.0.2.17","ClientRequestHost":"omit.invalid","ClientRequestPath":"/OMIT","ClientRequestQuery":"person=OMIT","ClientRequestUserAgent":"OMIT","ZoneName":"omit.invalid","Metadata":{"synthetic":"OMIT"}}`},
	} {
		t.Log("checking packaged export", sample.format)
		source := dir + "/" + sample.format + sample.suffix
		dest := dir + "/" + sample.format + "-ready.jsonl"
		if sample.format == "cloudflare" {
			source = dir + "/firewall.jsonl"
			dest = dir + "/ready.jsonl"
		}
		raw := []byte(sample.input + "\n")
		x.check(os.WriteFile(source, raw, 0600) == nil, "cannot create private synthetic export")
		hidden := []string{home, "OMIT", "AROATEST", "arn:aws:", "0123456789abcdef", "omit.invalid", "192.0.2.17"}
		private := func(data []byte, markers ...string) {
			for _, marker := range markers {
				x.check(!bytes.Contains(data, []byte(marker)), "export included a private sample value")
			}
		}
		read := func(path string) []byte {
			st, err := os.Lstat(path)
			x.check(err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0600, "export file is not private")
			data, err := os.ReadFile(path)
			x.check(err == nil && len(data) > 0, "cannot read an export file")
			return data
		}
		run := func(mode, confirm string) summary {
			args := []string{"prepare-export", "-format", sample.format, "-file", source}
			if confirm != "" {
				args = append(args, "-out", dest, "-confirm", confirm)
			}
			var cmd *exec.Cmd
			if sample.format == "cloudflare" {
				step := firewallSteps[0]
				if confirm != "" {
					// Keep the local digest in a quoted shell variable.
					step = strings.Replace(firewallSteps[1], "REVIEW_SHA256", `"$confirm"`, 1)
				}
				cmd = exec.CommandContext(t.Context(), "/bin/sh", "-c", step)
				cmd.Dir = x.kit
			} else {
				cmd = exec.CommandContext(t.Context(), x.kit+"/bluesoc-lite", args...)
				cmd.Dir = x.root
			}
			cmd.Env = append(os.Environ(), "HOME="+x.root, "confirm="+confirm)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			x.check(baseline.unchanged(x.root, "blue-export"), "export command changed the private home")
			x.check(cmd.ProcessState != nil, "packaged CLI failed to start")
			private(append(output, stderr.Bytes()...), append(hidden, "07f46df8-e647", "001122334455")...)
			if mode == "refused" {
				x.check(err != nil && cmd.ProcessState.ExitCode() == 2 && len(output) == 0 && stderr.Len() > 0, "unexpected export refusal")
				return summary{}
			}
			var got summary
			x.check(err == nil && stderr.Len() == 0 && json.Unmarshal(output, &got) == nil && got.Mode == mode &&
				got.Format == sample.format && len(got.ReviewSHA256) == 64 && got.Rows == 1 && got.Repeated == 0 && got.Kinds[sample.kind] == 1, "unexpected approval summary")
			return got
		}
		r := run("review", "")
		_, err := os.Lstat(dest)
		x.check(os.IsNotExist(err), "unapproved export was written")
		run("refused", strings.Repeat("0", 64))
		_, err = os.Lstat(dest)
		x.check(os.IsNotExist(err), "unmatched approval wrote an export")
		got := run("written", r.ReviewSHA256)
		data := read(dest)
		private(data, hidden...)
		x.check(got.ReviewSHA256 == r.ReviewSHA256 && r.Bytes == len(data) && bytes.Count(data, []byte{'\n'}) == 1 && data[len(data)-1] == '\n', "prepared export changed")
		b := serviceinput.Binding{Format: sample.format, Workspace: "svc-site", Service: "site", Environment: "production", Host: "sample", Source: sample.format}
		normalized, err := serviceinput.Normalize(b, data[:len(data)-1])
		var observation struct{ Kind, TS string }
		x.check(err == nil && json.Unmarshal(normalized, &observation) == nil && observation.Kind == sample.kind && observation.TS == sample.ts, "prepared export changed the kind or clock")
		run("refused", r.ReviewSHA256)
		x.check(bytes.Equal(read(source), raw) && bytes.Equal(read(dest), data), "command modified the input or replaced an existing export")
	}
	files, err := os.ReadDir(dir)
	x.check(err == nil && len(files) == 6, "unexpected files after preparation")
	x.check(baseline.unchanged(x.root, "blue-export"), "unexpected state appeared in the sample account")
	t.Log("packaged CLI verified three offline formats, private approval, exact clocks, immutable sources and refusal to overwrite")
}
