package localmodel

import (
	"os"
	"testing"
)

var all = []string{"Correlation", "Alternative", "Uncertainty"}

func TestLiveOllama(t *testing.T) {
	url, model := os.Getenv("BLUESOC_TEST_OLLAMA"), os.Getenv("BLUESOC_TEST_MODEL")
	if url == "" && model == "" {
		t.Skip("set BLUESOC_TEST_OLLAMA and BLUESOC_TEST_MODEL to use an installed local model")
	}
	client, err := New(url, model)
	if err != nil {
		t.Fatal(err)
	}
	pair := []string{"Correlation", "Uncertainty"}
	var correct, in, out int
	var elapsed int64
	for _, tt := range []struct {
		key   string
		kinds []string
		want  int
	}{
		{"lineage", all, 0}, {"contrast", all, 1}, {"gap", all, 2}, {"next", all, 2},
		{"lineage", pair, 0}, {"contrast", pair, 0}, {"gap", pair, 1}, {"next", pair, 1},
	} {
		got, err := client.Select(t.Context(), tt.key, tt.kinds)
		if err != nil {
			t.Error(tt.key, err)
			continue
		}
		t.Logf("%s model=%s choices=%d index=%d expected=%d prompt=%d generated=%d elapsed_ms=%d monetary_cost=unknown", tt.key, got.Model, len(tt.kinds), got.Index, tt.want, got.InputTokens, got.OutputTokens, got.ElapsedMS)
		in += got.InputTokens
		out += got.OutputTokens
		elapsed += got.ElapsedMS
		if got.Index != tt.want {
			t.Error("incorrect candidate")
		} else {
			correct++
		}
	}
	t.Logf("correct=%d/8 prompt=%d generated=%d elapsed_ms=%d monetary_cost=unknown", correct, in, out, elapsed)
}
