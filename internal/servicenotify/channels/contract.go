// Package channels provides local message contract fixtures. It has no
// transport, credential fields, real destinations or delivery side effects.
package channels

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime/quotedprintable"
	"strconv"
	"time"

	"bluesoc/internal/servicefixture"
	"bluesoc/internal/servicenotify"
)

type Format string

const (
	Slack    Format = "slack"
	Discord  Format = "discord"
	Telegram Format = "telegram"
	Email    Format = "email"
)

// Draft identifies only a local format. Wait requests the Discord response
// body in the contract. Nothing here can mark a queue delivery accepted.
type Draft struct {
	Format    Format
	MediaType string
	Wait      bool
	Body      []byte
	text      string
	rendered  [32]byte
}

var errFormat = errors.New("unsupported offline channel format")

// Re-render a stored receipt on restart. A previously rendered body or
// format edited after review cannot confirm a different fixture.
func (d Draft) digest() [32]byte {
	data, _ := json.Marshal([]any{d.Format, d.MediaType, d.Wait, d.Body})
	return sha256.Sum256(data)
}

// Render prepares a local preview from a webhook receipt. The synthetic
// Telegram ID and reserved email addresses must never be used for delivery.
func Render(format Format, raw []byte) (Draft, error) {
	if !servicefixture.ValidObject(raw, 4096) {
		return Draft{}, servicenotify.ErrInvalid
	}
	n, err := servicenotify.DecodePreview(raw)
	if err != nil {
		return Draft{}, err
	}
	out := Draft{Format: format, MediaType: "application/json", text: n.Text}
	var body any
	switch format {
	case Slack:
		body = map[string]any{
			"text": n.Text,
			"blocks": []any{map[string]any{"type": "section",
				"text": map[string]any{"type": "plain_text", "text": n.Text, "emoji": false}}},
		}
	case Discord:
		out.Wait = true
		body = map[string]any{"content": n.Text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case Telegram:
		body = map[string]any{"chat_id": 0, "text": n.Text, "link_preview_options": map[string]any{"is_disabled": true}}
	case Email:
		out.MediaType = "message/rfc822"
		var message bytes.Buffer
		fmt.Fprintf(&message, "Date: %s\r\nFrom: Blue SOC <fixture@blue.invalid>\r\nTo: review@blue.invalid\r\n",
			n.CreatedAt.Format(time.RFC1123Z))
		fmt.Fprintf(&message, "Message-ID: <%s@blue.invalid>\r\nSubject: Blue SOC service notice\r\n", n.DeliveryID)
		message.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		writer := quotedprintable.NewWriter(&message)
		if _, err := writer.Write([]byte(n.Text + "\n")); err != nil {
			return Draft{}, err
		}
		if err := writer.Close(); err != nil {
			return Draft{}, err
		}
		out.Body = message.Bytes()
		out.rendered = out.digest()
		return out, nil
	default:
		return Draft{}, errFormat
	}
	out.Body, err = json.Marshal(body)
	if err != nil {
		return Draft{}, err
	}
	out.rendered = out.digest()
	return out, nil
}

// MatchesReceipt checks a simulated provider response. For email, status is
// the SMTP reply to the final DATA terminator, not an HTTP status.
func (d Draft) MatchesReceipt(status int, raw []byte) bool {
	return d.Assess(Response{Status: status, Body: raw}).State == FixtureMatch
}

func (d Draft) matches(status int, raw []byte) bool {
	if d.Format == Email {
		return status == 250
	}
	if status != 200 {
		return false
	}
	switch d.Format {
	case Slack:
		return bytes.Equal(bytes.TrimSpace(raw), []byte("ok"))
	case Discord:
		var msg struct {
			ID      string `json:"id"`
			Content string `json:"content"`
		}
		if !d.Wait || !servicefixture.DecodeObject(raw, maxResponse, &msg) || msg.Content != d.text {
			return false
		}
		id, err := strconv.ParseUint(msg.ID, 10, 64)
		return err == nil && id > 0 && msg.ID == strconv.FormatUint(id, 10)
	case Telegram:
		var result struct {
			OK        bool            `json:"ok"`
			ErrorCode json.RawMessage `json:"error_code"`
			Result    struct {
				MessageID int64 `json:"message_id"`
				Chat      struct {
					ID *int64 `json:"id"`
				} `json:"chat"`
				Text string `json:"text"`
			} `json:"result"`
		}
		return servicefixture.DecodeObject(raw, maxResponse, &result) && result.OK && len(result.ErrorCode) == 0 && result.Result.MessageID > 0 &&
			result.Result.Chat.ID != nil && *result.Result.Chat.ID == 0 && result.Result.Text == d.text
	}
	return false
}
