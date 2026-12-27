package channels_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"

	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicenotify/channels"
)

func row() map[string]any {
	return map[string]any{
		"version": 1, "delivery_id": strings.Repeat("f", 64), "workspace": "svc-lab",
		"service": "shop", "receiver": "oncall", "case_id": "case-" + strings.Repeat("1", 24),
		"rule": "auth_denials", "kind": "incident", "severity": "high", "route": "/api/login",
		"created_at": "2026-01-01T12:00:00.120Z", "received_at": "2026-01-01T12:00:00.650Z",
		"summary": "Application records confirm refused sign-ins on this route. Review the related traffic. The cause remains unknown.",
	}
}

func encode(m map[string]any) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

func TestPlainTextChannelDocumentsAndProviderReceipts(t *testing.T) {
	input := encode(row())
	original, err := servicenotify.DecodePreview(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(original.Text, "/api/login") || !strings.Contains(original.Text, "case-") {
		t.Fatal(original.Text)
	}
	for _, kind := range []channels.Format{channels.Slack, channels.Discord, channels.Telegram} {
		draft, err := channels.Render(kind, input)
		if err != nil || draft.MediaType != "application/json" || len(draft.Body) > 2000 {
			t.Fatal(kind, err)
		}
		for _, excluded := range []string{"oncall", "svc-lab", "https://", "authorization", "acknowledged_by"} {
			if bytes.Contains(draft.Body, []byte(excluded)) {
				t.Fatal("unexpected field", kind, excluded)
			}
		}
		var payload map[string]any
		if json.Unmarshal(draft.Body, &payload) != nil {
			t.Fatal("invalid JSON", kind)
		}
		switch kind {
		case channels.Slack:
			section := payload["blocks"].([]any)[0].(map[string]any)
			text := section["text"].(map[string]any)
			if text["type"] != "plain_text" || text["text"] != original.Text || payload["text"] != original.Text ||
				!draft.MatchesReceipt(200, []byte("ok\n")) || draft.MatchesReceipt(200, []byte("invalid_payload")) {
				t.Fatal(kind)
			}
		case channels.Discord:
			mentions := payload["allowed_mentions"].(map[string]any)
			if !draft.Wait || len(mentions["parse"].([]any)) != 0 || payload["content"] != original.Text ||
				!draft.MatchesReceipt(200, encode(map[string]any{"id": "42", "content": original.Text})) ||
				draft.MatchesReceipt(204, nil) || draft.MatchesReceipt(200, []byte(`{"id":"42","content":"wrong"}`)) {
				t.Fatal(kind)
			}
		case channels.Telegram:
			result := map[string]any{"message_id": 1, "chat": map[string]any{"id": 0}, "text": original.Text}
			if payload["chat_id"] != float64(0) || payload["text"] != original.Text || payload["parse_mode"] != nil ||
				!draft.MatchesReceipt(200, encode(map[string]any{"ok": true, "result": result})) ||
				draft.MatchesReceipt(200, encode(map[string]any{"ok": false, "result": result})) {
				t.Fatal(kind)
			}
			result["chat"] = map[string]any{"id": 13}
			if draft.MatchesReceipt(200, encode(map[string]any{"ok": true, "result": result})) {
				t.Fatal("wrong recipient")
			}
		}
		if draft.MatchesReceipt(429, []byte("ok")) || draft.MatchesReceipt(200, bytes.Repeat([]byte("x"), 20000)) {
			t.Fatal(kind)
		}
	}
}

func TestEmailIsLocalMIMEWithSyntheticAddresses(t *testing.T) {
	input := encode(row())
	draft, err := channels.Render(channels.Email, input)
	if err != nil || draft.MediaType != "message/rfc822" {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(draft.Body))
	if err != nil {
		t.Fatal(err)
	}
	typ, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || typ != "text/plain" || params["charset"] != "UTF-8" || msg.Header.Get("MIME-Version") != "1.0" {
		t.Fatal(typ, params, err)
	}
	if _, err := msg.Header.Date(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"From", "To"} {
		addresses, err := msg.Header.AddressList(h)
		if err != nil || len(addresses) != 1 || !strings.HasSuffix(addresses[0].Address, "@blue.invalid") {
			t.Fatal(h, err)
		}
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil || !bytes.Contains(body, []byte("Review case-")) || bytes.Contains(body, []byte("oncall")) {
		t.Fatal(err)
	}
	if !draft.MatchesReceipt(250, nil) || draft.MatchesReceipt(354, nil) || draft.MatchesReceipt(200, nil) {
		t.Fatal("SMTP acknowledgement")
	}
}

func TestOnlyMinimizedReceiptsCanBeRendered(t *testing.T) {
	for key, value := range map[string]any{"summary": "synthetic note", "raw": "synthetic content", "route": "/api/login?example=1",
		"kind": "arbitrary", "service": "name\nextra", "case_id": "unknown", "version": 2} {
		m := row()
		m[key] = value
		if _, err := channels.Render(channels.Email, encode(m)); err == nil {
			t.Fatal("unexpected acceptance", key)
		}
	}
	if _, err := channels.Render(channels.Format("other"), encode(row())); err == nil {
		t.Fatal("unavailable channel")
	}
	r := row()
	r["kind"] = "recovery"
	r["severity"] = "low"
	r["summary"] = "The observed condition has cleared. Review the case before closure."
	if _, err := channels.Render(channels.Slack, encode(r)); err != nil {
		t.Fatal(err)
	}
	r["kind"] = "test"
	r["case_id"] = ""
	r["rule"] = ""
	r["route"] = ""
	r["summary"] = "Blue SOC notification channel test. No incident or action was created."
	if _, err := channels.Render(channels.Telegram, encode(r)); err != nil {
		t.Fatal(err)
	}
}
