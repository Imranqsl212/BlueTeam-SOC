package servicenotify

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"bluesoc/internal/serviceid"
)

// Preview is a local, non-interactive rendering of an already minimized
// webhook receipt. No actor, recipient address or channel credential survives.
type Preview struct {
	DeliveryID string
	CreatedAt  time.Time
	Text       string
}

// DecodePreview accepts one synthetic webhook document or one receiver row.
// Rebuild the summary from the same rule catalog as the service. Never
// interpolate an incoming free-form string into another channel.
func DecodePreview(raw []byte) (Preview, error) {
	if len(raw) > 4096 {
		return Preview{}, ErrInvalid
	}
	var row struct {
		receipt
		ReceivedAt string `json:"received_at,omitempty"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&row) != nil || d.Decode(new(any)) != io.EOF || row.Version != 1 ||
		!scope(row.Workspace, row.Service) || !serviceid.Valid(row.Receiver) || !hexID.MatchString(row.DeliveryID) {
		return Preview{}, ErrInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil || at.IsZero() {
		return Preview{}, ErrInvalid
	}
	preview := Preview{DeliveryID: row.DeliveryID, CreatedAt: at.UTC()}
	var summary string
	if row.Kind == "test" {
		if row.Rule != "" || row.Route != "" || row.CaseID != "" || row.Severity != "low" {
			return Preview{}, ErrInvalid
		}
		summary = testSummary
	} else {
		m := Message{Key: row.DeliveryID, CaseID: row.CaseID, Kind: row.Kind, Rule: row.Rule, Route: row.Route, Severity: row.Severity}
		if !m.valid() {
			return Preview{}, ErrInvalid
		}
		summary = summaryFor(row.Rule, row.Kind)
	}
	if row.Summary != summary {
		return Preview{}, ErrInvalid
	}
	preview.Text = "Blue SOC | " + row.Service + " | " + row.Kind + " | " + row.Severity + "\n" + summary
	if row.CaseID != "" {
		if row.Route != "" {
			preview.Text += "\nRoute " + row.Route
		}
		preview.Text += "\nReview " + row.CaseID + " in the console."
	}
	return preview, nil
}
