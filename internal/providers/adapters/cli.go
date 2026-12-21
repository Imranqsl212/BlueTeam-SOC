package adapters

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	CLIModel      = "qwen2.5-coder:1.5b"
	CLIOrigin     = "http://127.0.0.1:18434"
	CLIExecutable = "/opt/homebrew/Cellar/ollama/0.35.0/libexec/ollama"
	cliTimeout    = 30 * time.Second
)

// CLI is a non-interactive, JSON-only Ollama client. It requires the
// cloud-disabled local launcher. It never installs or starts a server.
type CLI struct {
	service *Client
	command func(context.Context) (*exec.Cmd, error)
}

// NewCLI requires the operator's SHA-256 pin for the supported executable.
// No paths, arguments, hostnames, environment or credentials are accepted.
func NewCLI(expectedSHA256 string) (*CLI, error) {
	if err := verifyCLI(expectedSHA256); err != nil {
		return nil, err
	}
	client, err := New(Config{Kind: "ollama", BaseURL: CLIOrigin})
	if err != nil {
		return nil, err
	}
	return &CLI{service: client, command: func(ctx context.Context) (*exec.Cmd, error) {
		if err := verifyCLI(expectedSHA256); err != nil {
			return nil, err
		}
		return exec.CommandContext(ctx, CLIExecutable, "run", CLIModel, "--format=json", "--nowordwrap", "--think=false"), nil
	}}, nil
}

// Check both the local inventory and show metadata before spawning.
func (c *CLI) installed(ctx context.Context) error {
	models, err := c.service.Models(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(models, func(m Model) bool { return m.ID == CLIModel }) {
		return ErrUnavailable
	}
	body, err := c.service.do(ctx, "/api/show", object{"model": CLIModel}, false)
	if err != nil {
		return err
	}
	var info struct {
		RemoteModel  string   `json:"remote_model"`
		RemoteHost   string   `json:"remote_host"`
		Capabilities []string `json:"capabilities"`
	}
	if err := readJSON(ctx, body, maxCatalog, &info); err != nil {
		return err
	}
	if info.RemoteModel != "" || info.RemoteHost != "" || !slices.Contains(info.Capabilities, "completion") {
		return ErrUnavailable
	}
	return nil
}

type cliOutput struct{ buf bytes.Buffer }

func (o *cliOutput) Write(data []byte) (int, error) {
	if o.buf.Len()+len(data) > maxOutput+2 {
		return 0, ErrResponse
	}
	return o.buf.Write(data)
}

func (c *CLI) validate(req Request) error {
	if c == nil || c.command == nil || c.service == nil {
		return ErrConfig
	}
	if req.Model != CLIModel || !req.JSON || req.MaxTokens > 96 || !c.service.permits(req.Model) {
		return ErrRequest
	}
	_, _, err := payload("ollama", req, false)
	return err
}

func (c *CLI) Generate(parent context.Context, req Request) (Result, error) {
	if err := c.validate(req); err != nil {
		return Result{}, err
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, cliTimeout)
	defer cancel()
	if err := c.installed(ctx); err != nil {
		return Result{}, err
	}
	home, err := os.MkdirTemp("", "bluesoc-ollama-")
	if err != nil {
		return Result{}, ErrUnavailable
	}
	defer os.RemoveAll(home)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return Result{}, ErrUnavailable
	}
	defer listener.Close()
	gate := &cliGate{host: listener.Addr().String(), request: req, service: c.service,
		input: rand.Text() + "\n" + req.System + "\n" + req.Prompt, result: make(chan Result, 1)}
	server := &http.Server{
		Handler: gate, ErrorLog: log.New(io.Discard, "", 0), MaxHeaderBytes: 8192,
		ReadTimeout: 3 * time.Second, WriteTimeout: cliTimeout, IdleTimeout: 3 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go server.Serve(listener)
	defer server.Close()
	cmd, err := c.command(ctx)
	if err != nil {
		return Result{}, err
	}
	var output cliOutput
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "TERM=dumb", "OLLAMA_NO_CLOUD=1", "OLLAMA_HOST=http://" + gate.host}
	cmd.Stdin, cmd.Stdout = strings.NewReader(gate.input), &output
	// Nil stderr goes directly to the null device. Never include the
	// environment, arguments, stdout or stderr in an error or log.
	cmd.WaitDelay = 500 * time.Millisecond
	err = cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil || gate.denied.Load() {
		return Result{}, ErrUnavailable
	}
	select {
	case result := <-gate.result:
		if strings.TrimSpace(output.buf.String()) != result.Text {
			return Result{}, ErrResponse
		}
		result.ElapsedMS = time.Since(start).Milliseconds()
		return result, nil
	default:
		return Result{}, ErrResponse
	}
}

// ollama run can request a pull automatically after a missing model. Never
// aim it at the model server. This ephemeral loopback endpoint answers only
// readiness, sanitized metadata and one nonce-bound, exact stdin completion.
// Even if a model disappears after preflight, no CLI-supplied HTTP request,
// URL, headers, tools or options are forwarded to the actual service.
type cliGate struct {
	host, input string
	service     *Client
	request     Request
	used        atomic.Bool
	denied      atomic.Bool
	result      chan Result
}

func (g *cliGate) reject(w http.ResponseWriter) {
	g.denied.Store(true)
	w.WriteHeader(http.StatusForbidden)
}

func (g *cliGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != g.host || r.URL.IsAbs() || r.Header.Get("Origin") != "" || g.denied.Load() {
		g.reject(w)
		return
	}
	if r.RequestURI == "/" && (r.Method == http.MethodHead || r.Method == http.MethodGet) {
		w.WriteHeader(http.StatusOK)
		return
	}
	var v struct {
		Model, Prompt string
		Messages      []struct{ Role, Content string }
	}
	if r.Method != http.MethodPost || readJSON(r.Context(), r.Body, maxPrompt*6+4096, &v) != nil || v.Model != CLIModel {
		g.reject(w)
		return
	}
	switch r.RequestURI {
	case "/api/show":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(object{"capabilities": []string{"completion"}})
		return
	case "/api/chat":
		if len(v.Messages) != 1 || v.Messages[0].Role != "user" || v.Messages[0].Content != g.input {
			g.reject(w)
			return
		}
	case "/api/generate":
		if v.Prompt != g.input {
			g.reject(w)
			return
		}
	default:
		g.reject(w)
		return
	}
	if !g.used.CompareAndSwap(false, true) {
		g.reject(w)
		return
	}
	result, err := g.service.Generate(r.Context(), g.request)
	if err != nil || !result.UsageKnown {
		g.reject(w)
		return
	}
	frame := object{"model": CLIModel, "done": true, "done_reason": result.FinishReason,
		"eval_count": result.OutputTokens, "prompt_eval_count": result.InputTokens}
	if r.RequestURI == "/api/chat" {
		frame["message"] = object{"role": "assistant", "content": result.Text}
	} else {
		frame["response"] = result.Text
	}
	g.result <- result
	w.Header().Set("Content-Type", "application/x-ndjson")
	json.NewEncoder(w).Encode(frame)
}
