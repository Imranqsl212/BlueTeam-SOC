package adapters

import (
	"encoding/json"
	"strings"
)

type responseBody struct {
	Status string          `json:"status"`
	Error  json.RawMessage `json:"error"`
	Usage  tokenUsage      `json:"usage"`
	Output []struct {
		Type    string  `json:"type"`
		Role    string  `json:"role"`
		Content []block `json:"content"`
	} `json:"output"`
}

func (o *output) complete(reply responseBody) error {
	if reply.Status != "completed" || exists(reply.Error) {
		return ErrResponse
	}
	var text strings.Builder
	for _, item := range reply.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" {
			return ErrResponse
		}
		for _, part := range item.Content {
			if part.Type != "output_text" || part.Thought || !part.plain() {
				return ErrResponse
			}
			text.WriteString(part.Text)
		}
	}
	if err := o.usage(reply.Usage.Input, reply.Usage.Output); err != nil {
		return err
	}
	if o.emit == nil {
		return o.append(text.String(), "completed")
	}
	// Never accept a truncated or altered sequence of deltas.
	if text.String() != o.text.String() {
		return ErrResponse
	}
	return o.append("", "completed")
}

func (o *output) responseEvent(data []byte) error {
	var event struct {
		Type     string       `json:"type"`
		Delta    string       `json:"delta"`
		Response responseBody `json:"response"`
		Sequence *int64       `json:"sequence_number"`
	}
	if json.Unmarshal(data, &event) != nil {
		return ErrResponse
	}
	// Identical text can represent legitimate repeated tokens. Only use
	// explicit event sequence numbers to reject replayed deltas.
	if event.Sequence != nil {
		if *event.Sequence < 0 || (o.sequence != nil && *event.Sequence <= *o.sequence) {
			return ErrResponse
		}
		o.sequence = event.Sequence
	}
	switch event.Type {
	case "response.output_text.delta":
		return o.append(event.Delta, "")
	case "response.completed":
		return o.complete(event.Response)
	case "response.created", "response.queued", "response.in_progress", "response.output_item.added", "response.output_item.done",
		"response.content_part.added", "response.content_part.done", "response.output_text.done", "response.output_text.annotation.added",
		"response.reasoning_text.delta", "response.reasoning_text.done", "response.reasoning_summary_part.added",
		"response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done":
		return nil
	default:
		return ErrResponse
	}
}
