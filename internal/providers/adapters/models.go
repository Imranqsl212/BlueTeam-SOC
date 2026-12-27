package adapters

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/providers/catalog"
)

type catalogPage struct {
	Error  json.RawMessage `json:"error"`
	Data   []listedModel   `json:"data"`
	Models []listedModel   `json:"models"`
	Next   string          `json:"nextPageToken"`
	More   bool            `json:"has_more"`
	Last   string          `json:"last_id"`
}

type listedModel struct {
	ID           string   `json:"id"`
	Model        string   `json:"model"`
	Name         string   `json:"name"`
	DisplayName  string   `json:"display_name"`
	Title        string   `json:"displayName"`
	RemoteModel  string   `json:"remote_model"`
	RemoteHost   string   `json:"remote_host"`
	Methods      []string `json:"supportedGenerationMethods"`
	Architecture struct {
		Output []string `json:"output_modalities"`
	} `json:"architecture"`
	Parameters      []string `json:"supported_parameters"`
	ContextLength   int      `json:"context_length"`
	InputTokenLimit int      `json:"inputTokenLimit"`
	MaxInputTokens  int      `json:"max_input_tokens"`
	Pricing         struct {
		Prompt     json.RawMessage `json:"prompt"`
		Completion json.RawMessage `json:"completion"`
	} `json:"pricing"`
}

type Catalog struct {
	Source      string    `json:"source"`
	Order       string    `json:"order"`
	RetrievedAt time.Time `json:"retrieved_at"`
	Total       int       `json:"total"`
	Truncated   bool      `json:"truncated"`
	Models      []Model   `json:"models"`
}

// Catalog publishes a bounded selection after validating every page of
// the requested listing. A failed or partial refresh never replaces it.
func (c *Client) Catalog(ctx context.Context) (Catalog, error) {
	if c == nil || c.http == nil {
		return Catalog{}, ErrConfig
	}
	if err := c.beginRefresh(ctx); err != nil {
		return Catalog{}, err
	}
	defer func() { <-c.refresh }()
	weekly := c.config.Kind == "openrouter"
	rows, err := c.list(ctx, weekly)
	if err != nil {
		return Catalog{}, err
	}
	blocked := textExclusions(rows)
	c.mu.Lock()
	defer c.mu.Unlock()
	order := "provider_order"
	if weekly {
		order = "weekly_tokens_text"
		// OpenRouter's text-only ranking can add negative observations.
		// Only its unfiltered Models listing can withdraw an exclusion.
		for id := range c.unsupportedText {
			blocked[id] = true
			if len(blocked) > maxCatalogRows {
				return Catalog{}, ErrResponse
			}
		}
	}
	// Keep unknown capabilities in ordinary listings. A weekly text
	// ranking requires positive evidence of text support.
	rows = slices.DeleteFunc(rows, func(m Model) bool {
		return blocked[m.ID] || weekly && m.TextOutput != catalog.SupportSupported
	})
	if err := ctx.Err(); err != nil {
		return Catalog{}, err
	}
	v := Catalog{Source: c.config.Kind, Order: order, RetrievedAt: time.Now().UTC(), Total: len(rows), Truncated: len(rows) > catalog.SelectionLimit,
		Models: slices.Clone(rows[:min(len(rows), catalog.SelectionLimit)])}
	c.unsupportedText = blocked
	c.cached = v
	v.Models = slices.Clone(v.Models)
	return v, nil
}

func textExclusions(rows []Model) map[string]bool {
	blocked := make(map[string]bool)
	for _, m := range rows {
		if m.TextOutput == catalog.SupportUnsupported {
			blocked[m.ID] = true
		}
	}
	return blocked
}

func (c *Client) CachedCatalog() (Catalog, bool) {
	if c == nil {
		return Catalog{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.cached
	v.Models = slices.Clone(v.Models)
	return v, !v.RetrievedAt.IsZero()
}

var decimalPrice = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})(\.[0-9]{1,24})?$`)

// Keep decimal string precision. A negative, missing or dynamic price is
// unknown, never a zero-cost authorization for the routing policy.
func catalogPrice(raw json.RawMessage) string {
	s := string(raw)
	if len(raw) != 0 && raw[0] == '"' && json.Unmarshal(raw, &s) != nil {
		return ""
	}
	if !decimalPrice.MatchString(s) {
		return ""
	}
	return s
}

func (m listedModel) metadata(kind, id, name string) (Model, error) {
	v := Model{ID: id, Name: name, TextOutput: catalog.SupportUnknown, JSONOutput: catalog.SupportUnknown}
	switch kind {
	case "openrouter", "openai", "deepseek", "litellm", "custom", "vllm", "lmstudio", "llamacpp":
		v.ContextLength = m.ContextLength
		if len(m.Architecture.Output) > 0 {
			v.TextOutput = catalog.SupportUnsupported
			if slices.Contains(m.Architecture.Output, "text") {
				v.TextOutput = catalog.SupportSupported
			}
		}
		if slices.Contains(m.Parameters, "response_format") || slices.Contains(m.Parameters, "structured_outputs") {
			v.JSONOutput = catalog.SupportSupported
		}
		if kind == "openrouter" {
			v.InputUSDPerToken = catalogPrice(m.Pricing.Prompt)
			v.OutputUSDPerToken = catalogPrice(m.Pricing.Completion)
		}
	case "anthropic":
		v.ContextLength = m.MaxInputTokens
	case "gemini":
		v.ContextLength = m.InputTokenLimit
		// This adapter uses generateContent. Its presence alone does not
		// prove text output, but an explicit list without it rules out use.
		if len(m.Methods) > 0 && !slices.Contains(m.Methods, "generateContent") {
			v.TextOutput = catalog.SupportUnsupported
		}
	}
	if v.ContextLength < 0 {
		return Model{}, ErrResponse
	}
	return v, nil
}

func cloudTag(id string) bool {
	id = strings.ToLower(id)
	name := id[strings.LastIndexByte(id, '/')+1:]
	base, _, _ := strings.Cut(name, ":")
	return strings.HasSuffix(name, ":cloud") || strings.HasSuffix(name, "-cloud") || strings.HasSuffix(name, "@cloud") ||
		strings.HasSuffix(base, "-cloud") || strings.HasSuffix(base, "@cloud")
}

func ollamaAlias(id string) string {
	id = strings.TrimPrefix(strings.ToLower(id), "registry.ollama.ai/")
	return strings.TrimSuffix(strings.TrimPrefix(id, "library/"), ":latest")
}

const (
	maxCatalogRows   = 10000
	maxRemoteAliases = 2 * maxCatalogRows // model and name may be different
)

func (m listedModel) remoteOllama() bool {
	return m.RemoteHost != "" || m.RemoteModel != "" || cloudTag(m.Model) || cloudTag(m.Name)
}

// An incomplete response can withdraw permission, never grant it. Inspect
// explicit remote markers before validating other rows or pagination. Only
// a complete directory can replace these exclusions and the display cache.
func (c *Client) observeOllamaRemotes(rows []listedModel) map[string]bool {
	remote := map[string]bool{}
	for _, m := range rows {
		if !m.remoteOllama() {
			continue
		}
		for _, id := range []string{m.Model, m.Name} {
			if ValidModelID(id) {
				remote[ollamaAlias(id)] = true
			}
		}
		if len(remote) > maxRemoteAliases {
			break
		}
	}
	if len(remote) == 0 {
		return remote
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remoteAliases == nil {
		c.remoteAliases = make(map[string]bool)
	}
	for id := range remote {
		// Keep one overflow entry. Until a complete refresh, block all
		// dispatch instead of evicting a previously denied alias.
		if len(c.remoteAliases) > maxRemoteAliases {
			break
		}
		c.remoteAliases[id] = true
	}
	return remote
}

// ValidModelFor validates the ID at profile load and selection time. Discovery
// and a local-only service configuration are separate checks.
func ValidModelFor(kind, id string) bool {
	return slices.Contains(kinds, kind) && validID(kind, id)
}

// ModelPermitted checks the ID against this client's discovery exclusions
// without doing I/O. It does not establish availability or text support.
func (c *Client) ModelPermitted(id string) bool {
	return c != nil && c.permits(id)
}

func (c *Client) permits(id string) bool {
	if !ValidModelFor(c.config.Kind, id) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.unsupportedText[id] && (c.config.Kind != "ollama" ||
		len(c.remoteAliases) <= maxRemoteAliases && !c.remoteAliases[ollamaAlias(id)])
}

func catalogControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
}

// Avoid letting a slower, older request overwrite a newer discovery or its
// provider-boundary decisions. Waiting for a refresh remains cancellable.
func (c *Client) beginRefresh(ctx context.Context) error {
	select {
	case c.refresh <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Test is metadata-only. It never makes a potentially billable completion.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.Models(ctx)
	return err
}

// Models returns the complete validated directory, preserving provider order.
// It neither infers text capability nor counts a listed ID as inference tested.
func (c *Client) Models(parent context.Context) ([]Model, error) {
	if c == nil || c.http == nil {
		return nil, ErrConfig
	}
	if err := c.beginRefresh(parent); err != nil {
		return nil, err
	}
	defer func() { <-c.refresh }()
	rows, err := c.list(parent, false)
	if err != nil {
		return nil, err
	}
	blocked := textExclusions(rows)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := parent.Err(); err != nil {
		return nil, err
	}
	c.unsupportedText = blocked
	if slices.ContainsFunc(c.cached.Models, func(m Model) bool { return blocked[m.ID] }) {
		c.cached = Catalog{}
	}
	return rows, nil
}

func (c *Client) list(parent context.Context, weekly bool) ([]Model, error) {
	if c == nil || c.http == nil {
		return nil, ErrConfig
	}
	kind := c.config.Kind
	// A Vertex OpenAPI endpoint accepts a publisher model ID. Bedrock
	// discovery on /v1/models is documented for the Mantle API root only.
	if kind == "vertex" || (kind == "bedrock" && strings.HasSuffix(c.config.BaseURL, "/openai/v1")) {
		return nil, ErrDiscovery
	}
	// A syntactically valid ID can still repeat the configured host and
	// path without a scheme. Check normalized fields before caching or
	// constructing a pagination URL, including credentials of any length.
	base, err := url.Parse(c.config.BaseURL)
	if err != nil || base.Host == "" {
		return nil, ErrConfig
	}
	authority := strings.ToLower(base.Host)
	// Match the complete API path with optional surrounding slashes.
	// A shared segment such as /v1 is common in ordinary model IDs.
	apiPath := strings.Trim(base.Path, "/")
	privateValue := func(value string) bool {
		return c.config.APIKey != "" && strings.Contains(value, c.config.APIKey) ||
			apiPath != "" && strings.Trim(value, "/") == apiPath ||
			len(value) >= len(authority) && strings.Contains(strings.ToLower(value), authority)
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	result := []Model{}
	seen := map[string]int{}
	cursors := map[string]bool{}
	var remote map[string]bool
	endpoint := "/models"
	if weekly {
		// OpenRouter documents an unpaginated full response when both
		// limit and offset are omitted. Sorting alone does not filter.
		endpoint += "?output_modalities=text&sort=top-weekly"
	}
	if kind == "ollama" {
		endpoint = "/api/tags"
	}
	remaining := maxCatalog
	for range 20 {
		if remaining == 0 {
			return nil, ErrResponse
		}
		body, err := c.do(ctx, endpoint, nil, false)
		if err != nil {
			return nil, err
		}
		var page catalogPage
		n, err := readJSONSize(ctx, body, remaining, &page)
		if kind == "ollama" {
			remote = c.observeOllamaRemotes(page.Models)
		}
		if err != nil {
			return nil, err
		}
		remaining -= n
		rows := page.Data
		if kind == "ollama" || kind == "gemini" {
			rows = page.Models
		}
		if exists(page.Error) || rows == nil || len(rows) > maxCatalogRows {
			return nil, ErrResponse
		}
		for _, row := range rows {
			id, name := row.ID, row.Name
			switch kind {
			case "ollama":
				id = row.Model
				if id == "" {
					id = row.Name
				}
				if row.remoteOllama() {
					continue
				}
			case "gemini":
				id, name = strings.TrimPrefix(row.Name, "models/"), row.Title
			case "anthropic":
				name = row.DisplayName
			}
			// A weekly directory may also list moving provider aliases, such
			// as ~publisher/family-latest. They are not selectable model IDs.
			// Validate their metadata and exclude them without rewriting the
			// ID to a different (potentially billable) route.
			alias := kind == "openrouter" && len(id) <= 256 && strings.HasPrefix(id, "~") && strings.Count(id, "/") == 1 && ValidModelID(id[1:])
			if (!alias && !validID(kind, id)) || len(name) > 512 || !utf8.ValidString(name) || strings.IndexFunc(name, catalogControl) >= 0 ||
				privateValue(id) || privateValue(name) {
				return nil, ErrResponse
			}
			if name == "" {
				name = id
			}
			entry, err := row.metadata(kind, id, name)
			if err != nil {
				return nil, err
			}
			if privateValue(entry.InputUSDPerToken) || privateValue(entry.OutputUSDPerToken) {
				return nil, ErrResponse
			}
			if alias {
				continue
			}
			if index, duplicate := seen[id]; duplicate {
				// A conflicting duplicate cannot erase an explicit negative.
				if entry.TextOutput == catalog.SupportUnsupported {
					result[index].TextOutput = catalog.SupportUnsupported
				}
				continue
			}
			seen[id] = len(result)
			result = append(result, entry)
			if len(result) > maxCatalogRows {
				return nil, ErrResponse
			}
		}
		var key, cursor string
		switch {
		case kind == "gemini" && page.Next != "":
			key, cursor = "pageToken", page.Next
		case kind == "anthropic" && page.More:
			key, cursor = "after_id", page.Last
		case page.More || page.Next != "":
			return nil, ErrResponse
		default:
			if kind == "ollama" {
				result = slices.DeleteFunc(result, func(m Model) bool { return remote[ollamaAlias(m.ID)] })
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				c.mu.Lock()
				c.remoteAliases = remote
				// A full-directory test can discover a changed boundary even
				// when the caller did not request a display catalog.
				if slices.ContainsFunc(c.cached.Models, func(m Model) bool { return remote[ollamaAlias(m.ID)] }) {
					c.cached = Catalog{}
				}
				c.mu.Unlock()
			}
			return result, nil
		}
		if len(rows) == 0 || cursor == "" || len(cursor) > 2048 || cursors[cursor] || privateValue(cursor) || strings.IndexFunc(cursor, catalogControl) >= 0 {
			return nil, ErrResponse
		}
		cursors[cursor] = true
		endpoint = "/models?" + key + "=" + url.QueryEscape(cursor)
	}
	return nil, ErrResponse
}

func validID(kind, id string) bool {
	if !ValidModelID(id) {
		return false
	}
	switch kind {
	case "gemini":
		return !strings.ContainsAny(id, "/:")
	case "ollama":
		return !cloudTag(id)
	}
	return true
}
