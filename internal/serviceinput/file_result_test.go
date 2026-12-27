package serviceinput_test

import (
	"encoding/json"
	"strings"
	"testing"

	"bluesoc/internal/serviceinput"
)

func TestFileResultNeedsPrivateBindingAndDropsOtherFields(t *testing.T) {
	const row = `{"ts":"2026-06-20T14:16:00Z","kind":"file_check","file_label":"release","id":"fleet-123","integrity":"match","path":"omit","note":"private"}`
	target := serviceinput.Binding{Workspace: "svc-ops", Service: "store", Environment: "prod", Source: "node", Host: "web", Format: "linux"}
	for _, label := range []string{"", "none", "release/2"} {
		target.FileLabel = label
		if _, err := serviceinput.Normalize(target, []byte(row)); err == nil {
			t.Fatal("unbound result was accepted", label)
		}
	}
	target.FileLabel = "release"
	public, err := json.Marshal(target)
	if err != nil || strings.Contains(string(public), "release") {
		t.Fatal("private authorization serialized")
	}
	if err = json.Unmarshal(append(public[:len(public)-1], []byte(`,"FileLabel":"fake"}`)...), &target); err != nil || target.FileLabel != "release" {
		t.Fatal("caller can grant itself a file selection")
	}
	for _, invalid := range []string{
		strings.Replace(row, `,"id":"fleet-123"`, "", 1),
		strings.Replace(row, "match", "latest", 1),
		strings.Replace(row, `,"file_label":"release"`, "", 1),
	} {
		if _, err := serviceinput.Normalize(target, []byte(invalid)); err == nil {
			t.Fatal("incomplete result accepted")
		}
	}
	raw, err := serviceinput.Normalize(target, []byte(row))
	if err != nil || strings.Contains(string(raw), "omit") || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"integrity":"match"`) {
		t.Fatal("file result was not minimized")
	}
}
