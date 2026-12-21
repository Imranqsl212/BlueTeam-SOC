package evtx

import (
	"os"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

// The native adapter test checks this exact projection byte for byte. Go
// tests can exercise its consumer without installing the optional parser.
func TestProjectedSysmon(t *testing.T) {
	sample, err := os.ReadFile("testdata/projected.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines, err := readers.Convert("sysmon", string(sample))
	if err != nil {
		t.Fatal(err)
	}
	var e model.Event
	scope := ingest.Settings{Workspace: "offline", Source: "fixture"}
	result, err := ingest.Read(strings.NewReader(lines), scope, time.Unix(0, 0), func(row model.Event, _ []byte) (string, error) {
		e = row
		return "accepted", nil
	})
	if err != nil || result.Accepted != 1 || e.Host != "TRAINING-EVTX" || e.TS != "2026-03-10T09:00:40Z" || e.Proc == "" || e.Parent == "" || e.Attrs["original"] != strings.TrimSuffix(string(sample), "\n") {
		t.Fatalf("EVTX adapter failed importer: %+v %v", result, err)
	}
	text, err := os.ReadFile("../../testdata/third-export/rule-b.yml")
	if err != nil {
		t.Fatal(err)
	}
	rule, err := detect.Parse(string(text))
	if err != nil {
		t.Fatal(err)
	}
	if got := rule.Eval(e); !got.Match {
		t.Fatalf("expected a matching process, got %+v", got)
	}
}
