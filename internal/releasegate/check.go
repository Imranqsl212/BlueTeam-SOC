// Package releasegate validates the offline release evidence register.
package releasegate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const MaxJSONBytes = 2 << 20

var candidateDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type Status string

const (
	Pass      Status = "PASS"
	Fail      Status = "FAIL"
	Blocked   Status = "BLOCKED"
	NotRun    Status = "NOT_RUN"
	firstCore        = 1
	lastCore         = 15
	lastGate         = 25
)

type Options struct {
	MaxAge                 time.Duration
	Now                    time.Time
	EvidenceRoot           string
	ExpectedSourceRevision string
}

type Result struct {
	Valid           bool     `json:"valid"`
	Ready           bool     `json:"ready"`
	Total           int      `json:"total"`
	Passed          int      `json:"passed"`
	CoreUnresolved  []string `json:"core_unresolved"`
	ScopeUnresolved []string `json:"scope_unresolved"`
	Stale           []string `json:"stale"`
}

type nullableString struct {
	Set   bool
	Valid bool
	Value string
}

func (value *nullableString) UnmarshalJSON(data []byte) error {
	value.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		value.Valid = false
		value.Value = ""
		return nil
	}
	if err := json.Unmarshal(data, &value.Value); err != nil {
		return errors.New("must be a string or null")
	}
	value.Valid = true
	return nil
}

type stringArray struct {
	Set   bool
	Valid bool
	Value []string
}

func (value *stringArray) UnmarshalJSON(data []byte) error {
	value.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		value.Valid = false
		return nil
	}
	if err := json.Unmarshal(data, &value.Value); err != nil {
		return errors.New("must be an array of strings")
	}
	value.Valid = true
	return nil
}

type gate struct {
	GateID          string         `json:"gate_id"`
	Target          string         `json:"target"`
	Status          Status         `json:"status"`
	SourceRevision  nullableString `json:"source_revision"`
	CandidateDigest nullableString `json:"candidate_digest"`
	Environment     nullableString `json:"environment"`
	Command         nullableString `json:"command"`
	Observed        nullableString `json:"observed"`
	EvidencePaths   stringArray    `json:"evidence_paths"`
	CheckedAtUTC    nullableString `json:"checked_at_utc"`
	Limitation      nullableString `json:"limitation"`
}

type register struct {
	Gates              []gate      `json:"gates"`
	RequiredScopeGates stringArray `json:"required_scope_gates"`
}

type decodedRegister struct {
	Gates              []gate
	RequiredScopeGates []string
}

func expectedID(number int) string { return fmt.Sprintf("G%02d", number) }

func knownID(id string) (int, bool) {
	for number := 1; number <= lastGate; number++ {
		if id == expectedID(number) {
			return number, true
		}
	}
	return 0, false
}

// Check reads and validates a complete G01-G25 gate register. It accepts a
// top-level gate array or the equivalent {"gates": [...]} object.
func Check(input io.Reader, options Options) (Result, error) {
	if options.MaxAge < 0 {
		return Result{}, errors.New("max age cannot be negative")
	}
	data, err := io.ReadAll(io.LimitReader(input, MaxJSONBytes+1))
	if err != nil {
		return Result{}, fmt.Errorf("read gate register: %w", err)
	}
	if len(data) > MaxJSONBytes {
		return Result{}, fmt.Errorf("gate register exceeds %d bytes", MaxJSONBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return Result{}, errors.New("gate register is empty")
	}
	if err := rejectDuplicateKeys(data); err != nil {
		return Result{}, err
	}
	register, err := decode(data)
	if err != nil {
		return Result{}, err
	}
	return validate(register, options)
}

func decode(data []byte) (decodedRegister, error) {
	trimmed := bytes.TrimSpace(data)
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var decoded decodedRegister
	switch trimmed[0] {
	case '[':
		if err := decoder.Decode(&decoded.Gates); err != nil {
			return decodedRegister{}, fmt.Errorf("decode gate register: %w", err)
		}
	case '{':
		var envelope register
		if err := decoder.Decode(&envelope); err != nil {
			return decodedRegister{}, fmt.Errorf("decode gate register: %w", err)
		}
		if envelope.RequiredScopeGates.Set {
			if !envelope.RequiredScopeGates.Valid {
				return decodedRegister{}, errors.New("required_scope_gates must be an array of strings")
			}
			decoded.RequiredScopeGates = envelope.RequiredScopeGates.Value
		}
		decoded.Gates = envelope.Gates
	default:
		return decodedRegister{}, errors.New("gate register must be a JSON array or object")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return decodedRegister{}, errors.New("gate register has trailing JSON content")
	}
	return decoded, nil
}

func validate(register decodedRegister, options Options) (Result, error) {
	now := options.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	requiredScope, err := validateRequiredScopeGates(register.RequiredScopeGates)
	if err != nil {
		return Result{}, err
	}
	seen := make(map[string]struct{}, lastGate)
	byNumber := make(map[int]gate, lastGate)
	for index, item := range register.Gates {
		if _, ok := seen[item.GateID]; ok {
			return Result{}, fmt.Errorf("duplicate gate_id %q", item.GateID)
		}
		seen[item.GateID] = struct{}{}
		number, ok := knownID(item.GateID)
		if !ok {
			return Result{}, fmt.Errorf("unknown gate_id %q at index %d", item.GateID, index)
		}
		if err := validateGate(item); err != nil {
			return Result{}, fmt.Errorf("gate %s: %w", item.GateID, err)
		}
		byNumber[number] = item
	}
	missing := make([]string, 0)
	for number := 1; number <= lastGate; number++ {
		if _, ok := byNumber[number]; !ok {
			missing = append(missing, expectedID(number))
		}
	}
	if len(missing) > 0 {
		return Result{}, fmt.Errorf("missing gates: %s", strings.Join(missing, ", "))
	}

	result := Result{
		Valid:           true,
		Ready:           true,
		Total:           lastGate,
		CoreUnresolved:  []string{},
		ScopeUnresolved: []string{},
		Stale:           []string{},
	}
	var sourceRevision string
	var candidateDigest string
	for number := 1; number <= lastGate; number++ {
		item := byNumber[number]
		if item.Status == Pass {
			if sourceRevision == "" {
				sourceRevision = item.SourceRevision.Value
			} else if item.SourceRevision.Value != sourceRevision {
				return Result{}, fmt.Errorf("gate %s: source_revision contradicts other PASS evidence", item.GateID)
			}
			if options.ExpectedSourceRevision != "" && item.SourceRevision.Value != options.ExpectedSourceRevision {
				return Result{}, fmt.Errorf("gate %s: source_revision does not match expected revision", item.GateID)
			}
			if candidateDigest == "" {
				candidateDigest = item.CandidateDigest.Value
			} else if item.CandidateDigest.Value != candidateDigest {
				return Result{}, fmt.Errorf("gate %s: candidate_digest contradicts other PASS evidence", item.GateID)
			}
			if options.EvidenceRoot != "" {
				if err := validateEvidenceFiles(options.EvidenceRoot, item); err != nil {
					return Result{}, fmt.Errorf("gate %s: %w", item.GateID, err)
				}
			}
			result.Passed++
			checked, _ := parseUTC(item.CheckedAtUTC.Value)
			if checked.After(now.Add(5 * time.Minute)) {
				return Result{}, fmt.Errorf("gate %s: checked_at_utc is in the future", item.GateID)
			}
			if options.MaxAge > 0 {
				if now.Sub(checked) > options.MaxAge {
					result.Stale = append(result.Stale, item.GateID)
				}
			}
			continue
		}
		if number >= firstCore && number <= lastCore {
			result.CoreUnresolved = append(result.CoreUnresolved, item.GateID)
		} else {
			result.ScopeUnresolved = append(result.ScopeUnresolved, item.GateID)
		}
	}
	result.Ready = len(result.CoreUnresolved) == 0 && len(result.Stale) == 0
	if result.Ready {
		for number := range requiredScope {
			if byNumber[number].Status != Pass {
				result.Ready = false
				break
			}
		}
	}
	return result, nil
}

func validateRequiredScopeGates(ids []string) (map[int]struct{}, error) {
	required := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		number, known := knownID(id)
		if !known {
			return nil, fmt.Errorf("unknown required scope gate %q", id)
		}
		if number <= lastCore {
			return nil, fmt.Errorf("required scope gate %q: scope gate must be G16-G25", id)
		}
		if _, duplicate := required[number]; duplicate {
			return nil, fmt.Errorf("duplicate required scope gate %q", id)
		}
		required[number] = struct{}{}
	}
	return required, nil
}

func validateEvidenceFiles(root string, item gate) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve evidence root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve evidence root: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return errors.New("evidence root must be an existing directory")
	}
	for _, relative := range item.EvidencePaths.Value {
		current := root
		parts := strings.Split(filepath.FromSlash(relative), string(os.PathSeparator))
		for _, part := range parts {
			current = filepath.Join(current, part)
			component, err := os.Lstat(current)
			if err != nil {
				return fmt.Errorf("evidence file %q is missing", relative)
			}
			if component.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("evidence path %q contains a symbolic link", relative)
			}
		}
		info, err := os.Stat(current)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("evidence file %q must be a non-empty regular file", relative)
		}
	}
	return nil
}

func validateGate(item gate) error {
	if strings.TrimSpace(item.Target) == "" {
		return errors.New("target is required")
	}
	switch item.Status {
	case Pass, Fail, Blocked, NotRun:
	default:
		return fmt.Errorf("unsupported status %q", item.Status)
	}
	fields := []struct {
		name  string
		value nullableString
	}{
		{"source_revision", item.SourceRevision},
		{"candidate_digest", item.CandidateDigest},
		{"environment", item.Environment},
		{"command", item.Command},
		{"observed", item.Observed},
		{"checked_at_utc", item.CheckedAtUTC},
		{"limitation", item.Limitation},
	}
	for _, field := range fields {
		if !field.value.Set {
			return fmt.Errorf("missing field %s", field.name)
		}
	}
	if !item.Limitation.Valid || strings.TrimSpace(item.Limitation.Value) == "" {
		return errors.New("limitation is required")
	}
	if !item.EvidencePaths.Set || !item.EvidencePaths.Valid {
		return errors.New("evidence_paths must be an array")
	}
	paths := make(map[string]struct{}, len(item.EvidencePaths.Value))
	for _, evidencePath := range item.EvidencePaths.Value {
		if strings.TrimSpace(evidencePath) == "" {
			return errors.New("evidence_paths contains an empty path")
		}
		if path.IsAbs(evidencePath) || strings.Contains(evidencePath, "\\") || path.Clean(evidencePath) != evidencePath || evidencePath == "." || strings.HasPrefix(evidencePath, "../") {
			return fmt.Errorf("evidence_paths contains unsafe relative path %q", evidencePath)
		}
		if _, ok := paths[evidencePath]; ok {
			return fmt.Errorf("evidence_paths contains duplicate %q", evidencePath)
		}
		paths[evidencePath] = struct{}{}
	}
	if item.Status != Pass {
		if item.CheckedAtUTC.Valid && strings.TrimSpace(item.CheckedAtUTC.Value) != "" {
			if _, err := parseUTC(item.CheckedAtUTC.Value); err != nil {
				return err
			}
		}
		return nil
	}
	for _, field := range fields[:6] {
		if !field.value.Valid || strings.TrimSpace(field.value.Value) == "" {
			return fmt.Errorf("PASS requires %s", field.name)
		}
	}
	if len(item.EvidencePaths.Value) == 0 {
		return errors.New("PASS requires at least one evidence path")
	}
	if !candidateDigestPattern.MatchString(item.CandidateDigest.Value) {
		return errors.New("candidate_digest must be sha256: followed by 64 lowercase hexadecimal characters")
	}
	if _, err := parseUTC(item.CheckedAtUTC.Value); err != nil {
		return err
	}
	return nil
}

func parseUTC(value string) (time.Time, error) {
	checked, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.New("checked_at_utc must be RFC3339")
	}
	_, offset := checked.Zone()
	if offset != 0 {
		return time.Time{}, errors.New("checked_at_utc must use UTC")
	}
	return checked, nil
}

func rejectDuplicateKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanJSONValue(decoder); err != nil {
		return fmt.Errorf("invalid gate register: %w", err)
	}
	if token, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return fmt.Errorf("invalid gate register: %w", err)
		}
		return fmt.Errorf("invalid gate register: trailing token %v", token)
	}
	return nil
}

func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("object key is not a string")
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim('}') {
			return errors.New("object is not closed")
		}
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim(']') {
			return errors.New("array is not closed")
		}
	default:
		return errors.New("unexpected closing delimiter")
	}
	return nil
}
