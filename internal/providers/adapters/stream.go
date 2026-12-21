package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// SSE accepts CR, LF and CRLF. Dispatch on CR immediately, then consume
// an optional LF even if it arrives in a different transport read.
func eventLines() bufio.SplitFunc {
	var afterCR bool
	return func(data []byte, atEOF bool) (int, []byte, error) {
		start := 0
		if afterCR && len(data) > 0 {
			afterCR = false
			if data[0] == '\n' {
				start++
			}
		}
		if i := bytes.IndexAny(data[start:], "\r\n"); i >= 0 {
			end := start + i
			afterCR = data[end] == '\r'
			return end + 1, data[start:end], nil
		}
		if atEOF && start < len(data) {
			return len(data), data[start:], nil
		}
		return start, nil, nil
	}
}

// Ollama uses NDJSON. The other adapters use SSE data fields separated by
// blank lines. A clean transport EOF alone cannot complete a generation.
func (o *output) stream(ctx context.Context, kind, model string, body io.ReadCloser) error {
	defer body.Close()
	reader := &io.LimitedReader{R: body, N: maxResponse + 1}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 128<<10)
	if kind != "ollama" {
		scanner.Split(eventLines())
	}
	firstLine := true
	var data bytes.Buffer
	hasData := false
	ended, trailer := false, false
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reader.N <= 0 || !utf8.Valid(scanner.Bytes()) {
			return ErrResponse
		}
		line := scanner.Text()
		if kind != "ollama" {
			if firstLine {
				// A leading UTF-8 BOM must not hide a data or error field.
				line = strings.TrimPrefix(line, "\ufeff")
				firstLine = false
			}
			field, value, _ := strings.Cut(line, ":")
			if field == "event" && strings.TrimSpace(value) == "error" {
				return ErrResponse
			}
			if field == "data" {
				// Both "data" and "data:" contribute an empty field.
				if hasData {
					data.WriteByte('\n')
				}
				hasData = true
				data.WriteString(strings.TrimPrefix(value, " "))
				continue
			}
			if line != "" || !hasData {
				continue
			}
			line = data.String()
			data.Reset()
			hasData = false
		} else if line == "" {
			continue
		}
		if ended {
			if trailer {
				return ErrResponse
			}
			trailer = true
			if kind == "responses" && line == "[DONE]" {
				continue
			}
			// A Gemini trailer is accepted only as a final usage payload
			// by consumeGemini. It cannot append or replace the answer.
			if kind != "gemini" {
				return ErrResponse
			}
		}
		if kind == "responses" {
			if err := o.responseEvent([]byte(line)); err != nil {
				return err
			}
			ended = o.stop == "completed"
			continue
		}
		if line == "[DONE]" && kind != "anthropic" && kind != "ollama" && kind != "gemini" {
			if o.stop != "stop" {
				return ErrResponse
			}
			ended = true
			continue
		}
		var msg completion
		if json.Unmarshal([]byte(line), &msg) != nil {
			return ErrResponse
		}
		if err := o.consume(kind, model, msg); err != nil {
			return err
		}
		switch kind {
		case "ollama":
			ended = msg.Done
		case "anthropic":
			ended = msg.Type == "message_stop"
		case "gemini":
			ended = o.stop == "STOP"
		}
	}
	if scanner.Err() != nil || reader.N <= 0 || !ended || hasData {
		return ErrResponse
	}
	return nil
}
