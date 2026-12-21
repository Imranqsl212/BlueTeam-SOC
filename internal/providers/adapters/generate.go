package adapters

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/providers/router"
)

type object = map[string]any

func payload(kind string, r Request, stream bool) (string, object, error) {
	if r.ZeroTemperature && kind != "openai" && kind != "custom" {
		return "", nil, ErrRequest
	}
	if !validID(kind, r.Model) || strings.TrimSpace(r.Prompt) == "" || len(r.Prompt)+len(r.System) > maxPrompt ||
		!utf8.ValidString(r.System) || !utf8.ValidString(r.Prompt) || r.MaxTokens < 1 || r.MaxTokens > 4096 ||
		(len(r.Schema) > 0 && (kind != "ollama" || !r.JSON || len(r.Schema) > 4096 || !json.Valid(r.Schema))) {
		return "", nil, ErrRequest
	}
	system := r.System
	if r.JSON {
		system += "\nReturn a single JSON object with no surrounding text."
	}
	p := object{"model": r.Model, "stream": stream}
	switch kind {
	case "responses":
		p["input"], p["max_output_tokens"], p["store"] = r.Prompt, r.MaxTokens, false
		if system != "" {
			p["instructions"] = system
		}
		if r.JSON {
			p["text"] = object{"format": object{"type": "json_object"}}
		}
		return "/responses", p, nil
	case "ollama":
		p["system"], p["prompt"], p["think"] = system, r.Prompt, false
		p["options"] = object{"temperature": 0, "num_predict": r.MaxTokens}
		if r.JSON {
			p["format"] = "json"
		}
		if len(r.Schema) > 0 {
			p["format"] = r.Schema
		}
		return "/api/generate", p, nil
	case "anthropic":
		if system != "" {
			p["system"] = system
		}
		p["messages"] = []object{{"role": "user", "content": r.Prompt}}
		p["max_tokens"] = r.MaxTokens
		return "/messages", p, nil
	case "gemini":
		generation := object{"maxOutputTokens": r.MaxTokens}
		if r.JSON {
			generation["responseMimeType"] = "application/json"
		}
		p = object{
			"contents":         []object{{"role": "user", "parts": []object{{"text": r.Prompt}}}},
			"generationConfig": generation,
		}
		if system != "" {
			p["systemInstruction"] = object{"parts": []object{{"text": system}}}
		}
		suffix := ":generateContent"
		if stream {
			suffix = ":streamGenerateContent?alt=sse"
		}
		return "/models/" + r.Model + suffix, p, nil
	default:
		if r.ZeroTemperature {
			p["temperature"] = 0
		}
		messages := []object{}
		if system != "" {
			messages = append(messages, object{"role": "system", "content": system})
		}
		p["messages"] = append(messages, object{"role": "user", "content": r.Prompt})
		if kind == "openai" || kind == "azure" {
			p["max_completion_tokens"] = r.MaxTokens
		} else {
			p["max_tokens"] = r.MaxTokens
		}
		if kind == "openai" {
			p["store"] = false
		}
		if kind == "openrouter" {
			p["provider"] = object{"allow_fallbacks": false, "data_collection": "deny", "require_parameters": true}
		}
		if r.JSON {
			p["response_format"] = object{"type": "json_object"}
		}
		if stream && (kind == "openai" || kind == "azure" || kind == "openrouter" || kind == "deepseek") {
			p["stream_options"] = object{"include_usage": true}
		}
		return "/chat/completions", p, nil
	}
}

type tokenUsage struct {
	Prompt     *int `json:"prompt_tokens"`
	Completion *int `json:"completion_tokens"`
	Input      *int `json:"input_tokens"`
	Output     *int `json:"output_tokens"`
	CacheWrite *int `json:"cache_creation_input_tokens"`
	CacheRead  *int `json:"cache_read_input_tokens"`
}

type block struct {
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	Thought          bool            `json:"thought"`
	Function         json.RawMessage `json:"functionCall"`
	FunctionResponse json.RawMessage `json:"functionResponse"`
	Executable       json.RawMessage `json:"executableCode"`
	Execution        json.RawMessage `json:"codeExecutionResult"`
	Inline           json.RawMessage `json:"inlineData"`
	File             json.RawMessage `json:"fileData"`
}

type chatMessage struct {
	Content  chatText        `json:"content"`
	Role     string          `json:"role"`
	Calls    json.RawMessage `json:"tool_calls"`
	Function json.RawMessage `json:"function_call"`
	Refusal  string          `json:"refusal"`
}

type completion struct {
	Error json.RawMessage `json:"error"`
	Model string          `json:"model"`
	Usage tokenUsage      `json:"usage"`
	// Ollama
	Response string `json:"response"`
	Done     bool   `json:"done"`
	Reason   string `json:"done_reason"`
	Prompt   *int   `json:"prompt_eval_count"`
	Eval     *int   `json:"eval_count"`
	// Chat Completions
	Choices []struct {
		Index   int         `json:"index"`
		Message chatMessage `json:"message"`
		Delta   chatMessage `json:"delta"`
		Finish  string      `json:"finish_reason"`
	} `json:"choices"`
	// Anthropic Messages
	Type    string  `json:"type"`
	Role    string  `json:"role"`
	Index   *int    `json:"index"`
	Content []block `json:"content"`
	Stop    string  `json:"stop_reason"`
	Message struct {
		Usage tokenUsage `json:"usage"`
		Role  string     `json:"role"`
	} `json:"message"`
	Start block `json:"content_block"`
	Delta struct {
		Type string `json:"type"`
		Stop string `json:"stop_reason"`
		Text string `json:"text"`
	} `json:"delta"`
	// Gemini GenerateContent
	Candidates []struct {
		Index   int `json:"index"`
		Content struct {
			Parts []block `json:"parts"`
			Role  string  `json:"role"`
		} `json:"content"`
		Safety []struct {
			Blocked bool `json:"blocked"`
		} `json:"safetyRatings"`
		Finish string `json:"finishReason"`
	} `json:"candidates"`
	Feedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Metadata struct {
		Prompt     *int `json:"promptTokenCount"`
		Completion *int `json:"candidatesTokenCount"`
		Thoughts   int  `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

type output struct {
	text          strings.Builder
	limit         int
	emit          func(string) error
	input, output *int
	stop          string
	sequence      *int64
	message       messageState
}

// Stream counters are cumulative. Never accept a decreasing total or
// forward a delta whose accompanying usage already violates the limit.
func (o *output) usage(input, output *int) error {
	if input != nil {
		if *input < 0 || *input > 1<<24 || (o.input != nil && *input < *o.input) {
			return ErrResponse
		}
		o.input = input
	}
	if output != nil {
		if *output < 0 || *output > o.limit || (o.output != nil && *output < *o.output) {
			return ErrResponse
		}
		o.output = output
	}
	return nil
}

func exists(data json.RawMessage) bool {
	return len(data) > 0 && string(data) != "null" && string(data) != "[]"
}

func (o *output) consume(kind, model string, reply completion) error {
	if exists(reply.Error) {
		return ErrResponse
	}
	stream := o.emit != nil
	var part, finish string
	switch kind {
	case "ollama":
		if reply.Model != model || (reply.Done && reply.Reason != "stop") || (!reply.Done && reply.Reason != "") {
			return ErrResponse
		}
		part, finish = reply.Response, reply.Reason
		if err := o.usage(reply.Prompt, reply.Eval); err != nil {
			return err
		}
	case "anthropic":
		return o.consumeMessage(reply)
	case "gemini":
		return o.consumeGemini(reply)
	default:
		if err := o.usage(reply.Usage.Prompt, reply.Usage.Completion); err != nil {
			return err
		}
		if len(reply.Choices) == 0 && stream && reply.Usage.Prompt != nil {
			return nil
		}
		if len(reply.Choices) != 1 {
			return ErrResponse
		}
		choice := reply.Choices[0]
		msg := choice.Message
		if stream {
			msg = choice.Delta
		}
		if choice.Index != 0 || msg.Role != "" && msg.Role != "assistant" || exists(msg.Calls) || exists(msg.Function) || msg.Refusal != "" {
			return ErrResponse
		}
		part, finish = string(msg.Content), choice.Finish
		if finish != "" && finish != "stop" {
			return ErrResponse
		}
	}
	return o.append(part, finish)
}

func (o *output) append(part, finish string) error {
	if o.text.Len()+len(part) > maxOutput || (o.stop != "" && (part != "" || finish != "")) {
		return ErrResponse
	}
	if finish != "" {
		o.stop = finish
	}
	if part != "" {
		o.text.WriteString(part)
		if o.emit != nil {
			return o.emit(part)
		}
	}
	return nil
}

func (c *Client) Generate(ctx context.Context, req Request) (Result, error) {
	return c.generate(ctx, req, nil, nil)
}

// Stream emits provisional text. Only a successful return confirms full
// delivery and validation. Never treat a fragment as a verified finding.
func (c *Client) Stream(ctx context.Context, req Request, emit func(string) error) (Result, error) {
	if emit == nil {
		return Result{}, ErrRequest
	}
	return c.generate(ctx, req, emit, nil)
}

func (c *Client) generate(ctx context.Context, req Request, emit func(string) error, onDispatch func()) (Result, error) {
	if c == nil || c.http == nil {
		return Result{}, ErrConfig
	}
	started := time.Now()
	kind := c.protocol()
	endpoint, p, err := payload(kind, req, emit != nil)
	if err != nil {
		return Result{}, err
	}
	// A catalog refresh may have changed eligibility since routing. Mark
	// the accounting boundary only after this final local check.
	if !c.permits(req.Model) {
		return Result{}, ErrRequest
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if onDispatch != nil {
		onDispatch()
	}
	body, err := c.do(ctx, endpoint, p, emit != nil)
	if err != nil {
		return Result{}, err
	}
	out := output{limit: req.MaxTokens, emit: emit}
	if emit != nil {
		err = out.stream(ctx, kind, req.Model, body)
	} else if kind == "responses" {
		var answer responseBody
		if err = readJSON(ctx, body, maxResponse, &answer); err == nil {
			err = out.complete(answer)
		}
	} else {
		var answer completion
		if err = readJSON(ctx, body, maxResponse, &answer); err == nil {
			err = out.consume(kind, req.Model, answer)
		}
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, err
	}
	text := strings.TrimSpace(out.text.String())
	if text == "" || out.stop == "" || (req.JSON && (!strings.HasPrefix(text, "{") || !json.Valid([]byte(text)))) {
		return Result{}, ErrResponse
	}
	result := Result{Text: text, FinishReason: out.stop, ElapsedMS: time.Since(started).Milliseconds(), UsageKnown: out.input != nil && out.output != nil && *out.output > 0, Attempts: 1, Cost: router.UnknownCost()}
	if out.input != nil {
		result.InputTokens = *out.input
	}
	if out.output != nil {
		result.OutputTokens = *out.output
	}
	return result, nil
}
