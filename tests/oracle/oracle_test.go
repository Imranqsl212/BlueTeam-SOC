// Package oracle checks the published answers independently. It uses no
// application packages or YAML parser. It is not the detector or an API.
package oracle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestExactSource(t *testing.T) {
	// The internal execution brief is deliberately excluded from public source
	// archives. Pin the reviewed public fixture bytes here so clean-room tests
	// retain the same independent tamper check without packaging that prompt.
	for file, want := range map[string]string{
		"../../testdata/third-export/events.jsonl": "73a184e8b016b6e25e8150d886764403a87aea6bd230ac38c98cb83539678435",
		"../../testdata/third-export/rule-a.yml":   "af494748f3869b9adb1187d519cde8e6f3527553d0e83e7e7d449d732431f800",
		"../../testdata/third-export/rule-b.yml":   "3a81824c7f01af6a58b7340d51f7edb9c67d11ce115e6438882f8784a1b64b32",
		"third-export.json":                        "ac84c22d2da8ed3a1d8fc24557e91a19e3962e7d525e5ccfe9162768c107f59c",
	} {
		sum := sha256.Sum256(read(t, file))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s differs from the frozen public acceptance fixture: got %s", file, got)
		}
	}
}

type event struct {
	ID, Host, Kind, Product, Image, ParentImage string
	TS                                          time.Time
}

type answer struct {
	Accepted, Duplicates int
	Order                []string   `json:"event_order"`
	A                    []string   `json:"matches_A"`
	B                    []string   `json:"matches_B"`
	Removed              []string   `json:"removed_by_B"`
	Added                []string   `json:"added_by_B"`
	Groups               [][]string `json:"groups_A"`
	Routine              []string   `json:"routine"`
	Review               []string   `json:"review_required"`
}

// These two cases have one user and one source each. Compare the final path
// component directly to avoid sharing any expression logic with the evaluator.
func executable(path, want string) bool {
	i := strings.LastIndexByte(path, '\\')
	return i >= 0 && strings.EqualFold(path[i+1:], want)
}

func derive(t *testing.T, raw []byte) answer {
	var rows []event
	seen := map[string][]byte{}
	out := answer{Added: []string{}}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		row := event{Product: "windows"}
		if err := json.Unmarshal(line, &row); err != nil || row.TS.IsZero() || row.ID == "" {
			t.Fatalf("invalid fixture %q: %v", line, err)
		}
		if first, ok := seen[row.ID]; ok {
			if !bytes.Equal(first, line) {
				t.Fatalf("conflicting duplicate %q", row.ID)
			}
			out.Duplicates++
			continue
		}
		seen[row.ID] = line
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b event) int {
		if a.TS.Equal(b.TS) {
			return strings.Compare(a.ID, b.ID)
		}
		return a.TS.Compare(b.TS)
	})
	out.Accepted = len(rows)
	type bucket struct {
		host     string
		interval int64
	}
	group := map[bucket]int{}
	for _, r := range rows {
		out.Order = append(out.Order, r.ID)
		if r.Kind != "process_start" || r.Product != "windows" || !executable(r.Image, "LedgerExport.exe") {
			continue
		}
		out.A = append(out.A, r.ID)
		key := bucket{r.Host, r.TS.Unix() / 300}
		i, ok := group[key]
		if !ok {
			i = len(out.Groups)
			group[key] = i
			out.Groups = append(out.Groups, nil)
		}
		out.Groups[i] = append(out.Groups[i], r.ID)
		if executable(r.ParentImage, "SheetViewer.exe") {
			out.B = append(out.B, r.ID)
		} else {
			out.Removed = append(out.Removed, r.ID)
		}
	}
	return out
}

func TestIndependentAnswers(t *testing.T) {
	for _, name := range []string{"third-export", "held-out"} {
		t.Run(name, func(t *testing.T) {
			var want answer
			if err := json.Unmarshal(read(t, name+".json"), &want); err != nil {
				t.Fatal(err)
			}
			got := derive(t, read(t, "../../testdata/"+name+"/events.jsonl"))
			if name == "third-export" {
				want.Groups = [][]string{{"e03", "e04", "e06"}}
				// Score only labeled candidates. An unlabeled observation
				// cannot be counted as a true or false negative.
				for revision, ids := range map[string][]string{"A": got.A, "B": got.B} {
					tp, fp, fn := 0, 0, 0
					for _, id := range want.Review {
						if slices.Contains(ids, id) {
							tp++
						} else {
							fn++
						}
					}
					for _, id := range want.Routine {
						if slices.Contains(ids, id) {
							fp++
						}
					}
					if len(want.Review)+len(want.Routine) != 3 || tp != 1 || fn != 0 || fp != map[string]int{"A": 2, "B": 0}[revision] {
						t.Errorf("%s: TP=%d FP=%d FN=%d", revision, tp, fp, fn)
					}
				}
				want.Routine, want.Review = nil, nil
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
