// Package servicefixture checks local provider examples. It has no transport.
package servicefixture

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidObject checks a single bounded document before decoding it into a
// struct, where a later key or case variant could otherwise replace a value.
func ValidObject(raw []byte, limit int) bool {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	first, err := d.Token()
	if err != nil || first != json.Delim('{') || !members(d, '}', 1) {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

// DecodeObject preserves JSON numbers for exact fixture comparisons.
func DecodeObject(raw []byte, limit int, dst any) bool {
	if !ValidObject(raw, limit) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(dst) == nil
}

func members(d *json.Decoder, end json.Delim, depth int) bool {
	if depth > 32 {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		if end == '}' {
			token, err := d.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return false
			}
			key = strings.Map(fold, key)
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		token, err := d.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'):
			if !members(d, '}', depth+1) {
				return false
			}
		case json.Delim('['):
			if !members(d, ']', depth+1) {
				return false
			}
		}
	}
	close, err := d.Token()
	return err == nil && close == end
}

// Use the smallest rune in each simple-fold class, as encoding/json
// compares struct field names using Unicode case folding.
func fold(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
