package channels

import (
	"encoding/json"
	"strconv"

	"bluesoc/internal/servicefixture"
)

const maxResponse = 16 << 10

// Response contains only local test input. RetryAfter, when present, is
// the simulated HTTP Retry-After header in seconds.
type Response struct {
	Status     int
	Body       []byte
	RetryAfter string
}

// Assessment cannot acknowledge a delivery or cause an automatic retry.
// A missing or unreadable wait hint stays absent.
type Assessment struct {
	State             string  `json:"state"`
	RetryAfterSeconds float64 `json:"retry_after_seconds,omitempty"`
}

const (
	FixtureMatch   = "matches_fixture"
	InvalidDraft   = "draft_changed"
	NoConfirmation = "unconfirmed"
	Limited        = "rate_limited"
	Temporary      = "temporary_failure"
	Declined       = "declined"
)

func (d Draft) Assess(r Response) Assessment {
	if d.text == "" || len(d.Body) > 8192 || d.rendered != d.digest() {
		return Assessment{State: InvalidDraft}
	}
	if len(r.Body) > maxResponse {
		return Assessment{State: NoConfirmation}
	}
	if d.matches(r.Status, r.Body) {
		return Assessment{State: FixtureMatch}
	}
	if d.Format == Email {
		switch r.Status / 100 {
		case 4:
			return Assessment{State: Temporary}
		case 5:
			return Assessment{State: Declined}
		}
	} else {
		switch r.Status {
		case 429:
			return Assessment{State: Limited, RetryAfterSeconds: d.delayHint(r)}
		case 400, 401, 403, 404:
			return Assessment{State: Declined}
		}
	}
	return Assessment{State: NoConfirmation}
}

func (d Draft) delayHint(r Response) float64 {
	var hint float64
	if d.Format == Discord || d.Format == Slack {
		if seconds, err := strconv.ParseUint(r.RetryAfter, 10, 53); err == nil {
			hint = float64(seconds)
		}
	}
	if d.Format == Slack {
		return hint
	}
	var body map[string]any
	if !servicefixture.DecodeObject(r.Body, maxResponse, &body) {
		return hint
	}
	if d.Format == Discord {
		if raw, ok := body["retry_after"].(json.Number); ok {
			if seconds, err := raw.Float64(); err == nil {
				hint = max(hint, seconds)
			}
		}
	}
	if d.Format == Telegram && body["ok"] == false && body["error_code"] == json.Number("429") {
		parameters, _ := body["parameters"].(map[string]any)
		if raw, ok := parameters["retry_after"].(json.Number); ok {
			if seconds, err := strconv.ParseUint(raw.String(), 10, 53); err == nil {
				hint = float64(seconds)
			}
		}
	}
	return hint
}
