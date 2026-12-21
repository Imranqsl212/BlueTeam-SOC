package catalog_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"bluesoc/internal/providers/catalog"
)

const (
	independentSourceID  = "independent-offline-catalog"
	independentFreshTime = "2026-12-18T12:00:00Z"
	independentStaleTime = "2020-01-02T03:04:05Z"
)

func independentCapabilities(textOutput catalog.Support) catalog.Capabilities {
	return catalog.Capabilities{
		TextInput:   catalog.SupportSupported,
		TextOutput:  textOutput,
		ImageInput:  catalog.SupportUnknown,
		ImageOutput: catalog.SupportUnsupported,
		AudioInput:  catalog.SupportUnknown,
		AudioOutput: catalog.SupportUnsupported,
	}
}

func independentEntry(index int) catalog.Entry {
	id := fmt.Sprintf("offline/model-%03d", index)
	return catalog.Entry{
		ID:           id,
		DisplayName:  fmt.Sprintf("Offline model %03d", index),
		SourceRank:   uint64(index + 1),
		Capabilities: independentCapabilities(catalog.SupportSupported),
		Pricing: catalog.Pricing{
			Input:  catalog.Price{State: catalog.PriceUnknown},
			Output: catalog.Price{State: catalog.PriceUnknown},
		},
		Provenance: catalog.Provenance{
			SourceID: independentSourceID, RetrievedAt: independentFreshTime, Locator: "entries/" + id,
		},
	}
}

func independentSnapshot(id string, entries []catalog.Entry, pages int) catalog.Snapshot {
	if pages < 1 {
		panic("independent catalog fixture needs at least one page")
	}
	snapshot := catalog.Snapshot{
		SchemaVersion: catalog.SchemaVersion,
		ID:            id,
		Source: catalog.Source{
			ID: independentSourceID, Name: "Independent offline fixture", Kind: catalog.SourceFixture, Revision: "fixture-r1",
		},
		Retrieval: catalog.Retrieval{
			Method: catalog.RetrievalEmbedded, RetrievedAt: independentFreshTime, Complete: true,
		},
		Ranking: catalog.Ranking{
			Method: catalog.RankingSourceRank, PinnedModelIDs: []string{"Offline/Mixed:Latest"},
		},
		Evidence: catalog.EvidenceCounts{
			ConfiguredRoutes:     catalog.KnownCount(0),
			InferenceTestedPairs: catalog.UnknownCount(),
			TaskEvaluatedPairs:   catalog.UnknownCount(),
		},
		Pages: make([]catalog.Page, pages),
	}
	for page := range snapshot.Pages {
		start := len(entries) * page / pages
		end := len(entries) * (page + 1) / pages
		snapshot.Pages[page] = catalog.Page{
			Number:  page + 1,
			Total:   pages,
			Entries: append([]catalog.Entry(nil), entries[start:end]...),
		}
	}
	return snapshot
}

func cloneIndependentSnapshot(snapshot catalog.Snapshot) catalog.Snapshot {
	clone := snapshot
	clone.Ranking.PinnedModelIDs = append([]string(nil), snapshot.Ranking.PinnedModelIDs...)
	clone.Pages = make([]catalog.Page, len(snapshot.Pages))
	for index, page := range snapshot.Pages {
		clone.Pages[index] = page
		clone.Pages[index].Entries = append([]catalog.Entry(nil), page.Entries...)
	}
	return clone
}

func reverseIndependentEntries(entries []catalog.Entry) []catalog.Entry {
	result := append([]catalog.Entry(nil), entries...)
	for left, right := 0, len(result)-1; left < right; left, right = left+1, right-1 {
		result[left], result[right] = result[right], result[left]
	}
	return result
}

func rotateIndependentEntries(entries []catalog.Entry, offset int) []catalog.Entry {
	if len(entries) == 0 {
		return nil
	}
	offset %= len(entries)
	return append(append([]catalog.Entry(nil), entries[offset:]...), entries[:offset]...)
}

func TestIndependentSelectionCapsAt100WithoutDuplicateInflation(t *testing.T) {
	entries := make([]catalog.Entry, 0, 154)
	for index := 0; index < 150; index++ {
		entries = append(entries, independentEntry(index))
	}
	for _, duplicate := range []int{5, 77, 149} {
		entries = append(entries, entries[duplicate])
	}
	imageOnly := independentEntry(900)
	imageOnly.ID = "offline/image-only"
	imageOnly.DisplayName = "Image-only fixture"
	imageOnly.SourceRank = 1
	imageOnly.Capabilities.TextOutput = catalog.SupportUnsupported
	imageOnly.Capabilities.ImageOutput = catalog.SupportSupported
	imageOnly.Provenance.Locator = "entries/offline/image-only"
	entries = append(entries, imageOnly)

	permutations := [][]catalog.Entry{
		append([]catalog.Entry(nil), entries...),
		reverseIndependentEntries(entries),
		rotateIndependentEntries(entries, 53),
	}
	var reference []catalog.Entry
	for index, permutation := range permutations {
		snapshot := independentSnapshot(fmt.Sprintf("selection-permutation-%d", index), permutation, 7)
		selected, err := snapshot.TextOutputSelection()
		if err != nil {
			t.Fatal(err)
		}
		if len(selected) != catalog.SelectionLimit {
			t.Fatalf("permutation %d selected %d entries, want %d", index, len(selected), catalog.SelectionLimit)
		}
		for position, entry := range selected {
			wantID := fmt.Sprintf("offline/model-%03d", position)
			if entry.ID != wantID || !entry.Capabilities.TextOutputEligible() {
				t.Fatalf("permutation %d selection[%d]=%+v, want %q", index, position, entry, wantID)
			}
		}
		if index == 0 {
			reference = selected
		} else if !reflect.DeepEqual(reference, selected) {
			t.Fatalf("permutation %d changed the deterministic selection", index)
		}

		counts, err := snapshot.Counts()
		if err != nil {
			t.Fatal(err)
		}
		if listed, known := counts.ListedIDs.Known(); !known || listed != 151 {
			t.Fatalf("permutation %d inflated exact-ID count: %+v", index, counts.ListedIDs)
		}
		if _, known := counts.InferenceTestedPairs.Known(); known {
			t.Fatalf("selection promoted unknown inference evidence: %+v", counts.InferenceTestedPairs)
		}
	}
}

func TestIndependentShortCatalogReturnsExactly37(t *testing.T) {
	entries := make([]catalog.Entry, 37)
	for index := range entries {
		entries[index] = independentEntry(index)
	}
	snapshot := independentSnapshot("short-37", reverseIndependentEntries(entries), 4)
	selected, err := snapshot.TextOutputSelection()
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 37 || selected[0].ID != "offline/model-000" || selected[36].ID != "offline/model-036" {
		t.Fatalf("short selection first=%q last=%q count=%d", selected[0].ID, selected[len(selected)-1].ID, len(selected))
	}
	counts, err := snapshot.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if listed, known := counts.ListedIDs.Known(); !known || listed != 37 {
		t.Fatalf("short catalog listed count=%+v", counts.ListedIDs)
	}
}

func TestIndependentReplaceRemovesDisappearedIDs(t *testing.T) {
	stable := independentEntry(1)
	stable.ID = "offline/stable"
	stable.Provenance.Locator = "entries/offline/stable"
	deprecated := independentEntry(2)
	deprecated.ID = "offline/deprecated"
	deprecated.Provenance.Locator = "entries/offline/deprecated"
	first := independentSnapshot("catalog-before-replacement", []catalog.Entry{stable, deprecated}, 1)
	first.Ranking.PinnedModelIDs = []string{deprecated.ID}

	replacement := independentEntry(3)
	replacement.ID = "offline/replacement"
	replacement.Provenance.Locator = "entries/offline/replacement"
	second := independentSnapshot("catalog-after-replacement", []catalog.Entry{stable, replacement}, 1)
	second.Source.Revision = "fixture-r2"
	second.Ranking.PinnedModelIDs = []string{replacement.ID}

	var store catalog.Store
	if err := store.Replace(first); err != nil {
		t.Fatal(err)
	}
	oldCopy, ok := store.Snapshot()
	if !ok {
		t.Fatal("first snapshot was not stored")
	}
	if err := store.Replace(second); err != nil {
		t.Fatal(err)
	}
	selected, err := store.TextOutputSelection()
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || selected[0].ID != stable.ID || selected[1].ID != replacement.ID {
		t.Fatalf("replacement retained stale IDs or lost new IDs: %+v", selected)
	}
	current, ok := store.Snapshot()
	if !ok || current.ID != second.ID || current.Source.Revision != "fixture-r2" ||
		!reflect.DeepEqual(current.Ranking.PinnedModelIDs, []string{replacement.ID}) {
		t.Fatalf("replacement metadata was not atomic: %+v", current)
	}
	if oldCopy.ID != first.ID || oldCopy.Pages[0].Entries[1].ID != deprecated.ID {
		t.Fatalf("replacing the store mutated a previously returned snapshot: %+v", oldCopy)
	}
	counts, err := store.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if listed, known := counts.ListedIDs.Known(); !known || listed != 2 {
		t.Fatalf("replacement listed count=%+v", counts.ListedIDs)
	}
}

func TestIndependentBrokenRefreshRetainsLastKnownGood(t *testing.T) {
	entries := make([]catalog.Entry, 8)
	for index := range entries {
		entries[index] = independentEntry(index)
	}
	good := independentSnapshot("last-known-good", entries, 2)
	goodJSON, err := catalog.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	var store catalog.Store
	if err := store.ImportJSON(goodJSON); err != nil {
		t.Fatal(err)
	}
	before, err := store.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}

	invalidCapability := cloneIndependentSnapshot(good)
	invalidCapability.ID = "invalid-capability-refresh"
	invalidCapability.Pages[1].Entries[0].Capabilities.TextOutput = catalog.Support("maybe")
	invalidCapabilityJSON, err := json.Marshal(invalidCapability)
	if err != nil {
		t.Fatal(err)
	}
	partialPages := cloneIndependentSnapshot(good)
	partialPages.ID = "partial-page-refresh"
	partialPages.Pages = partialPages.Pages[:1]
	partialPagesJSON, err := json.Marshal(partialPages)
	if err != nil {
		t.Fatal(err)
	}
	duplicateKeyJSON := bytes.Replace(
		goodJSON,
		[]byte(`"schema_version": 1`),
		[]byte(`"schema_version": 1, "schema_version": 1`),
		1,
	)
	invalidReplacement := cloneIndependentSnapshot(good)
	invalidReplacement.ID = "invalid-direct-replacement"
	invalidReplacement.Retrieval.Complete = false

	tests := []struct {
		name    string
		refresh func() error
	}{
		{"invalid later-page capability", func() error { return store.ImportJSON(invalidCapabilityJSON) }},
		{"incomplete pagination", func() error { return store.ImportJSON(partialPagesJSON) }},
		{"truncated JSON", func() error { return store.ImportJSON(goodJSON[:len(goodJSON)/2]) }},
		{"duplicate JSON key", func() error { return store.ImportJSON(duplicateKeyJSON) }},
		{"invalid direct replacement", func() error { return store.Replace(invalidReplacement) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.refresh(); err == nil {
				t.Fatal("broken refresh was accepted")
			}
			after, err := store.ExportJSON()
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("broken refresh replaced last-known-good state: err=%v", err)
			}
			current, ok := store.Snapshot()
			if !ok || current.ID != good.ID {
				t.Fatalf("last-known-good snapshot disappeared: %+v", current)
			}
		})
	}
}

func TestIndependentConflictingDuplicateUsesFirstRankedObservation(t *testing.T) {
	canonical := independentEntry(0)
	canonical.ID = "offline/canonical-conflict"
	canonical.DisplayName = "Higher-ranked unsupported observation"
	canonical.Capabilities.TextOutput = catalog.SupportUnsupported
	canonical.Capabilities.ImageOutput = catalog.SupportSupported
	canonical.Provenance.Locator = "entries/offline/canonical-conflict/first"

	later := canonical
	later.DisplayName = "Lower-ranked text observation"
	later.SourceRank = 2
	later.Capabilities.TextOutput = catalog.SupportSupported
	later.Provenance.Locator = "entries/offline/canonical-conflict/later"
	later.Pricing.Output = catalog.Price{
		State:    catalog.PriceKnown,
		Decimal:  "0.01",
		Currency: "USD",
		Unit:     catalog.PricePerRequest,
		Provenance: catalog.Provenance{
			SourceID: independentSourceID, RetrievedAt: independentFreshTime, Locator: "prices/canonical-conflict",
		},
	}

	for index, entries := range [][]catalog.Entry{{later, canonical}, {canonical, later}} {
		snapshot := independentSnapshot(fmt.Sprintf("conflict-by-rank-%d", index), entries, 1)
		selected, err := snapshot.TextOutputSelection()
		if err != nil {
			t.Fatal(err)
		}
		if len(selected) != 0 {
			t.Fatalf("later conflicting payload promoted canonical ID: %+v", selected)
		}
		counts, err := snapshot.Counts()
		if err != nil {
			t.Fatal(err)
		}
		if listed, known := counts.ListedIDs.Known(); !known || listed != 1 {
			t.Fatalf("conflicting duplicate inflated canonical count: %+v", counts.ListedIDs)
		}
	}

	// Equal ranks use source page number before the input slice order.
	equalRankLater := later
	equalRankLater.SourceRank = canonical.SourceRank
	pageOrdered := independentSnapshot("conflict-by-page", nil, 2)
	pageOrdered.Pages = []catalog.Page{
		{Number: 2, Total: 2, Entries: []catalog.Entry{equalRankLater}},
		{Number: 1, Total: 2, Entries: []catalog.Entry{canonical}},
	}
	selected, err := pageOrdered.TextOutputSelection()
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 0 {
		t.Fatalf("page-slice order overrode documented page-number tie-break: %+v", selected)
	}
}

func TestIndependentRoundTripPreservesStaleMetadataAndUnknownPrice(t *testing.T) {
	entry := independentEntry(0)
	entry.Provenance.RetrievedAt = independentStaleTime
	entry.Pricing.Input = catalog.Price{State: catalog.PriceUnknown}
	entry.Pricing.Output = catalog.Price{State: catalog.PriceUnknown}
	secondEntry := independentEntry(1)
	secondEntry.Provenance.RetrievedAt = independentStaleTime
	snapshot := independentSnapshot("stale-offline-snapshot", []catalog.Entry{entry, secondEntry}, 2)
	snapshot.Source.Revision = "offline-export-2020-01"
	snapshot.Retrieval.RetrievedAt = independentStaleTime
	snapshot.Retrieval.Method = catalog.RetrievalOfflineFile
	snapshot.Retrieval.ArtifactSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	snapshot.Ranking.PinnedModelIDs = []string{"Vendor/Exact:MixedCase"}
	snapshot.Pages[0], snapshot.Pages[1] = snapshot.Pages[1], snapshot.Pages[0]

	encoded, err := catalog.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := catalog.Unmarshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, snapshot) {
		t.Fatalf("offline round trip changed snapshot metadata:\nwant=%+v\n got=%+v", snapshot, decoded)
	}
	if decoded.Retrieval.RetrievedAt != independentStaleTime || decoded.Pages[1].Entries[0].Provenance.RetrievedAt != independentStaleTime {
		t.Fatalf("stale evidence time was rewritten: %+v", decoded)
	}
	price := decoded.Pages[1].Entries[0].Pricing.Output
	if price.State != catalog.PriceUnknown || price.Decimal != "" || price.Currency != "" || price.Unit != "" {
		t.Fatalf("unknown price was promoted or populated: %+v", price)
	}
	if _, known := decoded.Evidence.InferenceTestedPairs.Known(); known {
		t.Fatalf("round trip promoted inference evidence: %+v", decoded.Evidence.InferenceTestedPairs)
	}
	selected, err := decoded.TextOutputSelection()
	if err != nil || len(selected) != 2 || selected[0].ID != entry.ID {
		t.Fatalf("out-of-order page slice changed ranked selection: selected=%+v err=%v", selected, err)
	}
}

type rejectingTransport struct {
	calls atomic.Uint64
}

func (transport *rejectingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	transport.calls.Add(1)
	return nil, errors.New("independent test forbids network access")
}

func TestIndependentCatalogHasNoDefaultNetworkOrInferenceSideEffects(t *testing.T) {
	transport := &rejectingTransport{}
	originalTransport := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	snapshot := independentSnapshot("side-effect-free", []catalog.Entry{independentEntry(0)}, 1)
	before := cloneIndependentSnapshot(snapshot)
	var store catalog.Store
	if err := store.Replace(snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TextOutputSelection(); err != nil {
		t.Fatal(err)
	}
	counts, err := store.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("catalog attempted %d default HTTP requests", transport.calls.Load())
	}
	if _, known := counts.InferenceTestedPairs.Known(); known {
		t.Fatalf("catalog operation manufactured inference evidence: %+v", counts.InferenceTestedPairs)
	}
	if !reflect.DeepEqual(snapshot, before) {
		t.Fatalf("catalog operation mutated caller-owned snapshot")
	}
}

func TestIndependentConcurrentReadersObserveWholeSnapshots(t *testing.T) {
	makeEntries := func(count, offset int) []catalog.Entry {
		entries := make([]catalog.Entry, count)
		for index := range entries {
			entries[index] = independentEntry(index + offset)
		}
		return entries
	}
	first := independentSnapshot("concurrent-a", makeEntries(11, 0), 2)
	second := independentSnapshot("concurrent-b", makeEntries(13, 100), 3)
	firstJSON, err := catalog.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := catalog.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	var store catalog.Store
	if err := store.Replace(first); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	errorsSeen := make(chan error, 16)
	var workers sync.WaitGroup
	for reader := 0; reader < 8; reader++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for iteration := 0; iteration < 100; iteration++ {
				snapshot, ok := store.Snapshot()
				if !ok {
					errorsSeen <- errors.New("reader observed an empty store")
					return
				}
				selected, err := snapshot.TextOutputSelection()
				if err != nil {
					errorsSeen <- fmt.Errorf("reader observed invalid snapshot %q: %w", snapshot.ID, err)
					return
				}
				want := map[string]int{first.ID: 11, second.ID: 13}[snapshot.ID]
				if want == 0 || len(selected) != want {
					errorsSeen <- fmt.Errorf("reader observed torn snapshot %q with %d entries", snapshot.ID, len(selected))
					return
				}
			}
		}()
	}
	for writer := 0; writer < 4; writer++ {
		workers.Add(1)
		go func(writer int) {
			defer workers.Done()
			<-start
			for iteration := 0; iteration < 100; iteration++ {
				var err error
				if (writer+iteration)%2 == 0 {
					err = store.ImportJSON(firstJSON)
				} else {
					err = store.ImportJSON(secondJSON)
				}
				if err != nil {
					errorsSeen <- fmt.Errorf("writer failed: %w", err)
					return
				}
			}
		}(writer)
	}
	close(start)
	workers.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		t.Error(err)
	}
}
