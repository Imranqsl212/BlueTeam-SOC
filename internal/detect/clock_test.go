package detect

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

// A source's event clock is independent of other collectors. A later log
// from another workspace or device must not evict this one's history.
func TestScopedClockInclusiveBoundary(t *testing.T) {
	for _, scope := range []string{"workspace", "source", "device"} {
		t.Run(scope, func(t *testing.T) {
			text := revA
			event := func(id, stamp string) model.Event {
				return incrementalEvent(id, stamp, "training", "LedgerExport.exe", "")
			}
			if scope == "device" {
				text = strings.Replace(revA, "product: windows", "product: bluesoc-endpoint", 1)
				event = func(id, stamp string) model.Event {
					e := incrementalEvent(id, stamp, "training", "LedgerExport.exe", "")
					e.Product = "bluesoc-endpoint"
					e.Attrs["device_id"] = labDevice
					return e
				}
			}
			e, err := NewIncrementalEvaluator(parsed(t, text), IncrementalConfig{MaxSeen: 2, MaxTracked: 3, Correlation: &WindowCorrelation{Threshold: 2, Window: 30 * time.Second}})
			if err != nil {
				t.Fatal(err)
			}
			first := event("first", "2026-03-10T09:00:00Z")
			boundary := event("second", "2026-03-10T09:00:30Z")
			if r := evaluateIncremental(t, e, first); r.Alert != nil || r.Late {
				t.Fatal("single event was misclassified")
			}
			for i := 0; i < 12; i++ {
				other := event(fmt.Sprintf("noise-%02d", i), "2026-03-10T17:00:00Z")
				other.Attrs["Image"] = "ordinary.exe"
				switch scope {
				case "workspace":
					other.Workspace = other.ID
				case "source":
					other.Source = other.ID
				case "device":
					other.Attrs["device_id"] = fmt.Sprintf("%032x", i+1)
				}
				if r := evaluateIncremental(t, e, other); r.Alert != nil || r.Trace.Match {
					t.Fatal("unrelated source matched")
				}
			}
			got := evaluateIncremental(t, e, boundary)
			if got.Late || got.Alert == nil || !slices.Equal(got.Alert.EvidenceIDs, []string{"first", "second"}) {
				t.Fatal("unrelated clock evicted or aged an on-time match")
			}
			if r := evaluateIncremental(t, e, boundary); !r.Duplicate || r.Alert != nil {
				t.Fatal("boundary retry duplicated alert")
			}
			advance := event("advance", "2026-03-10T09:01:00.000000001Z")
			advance.Attrs["Image"] = "ordinary.exe"
			evaluateIncremental(t, e, advance)
			late := event("late", "2026-03-10T09:00:30Z")
			if r := evaluateIncremental(t, e, late); !r.Late || r.Alert != nil {
				t.Fatal("accepted a match one nanosecond outside its own window")
			}
			stats := e.Stats()
			if stats.Alerts != 1 || stats.Duplicates != 1 || stats.Evicted != 2 || stats.Tracked != 0 || stats.Late != 1 {
				t.Fatal(stats)
			}
		})
	}
}

func TestSourceClockRetentionIsBounded(t *testing.T) {
	cfg := IncrementalConfig{MaxSeen: 2, MaxTracked: 2, Correlation: &WindowCorrelation{Threshold: 2, Window: time.Minute}}
	e, err := NewIncrementalEvaluator(parsed(t, revA), cfg)
	if err != nil {
		t.Fatal(err)
	}
	input := func(id, source, image string) model.Event {
		ev := incrementalEvent(id, "2026-03-10T09:00:00Z", "test", image, "")
		ev.Source = source
		return ev
	}
	for _, source := range []string{"a", "b"} {
		evaluateIncremental(t, e, input("first", source, "LedgerExport.exe"))
	}
	for i := 0; i < 100; i++ {
		source := fmt.Sprintf("noise-%03d", i)
		evaluateIncremental(t, e, input("unrelated", source, "ordinary.exe"))
		if _, err := e.Evaluate(t.Context(), input("blocked", source+"-new", "LedgerExport.exe")); !errors.Is(err, ErrIncrementalCapacity) {
			t.Fatalf("full history lost an independent scope: %v", err)
		}
		if len(e.clocks) > cfg.MaxTracked+cfg.MaxSeen {
			t.Fatal("unbounded clock count", len(e.clocks))
		}
	}
	for _, source := range []string{"a", "b"} {
		advance := input("advance", source, "ordinary.exe")
		advance.TS = "2026-03-10T09:01:01Z"
		evaluateIncremental(t, e, advance)
	}
	for _, source := range []string{"c", "d"} {
		evaluateIncremental(t, e, input("first", source, "ordinary.exe"))
	}
	if len(e.clocks) != cfg.MaxSeen || e.Stats().Tracked != 0 {
		t.Fatal("empty groups retained clocks beyond duplicate history")
	}
	first := input("now-available", "new", "LedgerExport.exe")
	if got := evaluateIncremental(t, e, first); got.Duplicate || !got.Trace.Match {
		t.Fatal("no recovery after a capacity rejection")
	}
}
