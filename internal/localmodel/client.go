// Package localmodel selects one pre-existing finding using an optional
// loopback Ollama service. Only the application can authorize that selection.
package localmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	allowedModel  = "qwen2.5-coder:1.5b"
	deadline      = 10 * time.Second
	contextTokens = 512
	outputLimit   = 24
	requestLimit  = 2048
	responseLimit = 16 << 10
)

type Client struct {
	url   string
	model string
	http  *http.Client
}

type Result struct {
	Index, InputTokens, OutputTokens int
	Model                            string
	ElapsedMS                        int64
}

var (
	invalidInput = errors.New("invalid local model selection request")
	badReply     = errors.New("invalid local model selection response")
	unavailable  = errors.New("local model unavailable")
)

// New validates the complete endpoint without contacting the service.
func New(endpoint, model string) (*Client, error) {
	port, ok := strings.CutPrefix(endpoint, "http://127.0.0.1:")
	n, err := strconv.ParseUint(port, 10, 16)
	if !ok || err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
		return nil, errors.New("local model endpoint must be http://127.0.0.1:PORT")
	}
	if model != allowedModel {
		return nil, errors.New("only " + allowedModel + " is allowed for local selection")
	}
	address := "127.0.0.1:" + port
	dialer := net.Dialer{}
	transport := &http.Transport{
		// No environment proxy, hostname resolution, retries or redirects.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != address {
				return nil, unavailable
			}
			return dialer.DialContext(ctx, "tcp4", address)
		},
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 8192,
	}
	return &Client{
		url: endpoint + "/api/generate", model: model,
		http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Only fixed prompts and a closed vocabulary can reach the generator.
func payload(model, question string, kinds []string) ([]byte, error) {
	switch question {
	case "lineage", "contrast", "gap", "next":
	default:
		return nil, invalidInput
	}
	if len(kinds) < 1 || len(kinds) > 3 {
		return nil, invalidInput
	}
	indices := make([]int, len(kinds))
	var prompt strings.Builder
	prompt.WriteString("Match the question to the candidate whose tags contain that question. Return only JSON with the integer index.\nindex | candidate | question tags\n")
	for i, kind := range kinds {
		if slices.Contains(kinds[:i], kind) {
			return nil, invalidInput
		}
		var tags string
		switch kind {
		case "Correlation":
			tags = "lineage"
			if !slices.Contains(kinds, "Alternative") {
				tags += " contrast"
			}
		case "Alternative":
			tags = "contrast"
		case "Uncertainty":
			tags = "gap next"
		default:
			return nil, invalidInput
		}
		indices[i] = i
		fmt.Fprintf(&prompt, "%d | %s | %s\n", i, kind, tags)
	}
	fmt.Fprintf(&prompt, "Question: %s\nJSON:", question)
	type object map[string]any
	raw, err := json.Marshal(object{
		"model": model, "prompt": prompt.String(), "stream": false, "think": false,
		"format": object{"type": "object", "additionalProperties": false, "required": []string{"index"},
			"properties": object{"index": object{"type": "integer", "enum": indices}}},
		"options": object{"temperature": 0, "seed": 0, "num_ctx": contextTokens, "num_predict": outputLimit},
	})
	if err != nil || len(raw) > requestLimit {
		return nil, invalidInput
	}
	return raw, nil
}

// Select performs a single bounded request. A valid index still needs an
// independent check against the case, question and supporting evidence.
func (c *Client) Select(parent context.Context, question string, kinds []string) (Result, error) {
	start := time.Now()
	if c == nil || c.http == nil {
		return Result{}, unavailable
	}
	ctx, cancel := context.WithTimeout(parent, deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	data, err := payload(c.model, question, kinds)
	if err != nil {
		return Result{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(data))
	if err != nil {
		return Result{}, invalidInput
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > responseLimit || resp.Header.Get("Content-Encoding") != "" {
		return Result{}, badReply
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil || len(raw) > responseLimit {
		return Result{}, badReply
	}
	result, err := readSelection(raw, c.model, len(kinds))
	if err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	result.ElapsedMS = time.Since(start).Milliseconds()
	return result, nil
}

// Parse only known response members, rejecting duplicate fields and aliases.
// Metadata such as timings and token IDs is never forwarded to the caller.
func readSelection(raw []byte, model string, count int) (Result, error) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return Result{}, badReply
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return Result{}, badReply
	}
	var result Result
	var answer, reason string
	var done bool
	fields := map[string]any{
		"model": &result.Model, "response": &answer, "done": &done, "done_reason": &reason,
		"prompt_eval_count": &result.InputTokens, "eval_count": &result.OutputTokens,
	}
	var ignored json.RawMessage
	for _, key := range []string{"created_at", "context", "total_duration", "load_duration", "prompt_eval_duration", "prompt_eval_cached_count", "eval_duration"} {
		fields[key] = &ignored
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return Result{}, badReply
		}
		delete(fields, key)
	}
	if !done || reason != "stop" || result.Model != model || result.InputTokens < 1 || result.OutputTokens < 1 ||
		result.OutputTokens > outputLimit || result.InputTokens > contextTokens-result.OutputTokens ||
		len(answer) > 128 {
		return Result{}, badReply
	}
	// A byte comparison after JSON whitespace removal also rejects duplicate
	// keys, aliases, strings, fractions, negative zero and trailing values.
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(answer)) != nil {
		return Result{}, badReply
	}
	for i := 0; i < count; i++ {
		if compact.String() == `{"index":`+strconv.Itoa(i)+"}" {
			result.Index = i
			return result, nil
		}
	}
	return Result{}, badReply
}
