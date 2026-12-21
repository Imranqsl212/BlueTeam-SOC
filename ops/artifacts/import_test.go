package artifacts_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// The example is emitted by the optional Python worker and checked against
// it in test_match_file.py. The regular Go suite needs no native YARA engine.
func TestArtifactJSONL(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("example/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	expected := fmt.Sprintf("%x", sha256.Sum256(read("synthetic.txt")))
	rule := fmt.Sprintf("%x", sha256.Sum256(read("notice.yar")))
	summary, err := ingest.Read(bytes.NewReader(read("review.jsonl")), ingest.Settings{Workspace: "lesson", Source: "case-review"}, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		if e.Kind != "artifact_review" || e.Host != "training-host" || e.Product != "soc-artifacts" || e.Attrs["artifact_sha256"] != expected ||
			e.Attrs["rule_sha256"] != rule || e.Attrs["matched"] != true || e.Attrs["evidence_id"] != "report-1" {
			t.Fatalf("unexpected artifact observation %v", e)
		}
		return "accepted", nil
	})
	if err != nil || summary.Accepted != 1 || summary.Invalid != 0 {
		t.Fatal(summary, err)
	}
}
