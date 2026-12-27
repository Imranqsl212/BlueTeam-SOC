// Package serviceid binds the journal partition of a service to the
// operator's configuration. It never infers a service from a host header.
package serviceid

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

const Source = "service-journal"

var (
	slug   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)
	suffix = regexp.MustCompile(`^svc-[0-9a-f]{64}$`)
)

func Valid(id string) bool { return slug.MatchString(id) }

func Workspace(w string) bool {
	id, ok := strings.CutPrefix(w, "svc-")
	return ok && Valid(id)
}

// Prefix is stable across input formats and boots. A separate source-bound
// suffix distinguishes the proxy and application observations of one request.
func Prefix(workspace, service, environment string) string {
	framed, _ := json.Marshal([]string{"bluesoc/service/1", workspace, service, environment})
	sum := sha256.Sum256(framed)
	return hex.EncodeToString(sum[:16])
}

func Belongs(id, prefix string) bool {
	rest, ok := strings.CutPrefix(id, prefix+":")
	return ok && len(prefix) == 32 && suffix.MatchString(rest)
}
