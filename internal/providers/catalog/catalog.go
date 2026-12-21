package catalog

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxPages       = 10000
	maxEntries     = 100000
	maxPinnedIDs   = 10000
	maxIDBytes     = 512
	maxTextBytes   = 2048
	maxLocatorByte = 4096
)

// Validate checks a complete snapshot without modifying it.
func Validate(snapshot Snapshot) error {
	if snapshot.SchemaVersion != SchemaVersion {
		return fmt.Errorf("catalog schema version must be %d", SchemaVersion)
	}
	if err := validateOpaqueID("snapshot ID", snapshot.ID); err != nil {
		return err
	}
	if err := validateSource(snapshot.Source); err != nil {
		return err
	}
	if err := validateRetrieval(snapshot.Retrieval); err != nil {
		return err
	}
	if err := validateRanking(snapshot.Ranking); err != nil {
		return err
	}
	if err := validateEvidence(snapshot.Evidence); err != nil {
		return err
	}
	if len(snapshot.Pages) == 0 || len(snapshot.Pages) > maxPages {
		return fmt.Errorf("catalog must contain between 1 and %d pages", maxPages)
	}

	totalPages := len(snapshot.Pages)
	pageNumbers := make(map[int]bool, totalPages)
	totalEntries := 0
	for _, page := range snapshot.Pages {
		if page.Total != totalPages || page.Number < 1 || page.Number > totalPages || pageNumbers[page.Number] {
			return errors.New("catalog pages are duplicate, incomplete, or have inconsistent totals")
		}
		pageNumbers[page.Number] = true
		totalEntries += len(page.Entries)
		if totalEntries > maxEntries {
			return fmt.Errorf("catalog exceeds %d entries", maxEntries)
		}
		for i, entry := range page.Entries {
			if err := validateEntry(entry, snapshot.Source.ID); err != nil {
				return fmt.Errorf("page %d entry %d: %w", page.Number, i+1, err)
			}
		}
	}
	return nil
}

func validateSource(source Source) error {
	if err := validateOpaqueID("source ID", source.ID); err != nil {
		return err
	}
	if err := validateText("source name", source.Name, true, maxTextBytes); err != nil {
		return err
	}
	if err := validateText("source revision", source.Revision, true, maxTextBytes); err != nil {
		return err
	}
	switch source.Kind {
	case SourceVendorExport, SourceOperatorExport, SourceFixture:
		return nil
	default:
		return fmt.Errorf("unsupported source kind %q", source.Kind)
	}
}

func validateRetrieval(retrieval Retrieval) error {
	switch retrieval.Method {
	case RetrievalOfflineFile, RetrievalManualExport, RetrievalEmbedded:
	default:
		return fmt.Errorf("unsupported offline retrieval method %q", retrieval.Method)
	}
	if !retrieval.Complete {
		return errors.New("catalog retrieval is partial")
	}
	if _, err := time.Parse(time.RFC3339Nano, retrieval.RetrievedAt); err != nil {
		return errors.New("catalog retrieval time must be RFC3339")
	}
	if retrieval.ArtifactSHA256 != "" {
		decoded, err := hex.DecodeString(retrieval.ArtifactSHA256)
		if err != nil || len(decoded) != 32 {
			return errors.New("catalog artifact SHA-256 must contain 64 hexadecimal characters")
		}
	}
	return nil
}

func validateRanking(ranking Ranking) error {
	if ranking.Method != RankingSourceRank {
		return fmt.Errorf("unsupported ranking method %q", ranking.Method)
	}
	if len(ranking.PinnedModelIDs) > maxPinnedIDs {
		return fmt.Errorf("catalog exceeds %d pinned model IDs", maxPinnedIDs)
	}
	for _, id := range ranking.PinnedModelIDs {
		if err := validateOpaqueID("pinned model ID", id); err != nil {
			return err
		}
	}
	return nil
}

func validateEvidence(evidence EvidenceCounts) error {
	for _, item := range []struct {
		name  string
		count ObservedCount
	}{
		{"configured routes", evidence.ConfiguredRoutes},
		{"inference-tested pairs", evidence.InferenceTestedPairs},
		{"task-evaluated pairs", evidence.TaskEvaluatedPairs},
	} {
		if err := validateCount(item.count); err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
	}
	return nil
}

func validateCount(count ObservedCount) error {
	switch count.State {
	case CountKnown:
		return nil
	case CountUnknown:
		if count.Value != 0 {
			return errors.New("unknown count cannot carry a value")
		}
		return nil
	default:
		return errors.New("count state must be known or unknown")
	}
}

func validateEntry(entry Entry, sourceID string) error {
	if err := validateOpaqueID("model ID", entry.ID); err != nil {
		return err
	}
	if entry.SourceRank == 0 {
		return errors.New("source rank must be positive")
	}
	if err := validateText("display name", entry.DisplayName, false, maxTextBytes); err != nil {
		return err
	}
	if err := validateCapabilities(entry.Capabilities); err != nil {
		return err
	}
	if err := validatePrice("input price", entry.Pricing.Input); err != nil {
		return err
	}
	if err := validatePrice("output price", entry.Pricing.Output); err != nil {
		return err
	}
	if err := validateProvenance("entry provenance", entry.Provenance, true); err != nil {
		return err
	}
	if entry.Provenance.SourceID != sourceID {
		return errors.New("entry provenance source differs from snapshot source")
	}
	return nil
}

func validateCapabilities(capabilities Capabilities) error {
	for _, item := range []struct {
		name  string
		value Support
	}{
		{"text input", capabilities.TextInput},
		{"text output", capabilities.TextOutput},
		{"image input", capabilities.ImageInput},
		{"image output", capabilities.ImageOutput},
		{"audio input", capabilities.AudioInput},
		{"audio output", capabilities.AudioOutput},
	} {
		switch item.value {
		case SupportUnknown, SupportSupported, SupportUnsupported:
		default:
			return fmt.Errorf("%s capability must be unknown, supported, or unsupported", item.name)
		}
	}
	return nil
}

func validatePrice(name string, price Price) error {
	switch price.State {
	case PriceUnknown:
		if price.Decimal != "" || price.Currency != "" || price.Unit != "" {
			return fmt.Errorf("%s is unknown but carries a value", name)
		}
		if price.Provenance != (Provenance{}) {
			return validateProvenance(name+" provenance", price.Provenance, true)
		}
		return nil
	case PriceKnown:
		if !validDecimal(price.Decimal) {
			return fmt.Errorf("%s must use a non-negative decimal string", name)
		}
		if err := validateText(name+" currency", price.Currency, true, 16); err != nil {
			return err
		}
		switch price.Unit {
		case PricePerToken, PricePerMillionToken, PricePerRequest:
		default:
			return fmt.Errorf("%s has unsupported unit %q", name, price.Unit)
		}
		return validateProvenance(name+" provenance", price.Provenance, true)
	default:
		return fmt.Errorf("%s state must be known or unknown", name)
	}
}

func validDecimal(value string) bool {
	if value == "" {
		return false
	}
	dot, digits := false, 0
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return digits > 0 && value[0] != '.' && value[len(value)-1] != '.'
}

func validateProvenance(name string, provenance Provenance, required bool) error {
	if provenance == (Provenance{}) && !required {
		return nil
	}
	if err := validateOpaqueID(name+" source ID", provenance.SourceID); err != nil {
		return err
	}
	if _, err := time.Parse(time.RFC3339Nano, provenance.RetrievedAt); err != nil {
		return fmt.Errorf("%s retrieval time must be RFC3339", name)
	}
	return validateText(name+" locator", provenance.Locator, true, maxLocatorByte)
}

func validateOpaqueID(name, value string) error {
	if value == "" || len(value) > maxIDBytes || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return fmt.Errorf("%s must be an unmodified non-empty identifier of at most %d bytes", name, maxIDBytes)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func validateText(name, value string, required bool, limit int) error {
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
	if len(value) > limit || !utf8.ValidString(value) {
		return fmt.Errorf("%s exceeds %d bytes or is not UTF-8", name, limit)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

type rankedEntry struct {
	entry     Entry
	page      int
	pageIndex int
}

// TextOutputSelection returns at most 100 unique exact IDs. Source rank is the
// primary order; page number and within-page position provide stable tie-breaks.
func (snapshot Snapshot) TextOutputSelection() ([]Entry, error) {
	if err := Validate(snapshot); err != nil {
		return nil, err
	}
	ranked := make([]rankedEntry, 0)
	for _, page := range snapshot.Pages {
		for i, entry := range page.Entries {
			ranked = append(ranked, rankedEntry{entry: entry, page: page.Number, pageIndex: i})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].entry.SourceRank != ranked[j].entry.SourceRank {
			return ranked[i].entry.SourceRank < ranked[j].entry.SourceRank
		}
		if ranked[i].page != ranked[j].page {
			return ranked[i].page < ranked[j].page
		}
		return ranked[i].pageIndex < ranked[j].pageIndex
	})
	seen := make(map[string]bool, len(ranked))
	selected := make([]Entry, 0, SelectionLimit)
	for _, candidate := range ranked {
		if seen[candidate.entry.ID] {
			continue
		}
		seen[candidate.entry.ID] = true
		if !candidate.entry.Capabilities.TextOutputEligible() {
			continue
		}
		selected = append(selected, candidate.entry)
		if len(selected) == SelectionLimit {
			break
		}
	}
	return selected, nil
}

// Counts derives listed exact IDs and copies each other evidence count without
// promotion, fallback, or inference from catalog size.
func (snapshot Snapshot) Counts() (Counts, error) {
	if err := Validate(snapshot); err != nil {
		return Counts{}, err
	}
	listed := make(map[string]struct{})
	for _, page := range snapshot.Pages {
		for _, entry := range page.Entries {
			listed[entry.ID] = struct{}{}
		}
	}
	return Counts{
		ListedIDs:            KnownCount(uint64(len(listed))),
		ConfiguredRoutes:     snapshot.Evidence.ConfiguredRoutes,
		InferenceTestedPairs: snapshot.Evidence.InferenceTestedPairs,
		TaskEvaluatedPairs:   snapshot.Evidence.TaskEvaluatedPairs,
	}, nil
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	clone := snapshot
	clone.Ranking.PinnedModelIDs = append([]string(nil), snapshot.Ranking.PinnedModelIDs...)
	clone.Pages = make([]Page, len(snapshot.Pages))
	for i, page := range snapshot.Pages {
		clone.Pages[i] = page
		clone.Pages[i].Entries = append([]Entry(nil), page.Entries...)
	}
	return clone
}
