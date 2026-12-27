package channels_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicenotify/channels"
)

func drafts(t *testing.T, format channels.Format) (channels.Draft, channels.Response) {
	t.Helper()
	raw := encode(row())
	draft, err := channels.Render(format, raw)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := servicenotify.DecodePreview(raw)
	if err != nil {
		t.Fatal(err)
	}
	reply := channels.Response{Status: 200}
	switch format {
	case channels.Slack:
		reply.Body = []byte("ok")
	case channels.Discord:
		reply.Body = encode(map[string]any{"id": "42", "content": preview.Text})
	case channels.Telegram:
		reply.Body = encode(map[string]any{"ok": true, "result": map[string]any{
			"message_id": 1, "chat": map[string]any{"id": 0}, "text": preview.Text}})
	case channels.Email:
		reply.Status = 250
	}
	return draft, reply
}

func TestFixtureAcceptanceRequiresTheReviewedDraft(t *testing.T) {
	for _, format := range []channels.Format{channels.Slack, channels.Discord, channels.Telegram, channels.Email} {
		current, response := drafts(t, format)
		if current.Assess(response).State != channels.FixtureMatch || !current.MatchesReceipt(response.Status, response.Body) {
			t.Fatal("expected matching fixture", format)
		}
		// Restart from the minimized receipt. A raw serialized draft
		// lacks its original rendering context.
		again, err := channels.Render(format, encode(row()))
		if err != nil || !bytes.Equal(current.Body, again.Body) || again.Assess(response) != current.Assess(response) {
			t.Fatal("unstable rendering", format)
		}
		raw, _ := json.Marshal(current)
		var copied channels.Draft
		if json.Unmarshal(raw, &copied) != nil || copied.Assess(response).State != channels.InvalidDraft {
			t.Fatal("detached draft", format)
		}
		for _, edit := range []func(*channels.Draft){
			func(d *channels.Draft) { d.Body = append(bytes.Clone(d.Body), ' ') },
			func(d *channels.Draft) { d.MediaType = "text/plain" },
			func(d *channels.Draft) { d.Wait = !d.Wait },
			func(d *channels.Draft) { d.Format = channels.Format("different") },
		} {
			changed := current
			edit(&changed)
			if changed.Assess(response).State != channels.InvalidDraft || changed.MatchesReceipt(response.Status, response.Body) {
				t.Fatal("modified rendering matched", format)
			}
		}
	}
}

func TestAmbiguousSyntheticReplyCannotConfirmDelivery(t *testing.T) {
	for _, edit := range []struct {
		format    channels.Format
		old, next string
	}{
		{channels.Discord, `"id":"42"`, `"id":"43","id":"42"`},
		{channels.Discord, `"id":"42"`, `"id":"18446744073709551616"`},
		{channels.Discord, `"id":"42"`, `"id":"042"`},
		{channels.Telegram, `"ok":true`, `"ok":false,"ok":true`},
		{channels.Telegram, `"ok":true`, `"ok":true,"error_code":429`},
		{channels.Telegram, `"id":0`, `"id":1,"ID":0`},
		{channels.Telegram, `"message_id":1`, `"message_id":0`},
	} {
		draft, response := drafts(t, edit.format)
		changed := bytes.Replace(response.Body, []byte(edit.old), []byte(edit.next), 1)
		if bytes.Equal(response.Body, changed) {
			t.Fatal("bad fixture edit", edit)
		}
		response.Body = changed
		if draft.Assess(response).State != channels.NoConfirmation {
			t.Fatal("ambiguous receipt", edit)
		}
	}
	raw := encode(row())
	dup := bytes.Replace(raw, []byte(`"service":"shop"`), []byte(`"service":"other","service":"shop"`), 1)
	if _, err := channels.Render(channels.Slack, dup); err == nil {
		t.Fatal("ambiguous source receipt")
	}
}

func TestProviderOutcomesAreHintsOnly(t *testing.T) {
	for _, sample := range []struct {
		format              channels.Format
		status              int
		header, body, state string
		seconds             float64
	}{
		{channels.Slack, 429, "30", "", channels.Limited, 30},
		{channels.Slack, 429, "-1", "", channels.Limited, 0},
		{channels.Slack, 500, "", "ok", channels.NoConfirmation, 0},
		{channels.Slack, 404, "", "ok", channels.Declined, 0},
		{channels.Discord, 204, "", "", channels.NoConfirmation, 0},
		{channels.Discord, 429, "", `{"retry_after":2.125}`, channels.Limited, 2.125},
		{channels.Discord, 429, "3", `{"retry_after":2.125}`, channels.Limited, 3},
		{channels.Discord, 429, "1", `{"retry_after":2.125}`, channels.Limited, 2.125},
		{channels.Discord, 429, "", `{"retry_after":4,"retry_after":2}`, channels.Limited, 0},
		{channels.Discord, 429, "", `{"retry_after":-2}`, channels.Limited, 0},
		{channels.Telegram, 429, "", `{"ok":false,"error_code":429,"parameters":{"retry_after":7}}`, channels.Limited, 7},
		{channels.Telegram, 429, "", `{"ok":false,"error_code":429,"parameters":{"retry_after":7.5}}`, channels.Limited, 0},
		{channels.Telegram, 429, "", `{"ok":true,"error_code":429,"parameters":{"retry_after":7}}`, channels.Limited, 0},
		{channels.Email, 451, "", "", channels.Temporary, 0},
		{channels.Email, 550, "", "", channels.Declined, 0},
		{channels.Email, 354, "", "", channels.NoConfirmation, 0},
	} {
		d, _ := drafts(t, sample.format)
		result := d.Assess(channels.Response{Status: sample.status, RetryAfter: sample.header, Body: []byte(sample.body)})
		if result.State != sample.state || result.RetryAfterSeconds != sample.seconds || d.MatchesReceipt(sample.status, []byte(sample.body)) {
			t.Fatal(sample.format, sample.status, result)
		}
	}
}
