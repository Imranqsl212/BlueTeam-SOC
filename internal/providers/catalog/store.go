package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

const maxJSONBytes = 32 << 20

// Marshal exports a validated snapshot with deterministic struct field order.
func Marshal(snapshot Snapshot) ([]byte, error) {
	if err := Validate(snapshot); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Unmarshal strictly decodes one complete snapshot document.
func Unmarshal(data []byte) (Snapshot, error) {
	if len(data) == 0 || len(data) > maxJSONBytes {
		return Snapshot{}, errors.New("catalog JSON is empty or exceeds 32 MiB")
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return Snapshot{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot Snapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return Snapshot{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return Snapshot{}, errors.New("catalog JSON contains more than one document")
		}
		return Snapshot{}, err
	}
	if err := Validate(snapshot); err != nil {
		return Snapshot{}, err
	}
	return cloneSnapshot(snapshot), nil
}

func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("catalog JSON contains more than one document")
		}
		return err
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
		keys := map[string]bool{}
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("catalog JSON object has a non-string key")
			}
			if keys[key] {
				return errors.New("catalog JSON contains duplicate object key " + key)
			}
			keys[key] = true
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim('}') {
			return errors.New("catalog JSON object is not closed")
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
			return errors.New("catalog JSON array is not closed")
		}
	default:
		return errors.New("catalog JSON has an unexpected delimiter")
	}
	return nil
}

// Store retains the last-known-good catalog. Its zero value is ready for use.
// Candidate snapshots are fully decoded, validated, and cloned before commit.
type Store struct {
	mu       sync.RWMutex
	current  Snapshot
	contains bool
}

func (store *Store) Replace(snapshot Snapshot) error {
	if err := Validate(snapshot); err != nil {
		return err
	}
	candidate := cloneSnapshot(snapshot)
	store.mu.Lock()
	store.current = candidate
	store.contains = true
	store.mu.Unlock()
	return nil
}

func (store *Store) ImportJSON(data []byte) error {
	candidate, err := Unmarshal(data)
	if err != nil {
		return err
	}
	store.mu.Lock()
	store.current = candidate
	store.contains = true
	store.mu.Unlock()
	return nil
}

func (store *Store) Snapshot() (Snapshot, bool) {
	store.mu.RLock()
	if !store.contains {
		store.mu.RUnlock()
		return Snapshot{}, false
	}
	snapshot := cloneSnapshot(store.current)
	store.mu.RUnlock()
	return snapshot, true
}

func (store *Store) ExportJSON() ([]byte, error) {
	snapshot, ok := store.Snapshot()
	if !ok {
		return nil, ErrNoSnapshot
	}
	return Marshal(snapshot)
}

func (store *Store) TextOutputSelection() ([]Entry, error) {
	snapshot, ok := store.Snapshot()
	if !ok {
		return nil, ErrNoSnapshot
	}
	return snapshot.TextOutputSelection()
}

func (store *Store) Counts() (Counts, error) {
	snapshot, ok := store.Snapshot()
	if !ok {
		return Counts{}, ErrNoSnapshot
	}
	return snapshot.Counts()
}
