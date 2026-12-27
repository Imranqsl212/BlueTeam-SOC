//go:build servicevolume

package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	samples "bluesoc/tests/serviceinput"
)

// This opt-in storage exercise uses the ordinary HTTP import and search
// handlers against one disposable Lite database. No request leaves httptest.
// The input timestamps and first/middle/last request keys are deterministic.
// Durations are observations, not release thresholds or a traffic capacity.
func TestServiceVolumeAtRowLimit(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app")
	end := time.Date(2025, 7, 6, 12, 0, 0, 0, time.UTC)
	const groups = 100
	var first []samples.Sample
	var keys []string
	var imports []time.Duration
	for i := range groups {
		var batch []samples.Sample
		for j := range 25 {
			n := 25*i + j
			block := samples.Control(end.Add(time.Duration(n) * time.Minute))
			batch = append(batch, block...)
			if n == 0 || n == 1250 || n == 2499 {
				var key struct {
					ID string `json:"request_id"`
				}
				if json.Unmarshal(block[0].Row, &key) != nil || len(key.ID) != 32 {
					t.Fatal("missing request key")
				}
				keys = append(keys, key.ID)
			}
			if n == 0 {
				first = block
			}
		}
		started := time.Now()
		result := f.importSamples(w, "shop", batch, "nginx", "app")
		imports = append(imports, time.Since(started))
		for _, k := range []string{"nginx", "app"} {
			if row := result[k]; row.Accepted != 500 || row.Invalid+row.Duplicates+row.Conflicts != 0 {
				t.Fatal("incomplete page", i, k, row)
			}
		}
		if (i+1)%25 == 0 {
			t.Logf("volume %d committed", 1000*(i+1))
		}
	}
	status := f.storage()
	if status.Records != 100000 || status.WorkspaceRecords != serviceRowLimit || status.Protected != 2 || status.Expired != 0 {
		t.Fatal(status)
	}
	// An extra unique observation cannot silently replace the oldest
	// record. An already accepted page remains idempotent even at capacity.
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error { return f.s.serviceCapacity(tx, w, 1, 80) }); !errors.Is(err, errServiceCapacity) {
		t.Fatal(err)
	}
	for _, result := range f.importSamples(w, "shop", first, "nginx", "app") {
		if result.Duplicates != 20 || result.Accepted+result.Invalid+result.Conflicts != 0 {
			t.Fatal(result)
		}
	}
	summary := func(samples []time.Duration) []float64 {
		values := slices.Sorted(slices.Values(samples))
		var out []float64
		for _, p := range []int{50, 95, 99} {
			v := values[(len(values)*p+99)/100-1]
			out = append(out, float64(v.Microseconds())/1000)
		}
		return out
	}
	var times []time.Duration
	for j := range 10 {
		for i := range keys {
			key := keys[(i+j)%len(keys)]
			started := time.Now()
			var page servicePage
			f.call(w, "services/shop/events?request_id="+key, nil, 200, &page)
			times = append(times, time.Since(started))
			if page.Next != "" || len(page.Events) != 2 || page.Events[0].Attrs["request_id"] != key ||
				page.Events[1].Attrs["request_id"] != key || page.Events[0].Attrs["reader"] == page.Events[1].Attrs["reader"] {
				t.Fatal("lookup returned an incorrect or incomplete request")
			}
		}
	}
	size := func() int64 {
		var n int64
		if err := f.s.DB.QueryRow(`SELECT page_count*page_size FROM pragma_page_count,pragma_page_size`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	database := size()
	t.Logf("volume lookups done, p50/p95/p99 %v", summary(times))
	past := time.Now().UTC().Add(-48 * time.Hour)
	f.ageReceipts(past)
	started := time.Now()
	preview := f.reviewAge(24)
	review := time.Since(started)
	if preview.Eligible != 99998 || preview.Protected != 2 {
		t.Fatal(preview)
	}
	started = time.Now()
	after := f.expire(preview)
	apply := time.Since(started)
	if after.Expired != 1000 || after.Records != 99000 || after.Eligible != 98998 {
		t.Fatal(after)
	}
	var turns []time.Duration
	for range 4 {
		started = time.Now()
		working, more, err := f.s.sweepServices(t.Context(), time.Now())
		turns = append(turns, time.Since(started))
		if !working || !more || err != nil {
			t.Fatal("backlog was lost", err)
		}
	}
	after = f.storage()
	if after.Expired != 5000 || after.Records != 95000 || after.Eligible != 94998 || after.Protected != 2 || after.Paused != "" {
		t.Fatal("unexpected counts after worker turns", after)
	}
	for _, result := range f.importSamples(w, "shop", first, "nginx", "app") {
		if result.Duplicates != 20 || result.Accepted+result.Invalid+result.Conflicts != 0 {
			t.Fatal(result)
		}
	}
	t.Logf("volume_result %s", encode(obj{"rows": status.Records, "requests_checked": len(times), "protected": status.Protected,
		"retired": after.Expired, "payload_bytes": status.Bytes, "sqlite_bytes": database,
		"page_pair_ms": summary(imports), "lookup_ms": summary(times), "review_ms": review.Milliseconds(),
		"confirm_first_batch_ms": apply.Milliseconds(), "worker_batch_ms": summary(turns)}))
}
