package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
)

const fixtureTime = "2026-12-18T10:00:00Z"

func fixtureCapabilities(textOutput Support) Capabilities {
	return Capabilities{
		TextInput: SupportSupported, TextOutput: textOutput,
		ImageInput: SupportUnknown, ImageOutput: SupportUnsupported,
		AudioInput: SupportUnknown, AudioOutput: SupportUnsupported,
	}
}

func fixtureEntry(index int) Entry {
	id := fmt.Sprintf("vendor/model-%03d", index)
	entry := Entry{
		ID: id, DisplayName: fmt.Sprintf("Fixture model %03d", index), SourceRank: uint64(index + 1),
		Capabilities: fixtureCapabilities(SupportSupported),
		Pricing: Pricing{
			Input:  Price{State: PriceUnknown},
			Output: Price{State: PriceUnknown},
		},
		Provenance: Provenance{SourceID: "fixture-catalog", RetrievedAt: fixtureTime, Locator: "models/" + id},
	}
	if index == 0 {
		entry.Pricing.Output = Price{
			State: PriceKnown, Decimal: "0.00000125", Currency: "USD", Unit: PricePerToken,
			Provenance: Provenance{SourceID: "fixture-pricing", RetrievedAt: fixtureTime, Locator: "prices/" + id},
		}
	}
	return entry
}

func fixtureSnapshot(entries []Entry, pages int) Snapshot {
	if pages < 1 {
		panic("fixture requires a page")
	}
	result := Snapshot{
		SchemaVersion: SchemaVersion,
		ID:            "fixture-snapshot-2026-12-18",
		Source: Source{
			ID: "fixture-catalog", Name: "Offline catalog fixture", Kind: SourceFixture, Revision: "fixture-r1",
		},
		Retrieval: Retrieval{Method: RetrievalEmbedded, RetrievedAt: fixtureTime, Complete: true},
		Ranking: Ranking{
			Method:         RankingSourceRank,
			PinnedModelIDs: []string{"Vendor/MiXeD:Latest", "vendor/model-005@2026-12-18"},
		},
		Evidence: EvidenceCounts{
			ConfiguredRoutes: KnownCount(2), InferenceTestedPairs: UnknownCount(), TaskEvaluatedPairs: KnownCount(1),
		},
		Pages: make([]Page, pages),
	}
	for i := range result.Pages {
		start := len(entries) * i / pages
		end := len(entries) * (i + 1) / pages
		result.Pages[i] = Page{Number: i + 1, Total: pages, Entries: append([]Entry(nil), entries[start:end]...)}
	}
	return result
}

func TestTextOutputSelectionCapsAt100AndPreservesExactRank(t *testing.T) {
	entries := make([]Entry, 0, 154)
	for i := 0; i < 150; i++ {
		entries = append(entries, fixtureEntry(i))
	}
	for i, duplicate := range []int{5, 5, 120} {
		entry := fixtureEntry(duplicate)
		entry.SourceRank = uint64(151 + i)
		entries = append(entries, entry)
	}
	imageOnly := fixtureEntry(999)
	imageOnly.ID = "vendor/image-only"
	imageOnly.SourceRank = 1
	imageOnly.Capabilities.TextOutput = SupportUnsupported
	imageOnly.Capabilities.ImageOutput = SupportSupported
	imageOnly.Provenance.Locator = "models/vendor/image-only"
	entries = append(entries, imageOnly)
	slices.Reverse(entries)

	snapshot := fixtureSnapshot(entries, 2)
	selected, err := snapshot.TextOutputSelection()
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != SelectionLimit {
		t.Fatalf("selected %d entries, want %d", len(selected), SelectionLimit)
	}
	seen := map[string]bool{}
	for i, entry := range selected {
		want := fmt.Sprintf("vendor/model-%03d", i)
		if entry.ID != want || seen[entry.ID] || !entry.Capabilities.TextOutputEligible() {
			t.Fatalf("selection[%d]=%+v, want exact ID %q", i, entry, want)
		}
		seen[entry.ID] = true
	}
	if seen[imageOnly.ID] {
		t.Fatal("image-only entry passed text-output eligibility")
	}
	again, err := snapshot.TextOutputSelection()
	if err != nil || !slices.Equal(selected, again) {
		t.Fatalf("selection is not deterministic: %v", err)
	}

	counts, err := snapshot.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if value, known := counts.ListedIDs.Known(); !known || value != 151 {
		t.Fatalf("exact duplicate IDs inflated listed count: %+v", counts.ListedIDs)
	}
	if value, known := counts.ConfiguredRoutes.Known(); !known || value != 2 {
		t.Fatalf("configured route count changed: %+v", counts.ConfiguredRoutes)
	}
	if _, known := counts.InferenceTestedPairs.Known(); known {
		t.Fatalf("unknown inference evidence became known: %+v", counts.InferenceTestedPairs)
	}
	if value, known := counts.TaskEvaluatedPairs.Known(); !known || value != 1 {
		t.Fatalf("task evidence count changed: %+v", counts.TaskEvaluatedPairs)
	}
}

func TestTextOutputSelectionReturnsAll37(t *testing.T) {
	entries := make([]Entry, 37)
	for i := range entries {
		entries[i] = fixtureEntry(i)
	}
	snapshot := fixtureSnapshot(entries, 1)
	selected, err := snapshot.TextOutputSelection()
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 37 || selected[0].ID != "vendor/model-000" || selected[36].ID != "vendor/model-036" {
		t.Fatalf("wrong small selection: first=%q last=%q count=%d", selected[0].ID, selected[len(selected)-1].ID, len(selected))
	}
	counts, err := snapshot.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if value, known := counts.ListedIDs.Known(); !known || value != 37 {
		t.Fatalf("wrong listed count: %+v", counts.ListedIDs)
	}
}

func TestStoreRejectsBrokenSecondPageAndRetainsLastKnownGood(t *testing.T) {
	entries := make([]Entry, 40)
	for i := range entries {
		entries[i] = fixtureEntry(i)
	}
	good := fixtureSnapshot(entries, 2)
	goodJSON, err := Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	var store Store
	if err := store.ImportJSON(goodJSON); err != nil {
		t.Fatal(err)
	}
	before, err := store.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}

	broken := cloneSnapshot(good)
	broken.ID = "broken-second-page"
	broken.Pages[1].Entries[0].ID = ""
	brokenJSON, err := json.Marshal(broken) // Bypass validating Marshal intentionally.
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ImportJSON(brokenJSON); err == nil {
		t.Fatal("accepted malformed second page")
	}
	after, err := store.ExportJSON()
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("malformed page replaced last-known-good state: err=%v", err)
	}

	partial := cloneSnapshot(good)
	partial.ID = "partial-pages"
	partial.Pages = partial.Pages[:1]
	partialJSON, err := json.Marshal(partial)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ImportJSON(partialJSON); err == nil {
		t.Fatal("accepted partial pagination")
	}
	afterPartial, err := store.ExportJSON()
	if err != nil || !bytes.Equal(before, afterPartial) {
		t.Fatalf("partial page set replaced last-known-good state: err=%v", err)
	}

	copyOfStored, ok := store.Snapshot()
	if !ok {
		t.Fatal("last-known-good snapshot disappeared")
	}
	copyOfStored.ID = "mutated-copy"
	copyOfStored.Ranking.PinnedModelIDs[0] = "mutated/pin"
	copyOfStored.Pages[0].Entries[0].ID = "mutated/entry"
	storedAgain, ok := store.Snapshot()
	if !ok || storedAgain.ID != good.ID || storedAgain.Ranking.PinnedModelIDs[0] != good.Ranking.PinnedModelIDs[0] ||
		storedAgain.Pages[0].Entries[0].ID != good.Pages[0].Entries[0].ID {
		t.Fatalf("caller mutated stored state: %+v", storedAgain)
	}
}

func TestJSONRoundTripPreservesMetadataPricingAndPinnedIDs(t *testing.T) {
	snapshot := fixtureSnapshot([]Entry{fixtureEntry(0), fixtureEntry(1)}, 1)
	data, err := Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Unmarshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Source != snapshot.Source || decoded.Retrieval != snapshot.Retrieval || decoded.Ranking.Method != snapshot.Ranking.Method ||
		!slices.Equal(decoded.Ranking.PinnedModelIDs, snapshot.Ranking.PinnedModelIDs) {
		t.Fatalf("metadata changed during round trip: %+v", decoded)
	}
	price := decoded.Pages[0].Entries[0].Pricing.Output
	if price.State != PriceKnown || price.Decimal != "0.00000125" || price.Currency != "USD" ||
		price.Unit != PricePerToken || price.Provenance.SourceID != "fixture-pricing" {
		t.Fatalf("pricing provenance changed: %+v", price)
	}
	if decoded.Pages[0].Entries[0].ID != "vendor/model-000" {
		t.Fatalf("model ID was rewritten: %q", decoded.Pages[0].Entries[0].ID)
	}
	reencoded, err := Marshal(decoded)
	if err != nil || !bytes.Equal(data, reencoded) {
		t.Fatalf("JSON export is not deterministic: err=%v", err)
	}
	withUnknownField := bytes.Replace(data, []byte(`"schema_version": 1`), []byte(`"schema_version": 1, "unexpected": true`), 1)
	if _, err := Unmarshal(withUnknownField); err == nil {
		t.Fatal("accepted an unknown JSON field")
	}
	withDuplicateField := bytes.Replace(data, []byte(`"schema_version": 1`), []byte(`"schema_version": 1, "schema_version": 1`), 1)
	if _, err := Unmarshal(withDuplicateField); err == nil {
		t.Fatal("accepted a duplicate JSON object key")
	}
}

func TestCountsRemainIndependentWithoutInferenceOrTaskPromotion(t *testing.T) {
	entries := make([]Entry, 120)
	for i := range entries {
		entries[i] = fixtureEntry(i)
	}
	snapshot := fixtureSnapshot(entries, 1)
	snapshot.Evidence = EvidenceCounts{
		ConfiguredRoutes: UnknownCount(), InferenceTestedPairs: KnownCount(3), TaskEvaluatedPairs: UnknownCount(),
	}
	if _, err := snapshot.TextOutputSelection(); err != nil {
		t.Fatal(err)
	}
	counts, err := snapshot.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if listed, known := counts.ListedIDs.Known(); !known || listed != 120 {
		t.Fatalf("wrong listed IDs: %+v", counts.ListedIDs)
	}
	if _, known := counts.ConfiguredRoutes.Known(); known {
		t.Fatalf("listing manufactured a configured-route count: %+v", counts.ConfiguredRoutes)
	}
	if tested, known := counts.InferenceTestedPairs.Known(); !known || tested != 3 {
		t.Fatalf("listing changed independently tested pairs: %+v", counts.InferenceTestedPairs)
	}
	if _, known := counts.TaskEvaluatedPairs.Known(); known {
		t.Fatalf("listing manufactured task evaluation evidence: %+v", counts.TaskEvaluatedPairs)
	}
}

func TestMalformedEvidencePricingAndEmptyStoreAreRejected(t *testing.T) {
	var empty Store
	if _, err := empty.ExportJSON(); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("empty export error = %v", err)
	}
	if _, err := empty.TextOutputSelection(); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("empty selection error = %v", err)
	}
	if _, err := empty.Counts(); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("empty counts error = %v", err)
	}

	base := fixtureSnapshot([]Entry{fixtureEntry(0)}, 1)
	for name, mutate := range map[string]func(*Snapshot){
		"partial capability": func(snapshot *Snapshot) { snapshot.Pages[0].Entries[0].Capabilities.AudioOutput = "" },
		"unknown count with value": func(snapshot *Snapshot) {
			snapshot.Evidence.InferenceTestedPairs = ObservedCount{State: CountUnknown, Value: 7}
		},
		"unknown price with value": func(snapshot *Snapshot) {
			snapshot.Pages[0].Entries[0].Pricing.Input = Price{State: PriceUnknown, Decimal: "0"}
		},
		"rewritten model ID": func(snapshot *Snapshot) { snapshot.Pages[0].Entries[0].ID = " vendor/model-000" },
		"partial retrieval":  func(snapshot *Snapshot) { snapshot.Retrieval.Complete = false },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := cloneSnapshot(base)
			mutate(&candidate)
			if err := Validate(candidate); err == nil {
				t.Fatal("accepted malformed snapshot")
			}
		})
	}
}

func TestStoreConcurrentReadersSeeOnlyValidSnapshots(t *testing.T) {
	entries := make([]Entry, 37)
	for i := range entries {
		entries[i] = fixtureEntry(i)
	}
	base := fixtureSnapshot(entries, 1)
	var store Store
	if err := store.Replace(base); err != nil {
		t.Fatal(err)
	}

	errorsSeen := make(chan error, 16)
	var readers sync.WaitGroup
	for reader := 0; reader < 8; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for i := 0; i < 50; i++ {
				snapshot, ok := store.Snapshot()
				if !ok || Validate(snapshot) != nil {
					errorsSeen <- errors.New("reader observed no snapshot or an invalid snapshot")
					return
				}
				if selected, err := store.TextOutputSelection(); err != nil || len(selected) != 37 {
					errorsSeen <- fmt.Errorf("reader selection: count=%d err=%v", len(selected), err)
					return
				}
			}
		}()
	}
	for i := 0; i < 50; i++ {
		candidate := cloneSnapshot(base)
		candidate.ID = fmt.Sprintf("fixture-snapshot-%03d", i)
		if err := store.Replace(candidate); err != nil {
			t.Fatal(err)
		}
	}
	readers.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		t.Error(err)
	}
}
