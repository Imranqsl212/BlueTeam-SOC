// Package serviceinbox implements the opt-in, single-recipient loopback
// inbox. It never contacts Blue SOC, checks a case out of the panel or
// forwards a message. Local checkout and a console acknowledgement differ.
package serviceinbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/servicenotify"
)

const (
	MaxEntries      = 256
	MaxReceipts     = 4096
	ReceiptLifetime = 30 * 24 * time.Hour
	maxMessage      = 4096
)

var (
	ErrConfig    = errors.New("use a private inbox with one valid local workspace, service, receiver and non-privileged port")
	ErrState     = errors.New("inbox state missing, changed or invalid, check the private directory and restore the last verified copy")
	ErrBusy      = errors.New("inbox busy, try again")
	ErrWrite     = errors.New("inbox write unconfirmed, check available disk space before retrying")
	ErrMessage   = errors.New("invalid local notification")
	ErrRecipient = errors.New("delivery belongs to a different recipient")
	ErrConflict  = errors.New("delivery ID already accepted with different content")
	ErrFull      = errors.New("inbox at capacity, check unread messages and receipt retention")
	ErrUnknown   = errors.New("notification unavailable in the retained inbox")
)

type Target = servicenotify.Target

func validTarget(t Target) bool {
	return serviceid.Workspace(t.Workspace) && serviceid.Valid(t.Service) &&
		serviceid.Valid(t.ID) && t.Channel == "webhook" && t.Port >= 1024 && t.Port <= 65535
}

// Entry is the safe operator view. Text is reconstructed from the service
// rule catalog. No request body, arbitrary note or action link is stored.
type Entry struct {
	ID         string     `json:"delivery_id"`
	Kind       string     `json:"kind"`
	CaseID     string     `json:"case_id,omitempty"`
	Severity   string     `json:"severity"`
	Text       string     `json:"text"`
	CreatedAt  time.Time  `json:"created_at"`
	ReceivedAt time.Time  `json:"received_at"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
}

func fingerprint(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// The local transport has exactly twelve fields. The sender generates these
// canonical names. A received_at stamp belongs only in a local receipt.
func delivery(data []byte, key string, target Target) (stored, error) {
	if len(data) == 0 || len(data) > maxMessage || !validDigest(key) {
		return stored{}, ErrMessage
	}
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return stored{}, ErrMessage
	}
	seen := map[string]bool{}
	for d.More() {
		name, err := d.Token()
		field, ok := name.(string)
		if err != nil || !ok || seen[field] {
			return stored{}, ErrMessage
		}
		switch field {
		case "version", "delivery_id", "workspace", "service", "receiver", "kind", "case_id", "rule", "route", "severity", "created_at", "summary":
			seen[field] = true
		default:
			return stored{}, ErrMessage
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return stored{}, ErrMessage
		}
	}
	p, err := servicenotify.DecodePreview(data)
	if err != nil || len(seen) != 12 || p.DeliveryID != key {
		return stored{}, ErrMessage
	}
	var fields struct {
		Workspace, Service, Receiver, Kind, Severity string
		CaseID                                       string `json:"case_id"`
	}
	if json.Unmarshal(data, &fields) != nil {
		return stored{}, ErrMessage
	}
	if fields.Workspace != target.Workspace || fields.Service != target.Service || fields.Receiver != target.ID {
		return stored{}, ErrRecipient
	}
	entry := Entry{ID: key, Kind: fields.Kind, CaseID: fields.CaseID, Severity: fields.Severity, Text: p.Text, CreatedAt: p.CreatedAt}
	return stored{Entry: entry, Digest: fingerprint(data)}, nil
}
