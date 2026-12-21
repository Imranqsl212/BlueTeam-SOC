// Package catalog implements an offline, evidence-aware model catalog.
// It contains no provider client and performs no inference or network I/O.
package catalog

import "errors"

const (
	SchemaVersion  = 1
	SelectionLimit = 100
)

var ErrNoSnapshot = errors.New("model catalog has no valid snapshot")

// Support is deliberately tri-state. Unknown capability data is never treated
// as either supported or unsupported.
type Support string

const (
	SupportUnknown     Support = "unknown"
	SupportSupported   Support = "supported"
	SupportUnsupported Support = "unsupported"
)

// Capabilities records independently sourced modality facts.
type Capabilities struct {
	TextInput   Support `json:"text_input"`
	TextOutput  Support `json:"text_output"`
	ImageInput  Support `json:"image_input"`
	ImageOutput Support `json:"image_output"`
	AudioInput  Support `json:"audio_input"`
	AudioOutput Support `json:"audio_output"`
}

// TextOutputEligible is true only for an explicit supported observation.
func (c Capabilities) TextOutputEligible() bool {
	return c.TextOutput == SupportSupported
}

type SourceKind string

const (
	SourceVendorExport   SourceKind = "vendor_export"
	SourceOperatorExport SourceKind = "operator_export"
	SourceFixture        SourceKind = "fixture"
)

// Source identifies the offline artifact's publisher and revision.
type Source struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Kind     SourceKind `json:"kind"`
	Revision string     `json:"revision"`
}

type RetrievalMethod string

const (
	RetrievalOfflineFile  RetrievalMethod = "offline_file"
	RetrievalManualExport RetrievalMethod = "manual_export"
	RetrievalEmbedded     RetrievalMethod = "embedded_fixture"
)

// Retrieval describes how a complete offline artifact was obtained. The core
// never performs this operation itself.
type Retrieval struct {
	Method         RetrievalMethod `json:"method"`
	RetrievedAt    string          `json:"retrieved_at"`
	Complete       bool            `json:"complete"`
	ArtifactSHA256 string          `json:"artifact_sha256,omitempty"`
}

type RankingMethod string

const RankingSourceRank RankingMethod = "source_rank_ascending"

// Ranking records selection ordering and operator-pinned IDs. Pinned IDs are
// metadata only: they are preserved byte-for-byte and do not manufacture
// capability or verification evidence.
type Ranking struct {
	Method         RankingMethod `json:"method"`
	PinnedModelIDs []string      `json:"pinned_model_ids"`
}

// Provenance ties a fact to an offline source location and retrieval time.
type Provenance struct {
	SourceID    string `json:"source_id"`
	RetrievedAt string `json:"retrieved_at"`
	Locator     string `json:"locator"`
}

type PriceState string

const (
	PriceUnknown PriceState = "unknown"
	PriceKnown   PriceState = "known"
)

type PriceUnit string

const (
	PricePerToken        PriceUnit = "token"
	PricePerMillionToken PriceUnit = "million_tokens"
	PricePerRequest      PriceUnit = "request"
)

// Price stores decimal text rather than floating-point data. Unknown prices
// have no numeric value; zero is represented as a known decimal "0".
type Price struct {
	State      PriceState `json:"state"`
	Decimal    string     `json:"decimal,omitempty"`
	Currency   string     `json:"currency,omitempty"`
	Unit       PriceUnit  `json:"unit,omitempty"`
	Provenance Provenance `json:"provenance,omitempty"`
}

type Pricing struct {
	Input  Price `json:"input"`
	Output Price `json:"output"`
}

// Entry is one ranked model observation. ID is an opaque exact identifier and
// is never trimmed, lower-cased, split, or otherwise rewritten.
type Entry struct {
	ID           string       `json:"id"`
	DisplayName  string       `json:"display_name,omitempty"`
	SourceRank   uint64       `json:"source_rank"`
	Capabilities Capabilities `json:"capabilities"`
	Pricing      Pricing      `json:"pricing"`
	Provenance   Provenance   `json:"provenance"`
}

// Page preserves source pagination. Total must agree across all pages and all
// page numbers must be present before a snapshot can replace stored state.
type Page struct {
	Number  int     `json:"number"`
	Total   int     `json:"total"`
	Entries []Entry `json:"entries"`
}

type CountState string

const (
	CountUnknown CountState = "unknown"
	CountKnown   CountState = "known"
)

// ObservedCount distinguishes an observed zero from missing evidence.
type ObservedCount struct {
	State CountState `json:"state"`
	Value uint64     `json:"value,omitempty"`
}

func KnownCount(value uint64) ObservedCount {
	return ObservedCount{State: CountKnown, Value: value}
}

func UnknownCount() ObservedCount {
	return ObservedCount{State: CountUnknown}
}

func (c ObservedCount) Known() (uint64, bool) {
	return c.Value, c.State == CountKnown
}

// EvidenceCounts contains claims that must come from their own evidence
// systems. Catalog listing never changes these values.
type EvidenceCounts struct {
	ConfiguredRoutes     ObservedCount `json:"configured_routes"`
	InferenceTestedPairs ObservedCount `json:"inference_tested_pairs"`
	TaskEvaluatedPairs   ObservedCount `json:"task_evaluated_pairs"`
}

// Counts is the presentation-safe, independent badge set.
type Counts struct {
	ListedIDs            ObservedCount `json:"listed_ids"`
	ConfiguredRoutes     ObservedCount `json:"configured_routes"`
	InferenceTestedPairs ObservedCount `json:"inference_tested_pairs"`
	TaskEvaluatedPairs   ObservedCount `json:"task_evaluated_pairs"`
}

// Snapshot is the only JSON import/export document accepted by the Store.
type Snapshot struct {
	SchemaVersion int            `json:"schema_version"`
	ID            string         `json:"id"`
	Source        Source         `json:"source"`
	Retrieval     Retrieval      `json:"retrieval"`
	Ranking       Ranking        `json:"ranking"`
	Evidence      EvidenceCounts `json:"evidence"`
	Pages         []Page         `json:"pages"`
}
