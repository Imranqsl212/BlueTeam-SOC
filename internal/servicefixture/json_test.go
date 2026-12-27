package servicefixture

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOneUnambiguousBoundedDocument(t *testing.T) {
	valid := []byte(`{"n":1234567890123456789,"rows":[{"status":1},{"status":2}],"empty":null}`)
	var result map[string]any
	if !DecodeObject(valid, len(valid), &result) || result["n"] != json.Number("1234567890123456789") ||
		DecodeObject(valid, len(valid)-1, &result) {
		t.Fatal("document size or numeric value changed")
	}
	if !DecodeObject([]byte("{}"), 2, &result) {
		t.Fatal("empty single object")
	}
	for _, value := range []string{
		"", "null", "[]", `{"a":`, `{"n":2,"n":1}`, `{"n":2,"\u006e":1}`,
		`{"v":[{},{"a":1,"A":2}]}`, `{"a":{"b":{"c":1,"c":1}}}`,
		`{"v":1} {"v":2}`, `{"x":[]}text`, "{\"x\":\"\xff\"}",
		`{"a":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + "}",
	} {
		if DecodeObject([]byte(value), 1000, &result) {
			t.Fatal("expected inconclusive response")
		}
	}
}
