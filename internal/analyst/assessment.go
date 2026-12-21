package analyst

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"bluesoc/internal/providers/adapters"
)

type assessment struct {
	Pattern string `json:"pattern"`
	Check   string `json:"check"`
}

func (c chain) defaultCheck() string {
	if c.dns != "" {
		return "network"
	}
	if c.file != "" {
		return "file"
	}
	return "authorization"
}

func nextAction(check string, ru language) string {
	switch check {
	case "network":
		return ru.text("Review authorized network or proxy logs for a completed connection and evidence of transferred bytes during this interval.", "Проверьте разрешённые сетевые журналы и логи прокси за этот период на наличие соединения и переданных байтов.")
	case "file":
		return ru.text("Compare the recorded file creation with the authorized export schedule and retained file metadata.", "Сравните создание файла с согласованным расписанием выгрузок и сохранёнными метаданными файла.")
	default:
		return ru.text("Confirm the initiating user's authorization and the expected job schedule with the system owner.", "Уточните у владельца системы полномочия пользователя и расписание заданий.")
	}
}

const classificationSchema = `{"type":"object","additionalProperties":false,"required":["pattern","check"],"properties":{"pattern":{"type":"string","enum":["both","file","dns","neither"]},"check":{"type":"string","enum":["network","file","authorization"]}}}`

// Only a finite vocabulary of derived facts can cross this boundary. The
// question, notes, imported fields, paths, identifiers and dates stay local.
func (c chain) assess(ctx context.Context, client Generator, provider, model, _ string) (assessment, adapters.Result, error) {
	if !adapters.ValidModelID(model) {
		return assessment{}, adapters.Result{}, adapters.ErrRequest
	}
	observed := []string{}
	if c.file != "" {
		observed = append(observed, "file_create")
	}
	if c.dns != "" {
		observed = append(observed, "dns_query")
	}
	types, _ := json.Marshal(observed)
	request := adapters.Request{
		Model: model, JSON: true, MaxTokens: 96,
		System: "Classify linked file creation and DNS query evidence. Do not infer compromise or transfer.",
		Prompt: fmt.Sprintf(`Select the JSON object matching the observed event types.
[] -> {"pattern":"neither","check":"authorization"}
["file_create"] -> {"pattern":"file","check":"file"}
["dns_query"] -> {"pattern":"dns","check":"network"}
["file_create","dns_query"] -> {"pattern":"both","check":"network"}
%s ->`, types),
	}
	if provider == "ollama" || provider == "ollama-local" || provider == "ollama-cli" {
		request.Schema = json.RawMessage(classificationSchema)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := client.Generate(ctx, request)
	if ctx.Err() != nil {
		return assessment{}, adapters.Result{}, ctx.Err()
	}
	if err != nil {
		return assessment{}, adapters.Result{}, err
	}
	value, ok := c.validate(result.Text)
	if !ok {
		return assessment{}, adapters.Result{}, ErrProof
	}
	result.Text = ""
	return value, result, nil
}

func (c chain) validate(text string) (assessment, bool) {
	if len(text) > 512 || !json.Valid([]byte(text)) {
		return assessment{}, false
	}
	// The grammar has two exact keys in either order. Reject duplicates,
	// aliases, additional fields, tool calls and unsupported conclusions.
	decoder := json.NewDecoder(bytes.NewBufferString(text))
	if token, _ := decoder.Token(); token != json.Delim('{') {
		return assessment{}, false
	}
	var v assessment
	fields := map[string]*string{"pattern": &v.Pattern, "check": &v.Check}
	for decoder.More() {
		token, err := decoder.Token()
		key, _ := token.(string)
		if err != nil || fields[key] == nil || decoder.Decode(fields[key]) != nil {
			return assessment{}, false
		}
		delete(fields, key)
	}
	pattern := "neither"
	switch {
	case c.file != "" && c.dns != "":
		pattern = "both"
	case c.file != "":
		pattern = "file"
	case c.dns != "":
		pattern = "dns"
	}
	checkOK := v.Check == "authorization" || (v.Check == "network" && c.dns != "") || (v.Check == "file" && c.file != "")
	return v, len(fields) == 0 && v.Pattern == pattern && checkOK
}
