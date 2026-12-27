package serviceinput

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

var fileDigest = regexp.MustCompile("^[0-9a-f]{64}$")

// FileCheck selects one existing Custom Fleet observation. Both digests
// belong to private operator configuration. Only Label leaves this scope.
type FileCheck struct {
	Label          string `json:"label"`
	PathSHA256     string `json:"path_sha256"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

func (c FileCheck) Valid() bool {
	return serviceid.Valid(c.Label) && fileDigest.MatchString(c.PathSHA256) && fileDigest.MatchString(c.ExpectedSHA256)
}

// An empty valid result skips another path. Match Fleet's exact UTF-8
// string without cleaning, case folding, resolving or opening it.
func (c FileCheck) integrity(e model.Event) (result string, valid bool) {
	path := attribute(e, "path")
	if !c.Valid() || len(path) > 4096 || !utf8.ValidString(path) ||
		strings.TrimSpace(path) == "" || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", false
	}
	sum := sha256.Sum256([]byte(path))
	if hex.EncodeToString(sum[:]) != c.PathSHA256 {
		return "", true
	}
	if e.Kind == "file_integrity_error" {
		return "unavailable", true
	}
	digest := attribute(e, "sha256")
	if !fileDigest.MatchString(digest) {
		return "", false
	}
	if digest == c.ExpectedSHA256 {
		return "match", true
	}
	return "different", true
}
