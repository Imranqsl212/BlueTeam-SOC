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

func TestCheckPairOffline(t *testing.T) {
	t.Chdir(t.TempDir())
	parent, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "OMIT sample")
	if err = privatefs.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	const hidden = "0123456789abcdef0123456789abcdef"
	const base = `{"ts":"2026-03-10T11:01:09Z","request_id":"` + hidden + `","method":"GET","route":"/orders","status":200,"private":"OMIT",`
	ng, app := filepath.Join(dir, "OMIT-nginx.jsonl"), filepath.Join(dir, "OMIT-app.jsonl")
	data := map[string]string{
		ng:  base + `"request_time":0.024}` + "\n",
		app: base + `"latency_ms":18}` + "\r\n",
	}
	for path, value := range data {
		if err := privatefs.WriteFile(path, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	review := func(ok bool, args ...string) serviceinput.PairReview {
		t.Helper()
		var out bytes.Buffer
		err := runCheckPair(args, &out)
		if (err == nil) != ok || (out.Len() != 0) != ok {
			t.Fatalf("unexpected result for %d options, wanted success %v", len(args), ok)
		}
		result := out.String()
		if err != nil {
			result = err.Error()
		}
		for _, omit := range []string{dir, parent, hidden, "OMIT", "/orders", "2026-03-10"} {
			if strings.Contains(result, omit) {
				t.Fatal("sample content or path appeared in output")
			}
		}
		var r serviceinput.PairReview
		if ok && json.Unmarshal(out.Bytes(), &r) != nil {
			t.Fatal("invalid review JSON")
		}
		return r
	}
	good := []string{"-nginx", ng, "-app", app, "-route", "/orders"}
	first := review(true, good...)
	if first.Paired != 0 || first.App.IgnoredID != 1 || first.Nginx.IgnoredID != 1 || first.Next.Code != "verify_gateway" {
		t.Fatal(first)
	}
	if review(true, append(good, "-trust-gateway=false")...) != first {
		t.Fatal("false enabled trust")
	}
	other := review(true, append(good, "-route", "/", "-trust-gateway")...)
	if other.Paired != 1 || other.Next.Code != "review_registration" || !other.TrustGateway {
		t.Fatal(other)
	}
	for _, extra := range [][]string{
		{"-db", app}, {"-service-inputs", app}, {"-follow"}, {"-apply"}, {"-out", app}, {"-nginx", ng},
		{"-trust-gateway", "-trust-gateway=false"}, {"-trust-gateway=OMIT"}, {"-route", "/orders"},
		{"-route", "/OMIT?q=1"}, {"-OMIT"}, {"--", "OMIT"},
	} {
		review(false, append(good, extra...)...)
	}
	review(false, good[0:4]...)
	review(false, good[2:]...)
	review(false, "-nginx", ng, "-app", ng, "-route", "/")
	for _, path := range []string{"OMIT.jsonl", filepath.Join(dir, "OMIT.log"), filepath.Join(dir, "missing.jsonl")} {
		review(false, "-nginx", path, "-app", app, "-route", "/")
		review(false, "-nginx", ng, "-app", path, "-route", "/")
	}
	for path, want := range data {
		got, err := privatefs.ReadFile(path, serviceinput.MaxPairBytes)
		if err != nil || string(got) != want {
			t.Fatal("selected sample changed")
		}
	}
	for path, n := range map[string]int{parent: 1, dir: 2} {
		files, err := os.ReadDir(path)
		if err != nil || len(files) != n {
			t.Fatal("unexpected file or database after review")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(app, 0644); err != nil {
			t.Fatal(err)
		}
		review(false, good...)
		if err := os.Chmod(app, 0600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.jsonl")
		if err := os.Symlink(ng, link); err != nil {
			t.Fatal(err)
		}
		review(false, "-nginx", link, "-app", app, "-route", "/")
	}
}
