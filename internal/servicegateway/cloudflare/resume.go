package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Readback associates a synthetic response with the operation that produced
// it. Only the scoped phase GET can witness a configuration, never a PATCH
// acknowledgement or a response collected in another zone.
type Readback struct {
	Request    Operation
	StatusCode int
	Body       []byte
}

func (b Binding) document(r Readback) ([]byte, error) {
	expect, err := b.Read()
	if err != nil {
		return nil, err
	}
	if r.Request.Method != expect.Method || r.Request.Resource != expect.Resource || len(r.Request.Body) != 0 {
		return nil, ErrConflict
	}
	if r.StatusCode != 200 {
		return nil, ErrUnknown
	}
	return r.Body, nil
}

func (b Binding) PreviewRead(r Readback) (Review, error) {
	data, err := b.document(r)
	if err != nil {
		return Review{}, err
	}
	return b.Preview(data)
}

// PlannedChange describes one relative edit and an opaque restart record.
// The local harness persists the record and keeps the expected ID separately
// before simulating the edit. This package cannot dispatch or schedule it.
type PlannedChange struct {
	Edit   Operation
	ID     string
	Record []byte
}

type checkpoint struct {
	Version       int    `json:"version"`
	Ruleset       uint64 `json:"ruleset"`
	Rule          uint64 `json:"rule"`
	EnabledBefore bool   `json:"enabled_before"`
	Neighbors     string `json:"neighbors"`
}

func (b Binding) plan(s revision, r Readback) (PlannedChange, error) {
	data, err := b.document(r)
	if err != nil {
		return PlannedChange{}, err
	}
	edit, err := b.change(s, data)
	if err != nil {
		return PlannedChange{}, err
	}
	record := checkpoint{1, s.Ruleset, s.Rule, s.Enabled, s.Neighbors}
	raw, err := json.Marshal(record)
	if err != nil {
		return PlannedChange{}, ErrUnknown
	}
	return PlannedChange{Edit: edit, Record: raw, ID: b.changeID(record)}, nil
}

func (b Binding) changeID(c checkpoint) string {
	return fingerprint([]any{"cloudflare-fixture/1", b, c, b.rule(!c.EnabledBefore)})
}

func (p Review) PrepareEnable(confirmed string, fresh Readback) (PlannedChange, error) {
	if confirmed != p.Digest() {
		return PlannedChange{}, ErrConflict
	}
	return p.target.plan(p.before, fresh)
}

func (r Receipt) PrepareRestore(fresh Readback) (PlannedChange, error) {
	return r.target.plan(r.after, fresh)
}

// Observation describes the configuration fixture only. No observation
// here establishes traffic enforcement, human authority or effective expiry.
type Observation struct {
	State   string  `json:"state"`
	Receipt Receipt `json:"-"`
}

const (
	EnabledInFixture  = "enabled_in_fixture"
	RestoredInFixture = "restored_in_fixture"
	Unconfirmed       = "unconfirmed"
	Conflict          = "conflict"
	Unsupported       = "unsupported"
)

func unresolved(err error) (Observation, error) {
	state := Unconfirmed
	switch {
	case errors.Is(err, ErrScope):
		state = Unsupported
	case errors.Is(err, ErrConflict):
		state = Conflict
	}
	return Observation{State: state}, err
}

// Resolve is read-only. It never reissues an ambiguous operation. The
// expected ID catches a mismatched record, not malicious modification of
// both copies. Retain it independently in the synthetic exercise.
func (b Binding) Resolve(id string, raw []byte, fresh Readback) (Observation, error) {
	if b.slots() == 0 {
		return unresolved(ErrScope)
	}
	var record checkpoint
	if len(raw) > 512 || json.Unmarshal(raw, &record) != nil || record.Version != 1 ||
		record.Rule == 0 || record.Ruleset == 0 || len(record.Neighbors) != 64 {
		return unresolved(ErrUnknown)
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(raw, canonical) || b.changeID(record) != id {
		return unresolved(ErrConflict)
	}
	data, err := b.document(fresh)
	if err != nil {
		return unresolved(err)
	}
	before := revision{Ruleset: record.Ruleset, Rule: record.Rule, Enabled: record.EnabledBefore, Neighbors: record.Neighbors}
	state, err := b.reconcile(before, data)
	if err != nil {
		return unresolved(err)
	}
	if state.Enabled {
		return Observation{State: EnabledInFixture, Receipt: Receipt{b, state}}, nil
	}
	return Observation{State: RestoredInFixture}, nil
}
