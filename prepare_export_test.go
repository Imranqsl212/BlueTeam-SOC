package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceinput"
)

func TestPrepareExportOffline(t *testing.T) {
	t.Chdir(t.TempDir())
	parent, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "OMIT #1")
	if err = privatefs.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "audit.json")
	refs := filepath.Join(dir, "approved.json")
	output := filepath.Join(dir, "ready.jsonl")
	const raw = `{"Records":[{"eventVersion":"1.11","eventID":"07f46df8-e647-47fe-b001-000000000002","eventTime":"2026-03-10T11:00:11Z","eventCategory":"Management","eventSource":"iam.amazonaws.com","eventName":"GetRole","awsRegion":"us-east-1","userIdentity":{"type":"AssumedRole","principalId":"AROATEST0000000000001:OMIT"},"resources":[{"ARN":"arn:aws:iam::000000000000:role/example"}],"readOnly":true,"requestParameters":{"text":"OMIT"}}]}`
	const list = `{"resource_arns":["arn:aws:iam::000000000000:role/example"]}`
	write := func(path, value string) {
		t.Helper()
		if err := privatefs.WriteFile(path, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, value string) {
		t.Helper()
		got, err := privatefs.ReadFile(path, 4096)
		if err != nil || string(got) != value {
			t.Fatal("private file missing, modified or unsafe")
		}
	}
	invoke := func(mode string, args ...string) string {
		t.Helper()
		var stdout bytes.Buffer
		err := runPrepareExport(args, &stdout)
		if mode == "" {
			if err == nil || stdout.Len() != 0 || strings.Contains(err.Error(), "OMIT") || strings.Contains(err.Error(), parent) {
				t.Fatal("failed review returned output or a private value")
			}
			return ""
		}
		var result struct {
			Mode   string `json:"mode"`
			Notice string `json:"notice"`
			serviceinput.ExportReview
		}
		if err != nil || json.Unmarshal(stdout.Bytes(), &result) != nil || result.Mode != mode || result.Rows != 1 ||
			result.WithARN != 1 || result.WithPrincipal != 0 || !strings.Contains(result.Notice, "readable") ||
			len(result.ReviewSHA256) != 64 || strings.Contains(stdout.String(), "OMIT") || strings.Contains(stdout.String(), "arn:aws") {
			t.Fatal("unexpected offline review", err)
		}
		return result.ReviewSHA256
	}
	files := func(count int) {
		t.Helper()
		root, err := os.ReadDir(parent)
		if err != nil || len(root) != 1 {
			t.Fatal("offline command left an unrelated artifact")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != count {
			t.Fatal("partial output or leftover staging file")
		}
	}
	write(source, raw)
	write(refs, list)
	args := []string{"-format", "cloudtrail", "-file", source, "-refs", refs}
	token := invoke("review", args...)
	files(2)
	check(refs, list)
	check(source, raw)
	// The same summary and same reduced bytes are insufficient if the
	// source or reference list changed after review.
	approve := append(args, "-out", output, "-confirm", token)
	write(source, strings.ReplaceAll(raw, "OMIT", "OMITTED"))
	invoke("", approve...)
	write(source, raw)
	write(refs, list+"\n")
	invoke("", approve...)
	write(refs, list)
	invoke("", append(args, "-out", output)...)
	invoke("", append(args, "-confirm", token)...)
	invoke("", append(args, "-out", output, "-confirm", "OMIT")...)
	invoke("", append(args, "-format", "cloudtrail")...)
	invoke("", append(args, "-db", output)...)
	invoke("", append(args, "-out", filepath.Join(dir, "wrong.ext"), "-confirm", token)...)
	files(2)
	if invoke("written", approve...) != token {
		t.Fatal("review changed on write")
	}
	check(source, raw)
	check(refs, list)
	prepared, err := privatefs.ReadFile(output, 4096)
	if err != nil || !bytes.Contains(prepared, []byte("role/example")) ||
		bytes.Contains(prepared, []byte("OMIT")) || bytes.Contains(prepared, []byte("principalId")) {
		t.Fatal("wrong reference scope or unsafe destination")
	}
	files(3)
	// An occupied name survives even a correctly approved request.
	write(output, "already here")
	invoke("", approve...)
	files(3)
	check(output, "already here")
}

func TestPrepareExportCloudflarePrivacy(t *testing.T) {
	raw, err := os.ReadFile("internal/serviceinput/testdata/cloudflare.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "OMIT exports")
	if err = privatefs.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "OMIT.jsonl")
	output := filepath.Join(dir, "prepared.jsonl")
	refuseValues := func(text string) {
		t.Helper()
		for _, private := range []string{"OMIT", dir, source, output, "0123456789abcdef", "omit.invalid", "RayID", "ClientIP", "192.0.2.17"} {
			if strings.Contains(text, private) {
				t.Fatal("a private source value reached review output")
			}
		}
	}
	save := func(data []byte) {
		t.Helper()
		if err := privatefs.WriteFile(source, data); err != nil {
			t.Fatal(err)
		}
	}
	run := func(mode string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		err := runPrepareExport(args, &out)
		refuseValues(out.String())
		if err != nil {
			refuseValues(err.Error())
		}
		if mode == "" {
			if err == nil || out.Len() != 0 {
				t.Fatal("unexpected output for a rejected selection")
			}
			return ""
		}
		var summary struct {
			Mode string
			serviceinput.ExportReview
		}
		if err != nil || json.Unmarshal(out.Bytes(), &summary) != nil || summary.Mode != mode ||
			summary.Format != "cloudflare" || summary.Rows != 3 || summary.EdgeActions["block"] != 2 || summary.EdgeActions["log"] != 1 ||
			len(summary.ReviewSHA256) != 64 {
			t.Fatal("wrong Cloudflare review")
		}
		return summary.ReviewSHA256
	}
	args := []string{"-format", "cloudflare", "-file", source}
	save(raw)
	approval := run("review", args...)
	approved := append(args, "-out", output, "-confirm", approval)
	run("", append(args, "-refs", source)...)
	run("", "-format", "cloudflare", "-file", filepath.Join(dir, "OMIT.json.gz"))
	save(bytes.ReplaceAll(raw, []byte("192.0.2.17"), []byte("192.0.2.18")))
	run("", approved...)
	save(bytes.ReplaceAll(raw, []byte(`"waf"`), []byte(`"OMIT"`)))
	run("", approved...)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("partial or unapproved output")
	}
	save(raw)
	if run("written", approved...) != approval {
		t.Fatal("unexpected approval change")
	}
	run("", approved...)
	got, err := privatefs.ReadFile(output, serviceinput.MaxExportBytes)
	if err != nil {
		t.Fatal(err)
	}
	refuseValues(string(got))
	_, want, err := serviceinput.PrepareExport("cloudflare", raw, nil)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("CLI output differs from the reviewed selection")
	}
	current, err := privatefs.ReadFile(source, serviceinput.MaxExportBytes)
	if err != nil || !bytes.Equal(current, raw) {
		t.Fatal("the review changed the selected file")
	}
}

func TestPrepareExportRequiresExplicitPrivateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatefs.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	const row = `{"Type":"container","Action":"start","Actor":{"ID":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"},"timeNano":1773140409123456789}`
	input := filepath.Join(dir, "selected.jsonl")
	if err := privatefs.WriteFile(input, []byte(row)); err != nil {
		t.Fatal(err)
	}
	check := func(path string, want bool) {
		t.Helper()
		var output bytes.Buffer
		err := runPrepareExport([]string{"-format", "docker", "-file", path}, &output)
		if (err == nil) != want || (output.Len() > 0) != want || want && !strings.Contains(output.String(), "Container IDs") {
			t.Fatal("unexpected export path decision", err)
		}
	}
	check(input, true)
	check(filepath.Base(input), false)
	for _, name := range []string{"selected.log", "token.json", ".env.jsonl"} {
		path := filepath.Join(dir, name)
		if err := privatefs.WriteFile(path, []byte(row)); err != nil {
			t.Fatal(err)
		}
		check(path, false)
	}
	if runtime.GOOS == "windows" {
		return
	}
	alias := filepath.Join(dir, "alias.jsonl")
	if err := os.Symlink(input, alias); err != nil {
		t.Fatal(err)
	}
	check(alias, false)
	if err := os.Chmod(input, 0644); err != nil {
		t.Fatal(err)
	}
	check(input, false)
	if err := os.Chmod(input, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	check(input, false)
}
