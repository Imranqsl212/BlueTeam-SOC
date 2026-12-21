package privatefs

import (
	"path/filepath"
	"strings"
)

// RestrictedSource excludes the entire device directory and recognizable
// credential locations from optional file, package and log sources. Pass
// absolute paths and check the resolved path again before reading.
func RestrictedSource(root, path string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if strings.EqualFold(dir, root) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return strings.EqualFold(root, path) || credentialPath(path)
		}
	}
}

// Reject recognizable credential locations before any content read. Only
// the operator can decide whether an arbitrary file is safe to fingerprint.
func credentialPath(path string) bool {
	path = strings.ToLower(filepath.ToSlash(path))
	if strings.HasPrefix(path, "/proc/") || strings.HasPrefix(path, "/dev/") || strings.HasPrefix(path, "/sys/") {
		return true
	}
	for _, component := range strings.Split(path, "/") {
		switch component {
		case ".ssh", ".aws", "keychains", ".gnupg", ".azure", ".kube", ".docker", "credentials", "secrets":
			return true
		}
	}
	base := filepath.Base(path)
	switch base {
	case "shadow", "master.passwd", "identity", "identity.json", "grant.json", "credentials.json", "secrets.json",
		"token", "token.json", "id_rsa", "id_dsa", "id_ed25519", "id_ecdsa", ".netrc", ".npmrc", ".git-credentials":
		return true
	}
	switch filepath.Ext(base) {
	case ".pem", ".key", ".pfx", ".p12", ".kdbx", ".jks", ".grant", ".env", ".secret":
		return true
	}
	return strings.HasPrefix(base, ".env.") || strings.HasPrefix(base, "enroll-") && strings.HasSuffix(base, ".json")
}
