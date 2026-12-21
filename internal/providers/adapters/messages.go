package adapters

import (
	"encoding/json"
	"strings"
)

// Some OpenAI-compatible servers return typed text parts instead of a single
// string. Reassemble only plain text. Tool requests and media are not text.
type chatText string

func (t *chatText) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || raw[0] != '[' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ErrResponse
		}
		*t = chatText(s)
		return nil
	}
	var parts []block
	if json.Unmarshal(raw, &parts) != nil {
		return ErrResponse
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Type != "text" || part.Thought || !part.plain() {
			return ErrResponse
		}
		text.WriteString(part.Text)
	}
	*t = chatText(text.String())
	return nil
}

func (b block) plain() bool {
	return !exists(b.Function) && !exists(b.FunctionResponse) && !exists(b.Executable) &&
		!exists(b.Execution) && !exists(b.Inline) && !exists(b.File)
}

// Anthropic Messages sends content blocks in order. Hidden reasoning and
// signatures are discarded before either the buffer or caller can see them.
type messageState struct {
	started bool
	block   string
	index   int
}

func (o *output) messageUsage(u tokenUsage) error {
	input := u.Input
	if u.CacheWrite != nil || u.CacheRead != nil {
		if input == nil {
			return ErrResponse
		}
		total := 0
		for _, count := range []*int{input, u.CacheWrite, u.CacheRead} {
			if count == nil {
				continue
			}
			if *count < 0 || *count > (1<<24)-total {
				return ErrResponse
			}
			total += *count
		}
		input = &total
	}
	return o.usage(input, u.Output)
}

func (o *output) consumeMessage(reply completion) error {
	if err := o.messageUsage(reply.Usage); err != nil {
		return err
	}
	if o.emit == nil {
		if reply.Type != "" && reply.Type != "message" || reply.Stop != "end_turn" ||
			reply.Role != "" && reply.Role != "assistant" {
			return ErrResponse
		}
		var text strings.Builder
		for _, b := range reply.Content {
			switch b.Type {
			case "text":
				if b.Thought || !b.plain() {
					return ErrResponse
				}
				text.WriteString(b.Text)
			case "thinking", "redacted_thinking":
				continue
			default:
				return ErrResponse
			}
		}
		return o.append(text.String(), reply.Stop)
	}
	s := &o.message
	switch reply.Type {
	case "ping":
		return nil
	case "message_start":
		if s.started || reply.Message.Role != "" && reply.Message.Role != "assistant" {
			return ErrResponse
		}
		s.started = true
		return o.messageUsage(reply.Message.Usage)
	}
	if !s.started || reply.Index != nil && *reply.Index != s.index {
		return ErrResponse
	}
	switch reply.Type {
	case "content_block_start":
		if s.block != "" || o.stop != "" {
			return ErrResponse
		}
		s.block = reply.Start.Type
		switch s.block {
		case "text":
			if reply.Start.Thought || !reply.Start.plain() {
				return ErrResponse
			}
			return o.append(reply.Start.Text, "")
		case "thinking", "redacted_thinking":
			return nil
		}
	case "content_block_delta":
		switch {
		case s.block == "text" && reply.Delta.Type == "text_delta":
			return o.append(reply.Delta.Text, "")
		case s.block == "thinking" && (reply.Delta.Type == "thinking_delta" || reply.Delta.Type == "signature_delta"):
			return nil
		}
	case "content_block_stop":
		if s.block == "" {
			return ErrResponse
		}
		s.block = ""
		s.index++
		return nil
	case "message_delta":
		if s.block != "" || reply.Delta.Stop != "end_turn" {
			return ErrResponse
		}
		return o.append("", reply.Delta.Stop)
	case "message_stop":
		if s.block == "" && o.stop == "end_turn" {
			return nil
		}
	}
	return ErrResponse
}

func (o *output) consumeGemini(reply completion) error {
	if reply.Feedback.BlockReason != "" {
		return ErrResponse
	}
	m := reply.Metadata
	if m.Thoughts < 0 || m.Thoughts > o.limit {
		return ErrResponse
	}
	if m.Completion != nil {
		if *m.Completion < 0 || *m.Completion > o.limit-m.Thoughts {
			return ErrResponse
		}
		total := *m.Completion + m.Thoughts
		m.Completion = &total
	}
	if err := o.usage(m.Prompt, m.Completion); err != nil {
		return err
	}
	if len(reply.Candidates) == 0 && o.emit != nil && o.stop == "STOP" && m.Completion != nil {
		// Some gateways put the final token counts in their own SSE frame.
		return nil
	}
	if len(reply.Candidates) != 1 || o.stop != "" {
		return ErrResponse
	}
	candidate := reply.Candidates[0]
	if candidate.Index != 0 || candidate.Content.Role != "" && candidate.Content.Role != "model" ||
		candidate.Finish != "" && candidate.Finish != "STOP" {
		return ErrResponse
	}
	for _, rating := range candidate.Safety {
		if rating.Blocked {
			return ErrResponse
		}
	}
	var text strings.Builder
	for _, part := range candidate.Content.Parts {
		if !part.plain() {
			return ErrResponse
		}
		if !part.Thought {
			text.WriteString(part.Text)
		}
	}
	return o.append(text.String(), candidate.Finish)
}
