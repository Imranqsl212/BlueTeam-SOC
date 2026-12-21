// Package adapters implements bounded, text-only model clients. Callers own
// authorization, origin approval, route privacy and budget reservations. A
// loopback gateway alone is never proof that inference stays on this host.
package adapters

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"bluesoc/internal/providers/catalog"
	"bluesoc/internal/providers/router"
)

const (
	maxPrompt   = 32 << 10
	maxCatalog  = 8 << 20
	maxResponse = 1 << 20
	maxOutput   = 64 << 10
)

var (
	ErrConfig      = errors.New("invalid provider configuration or unauthorized destination")
	ErrRequest     = errors.New("invalid model, prompt or output limit")
	ErrUnavailable = errors.New("provider unavailable, check its address and health")
	ErrCredentials = errors.New("provider rejected authorization, check credential and model access")
	ErrRateLimit   = errors.New("provider rate limit reached, try again later")
	ErrRejected    = errors.New("provider rejected the request, check model and protocol support")
	ErrResponse    = errors.New("provider returned an invalid, partial or oversized response")
	ErrDiscovery   = errors.New("catalog unavailable for this endpoint, specify a deployment or model ID")
)

// APIKey is resolved by the application, never accepted from an imported
// profile, passed in a URL or serialized with configuration.
type Config struct {
	Kind        string `json:"kind"`
	BaseURL     string `json:"base_url"`
	APIKey      string `json:"-"`
	AllowRemote bool   `json:"allow_remote"`
	Responses   bool   `json:"responses,omitempty"`
}

func (c Config) String() string   { return "provider configuration (redacted)" }
func (c Config) GoString() string { return c.String() }

type Request struct {
	Model     string
	System    string
	Prompt    string
	MaxTokens int
	JSON      bool
	// ZeroTemperature requests greedy decoding from a compatible Chat
	// Completions deployment. Never assume a model supports this setting.
	ZeroTemperature bool
	// Ollama can constrain generation to a locally supplied JSON Schema.
	Schema json.RawMessage
}

type Model struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	TextOutput        catalog.Support `json:"text_output"`
	JSONOutput        catalog.Support `json:"json_output"`
	ContextLength     int             `json:"context_length,omitempty"`
	InputUSDPerToken  string          `json:"input_usd_per_token,omitempty"`
	OutputUSDPerToken string          `json:"output_usd_per_token,omitempty"`
}

type Result struct {
	// Raw output is untrusted. Persist only verified application findings.
	Text         string             `json:"-"`
	InputTokens  int                `json:"input_tokens"`
	OutputTokens int                `json:"output_tokens"`
	UsageKnown   bool               `json:"usage_known"`
	ElapsedMS    int64              `json:"elapsed_ms"`
	FinishReason string             `json:"finish_reason,omitempty"`
	RouteID      string             `json:"route_id,omitempty"`
	Attempts     int                `json:"attempts,omitempty"`
	Cost         router.Cost        `json:"cost"`
	Trace        []router.TraceStep `json:"trace,omitempty"`
}

type Client struct {
	config Config
	http   *http.Client
	mu     sync.Mutex
	cached Catalog
	// Ollama may expose a cloud-backed model under an ordinary local alias.
	// Keep the exclusion independent of the display catalog's size limit.
	remoteAliases map[string]bool
	// Exact model IDs, scoped to this client and independent of the UI cap.
	unsupportedText map[string]bool
	refresh         chan struct{}
}

func (c *Client) String() string   { return "provider client (redacted)" }
func (c *Client) GoString() string { return c.String() }

var kinds = []string{"ollama", "openai", "openrouter", "anthropic", "gemini", "deepseek", "litellm", "custom", "lmstudio", "llamacpp", "vllm", "qwen", "mistral", "xai", "groq", "azure", "bedrock", "vertex"}

func Kinds() []string { return slices.Clone(kinds) }

// Tenant-, region- and deployment-specific URLs have no implicit default.
func DefaultBaseURL(kind string) string {
	return map[string]string{
		"ollama":     "http://127.0.0.1:11434",
		"lmstudio":   "http://127.0.0.1:1234/v1",
		"llamacpp":   "http://127.0.0.1:8080/v1",
		"vllm":       "http://127.0.0.1:8000/v1",
		"litellm":    "http://127.0.0.1:4000/v1",
		"openai":     "https://api.openai.com/v1",
		"openrouter": "https://openrouter.ai/api/v1",
		"anthropic":  "https://api.anthropic.com/v1",
		"gemini":     "https://generativelanguage.googleapis.com/v1beta",
		"deepseek":   "https://api.deepseek.com",
		"mistral":    "https://api.mistral.ai/v1",
		"groq":       "https://api.groq.com/openai/v1",
		"xai":        "https://api.x.ai/v1",
	}[kind]
}

var modelID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.:/@+~-]{0,255}$`)
var basePath = regexp.MustCompile(`^(/[a-zA-Z0-9._~-]+)*$`)
var dnsName = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}$`)

func ValidModelID(s string) bool {
	return modelID.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") && !strings.HasSuffix(s, "/")
}

// New performs no network I/O. Only the explicitly configured API root will
// receive authentication. No redirects, retries or environment proxies.
func New(cfg Config) (*Client, error) {
	if cfg.Responses && !slices.Contains([]string{"openai", "azure", "custom", "xai"}, cfg.Kind) {
		return nil, ErrConfig
	}
	if !slices.Contains(kinds, cfg.Kind) || len(cfg.APIKey) > 8192 || strings.IndexFunc(cfg.APIKey, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return nil, ErrConfig
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL(cfg.Kind)
	}
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || len(cfg.BaseURL) > 1024 || base.Hostname() == "" || base.User != nil || base.Opaque != "" ||
		strings.ContainsAny(cfg.BaseURL, "%?#\\") || !basePath.MatchString(base.Path) ||
		(base.Path != "" && path.Clean(base.Path) != base.Path) || strings.HasSuffix(base.Host, ":") {
		return nil, ErrConfig
	}
	host, port := base.Hostname(), base.Port()
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			return nil, ErrConfig
		}
	}
	local := host == "127.0.0.1" || host == "::1"
	if local {
		if port == "" || (base.Scheme != "http" && base.Scheme != "https") {
			return nil, ErrConfig
		}
	} else {
		if !cfg.AllowRemote || base.Scheme != "https" || !dnsName.MatchString(host) || len(host) > 253 {
			return nil, ErrConfig
		}
		if port == "" {
			port = "443"
		}
	}
	target := net.JoinHostPort(host, port)
	dialer := net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != target {
				return nil, ErrConfig
			}
			if local {
				return dialer.DialContext(ctx, network, addr)
			}
			// Resolve only at connect time and dial the already checked IP.
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, ErrUnavailable
			}
			for _, ip := range ips {
				if !publicAddress(ip.Unmap()) {
					return nil, ErrConfig
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
	}
	return &Client{config: cfg, refresh: make(chan struct{}, 1), http: &http.Client{
		Transport: transport, Timeout: 45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) protocol() string {
	if c.config.Responses || c.config.Kind == "xai" {
		return "responses"
	}
	return c.config.Kind
}

func publicAddress(addr netip.Addr) bool {
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, subnet := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16",
	} {
		if netip.MustParsePrefix(subnet).Contains(addr) {
			return false
		}
	}
	return addr.Is4() || netip.MustParsePrefix("2000::/3").Contains(addr)
}

func (c *Client) do(ctx context.Context, endpoint string, payload any, stream bool) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, ErrRequest
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.config.BaseURL+endpoint, body)
	if err != nil {
		return nil, ErrConfig
	}
	if payload != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Accept", "application/json")
	if stream {
		r.Header.Set("Accept", "text/event-stream")
		if c.config.Kind == "ollama" {
			r.Header.Set("Accept", "application/x-ndjson")
		}
	}
	if c.config.Kind == "anthropic" {
		r.Header.Set("anthropic-version", "2023-06-01")
	}
	if key := c.config.APIKey; key != "" {
		switch c.config.Kind {
		case "anthropic":
			r.Header.Set("x-api-key", key)
		case "gemini":
			r.Header.Set("x-goog-api-key", key)
		case "azure":
			r.Header.Set("api-key", key)
		default:
			r.Header.Set("Authorization", "Bearer "+key)
		}
	}
	response, err := c.http.Do(r)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, ErrConfig):
			return nil, ErrConfig
		case errors.Is(err, context.DeadlineExceeded):
			return nil, context.DeadlineExceeded
		default:
			return nil, ErrUnavailable
		}
	}
	switch response.StatusCode {
	case http.StatusOK:
		if response.Header.Get("Content-Encoding") == "" {
			return response.Body, nil
		}
		err = ErrResponse
	case http.StatusUnauthorized, http.StatusForbidden:
		err = ErrCredentials
	case http.StatusTooManyRequests:
		err = ErrRateLimit
	default:
		err = ErrRejected
		if response.StatusCode >= 500 {
			err = ErrUnavailable
		}
	}
	response.Body.Close()
	return nil, err
}

func readJSON(ctx context.Context, body io.ReadCloser, limit int, out any) error {
	_, err := readJSONSize(ctx, body, limit, out)
	return err
}

func readJSONSize(ctx context.Context, body io.ReadCloser, limit int, out any) (int, error) {
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil || len(data) > limit || !utf8.Valid(data) || json.Unmarshal(data, out) != nil {
		return 0, ErrResponse
	}
	return len(data), nil
}
