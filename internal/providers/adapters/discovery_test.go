package adapters

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/providers/catalog"
	"bluesoc/internal/providers/router"
)

func TestProviderSpecificModelIDs(t *testing.T) {
	for _, sample := range []struct {
		kind, id string
		ok       bool
	}{
		{"ollama", "registry.ollama.ai/library/delta:latest", true},
		{"ollama", "delta:4b-cloud", false},
		{"ollama", "registry.ollama.ai/library/delta-cloud:latest", false},
		{"ollama", "lab/delta@Cloud:stable", false},
		{"ollama", "lab/delta:CLOUD", false},
		{"gemini", "models/delta", false},
		{"gemini", "delta:streamGenerateContent", false},
		{"gemini", "delta-2.1", true},
		{"openrouter", "lab/delta:free", true},
		{"custom", "team/delta:latest", true},
		{"unknown", "delta", false},
	} {
		if ValidModelFor(sample.kind, sample.id) != sample.ok {
			t.Errorf("bad model classification for %s, %s", sample.kind, sample.id)
		}
	}
}

func TestDiscoveredOllamaAliasCannotCrossLocalBoundary(t *testing.T) {
	var mode, dispatch atomic.Int32
	c := fixture(t, "ollama", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/tags" {
			dispatch.Add(1)
			t.Error("a forbidden alias received a request")
			return
		}
		switch mode.Load() {
		case 0:
			io.WriteString(w, `{"models":[{"name":"cove-7:latest"},{"name":"lab/safe"}]}`)
		case 1:
			// Conflicting rows must not make the same remote alias local.
			io.WriteString(w, `{"models":[{"model":"cove-7"},{"model":"library/cove-7:latest","name":"other","remote_host":"remote.invalid"},{"model":"alias","name":"alternate:cloud"},{"name":"lab/safe"}]}`)
		default:
			io.WriteString(w, `{"models":[],"error":{"message":"synthetic error"}}`)
		}
	})
	ctx := t.Context()
	initial, err := c.Catalog(ctx)
	if err != nil || len(initial.Models) != 2 {
		t.Fatal("initial directory", err)
	}
	mode.Store(1)
	models, err := c.Models(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "lab/safe" {
		t.Fatal("remote alias remained visible", err)
	}
	if _, ok := c.CachedCatalog(); ok {
		t.Fatal("stale alias remained in the visible catalog")
	}
	if current, err := c.Catalog(ctx); err != nil || current.Total != 1 {
		t.Fatal("could not refresh local selection")
	}
	mode.Store(2)
	if _, err := c.Catalog(ctx); !errors.Is(err, ErrResponse) {
		t.Fatal("accepted a provider error")
	}
	if v, ok := c.CachedCatalog(); !ok || v.Total != 1 || v.Models[0].ID != "lab/safe" {
		t.Fatal("failed refresh replaced directory")
	}
	req := sample()
	for _, id := range []string{"cove-7", "COVE-7:latest", "registry.ollama.ai/library/cove-7:latest", "alias", "other"} {
		req.Model = id
		if _, err := c.Generate(ctx, req); !errors.Is(err, ErrRequest) {
			t.Errorf("allowed alias %s", id)
		}
		if _, err := c.Stream(ctx, req, func(string) error { return nil }); !errors.Is(err, ErrRequest) {
			t.Errorf("allowed streaming alias %s", id)
		}
	}
	p := Pool{Targets: []Target{route("fixture", c)}, Requirements: router.Requirements{RequestID: "synthetic", DataClass: router.DataRestricted}}
	if _, err := p.Preview(ctx, sample()); !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Fatal("preview allowed cloud alias", err)
	}
	if dispatch.Load() != 0 {
		t.Fatal("unexpected generation")
	}
}

func TestCatalogDetailsAndReflections(t *testing.T) {
	for _, tc := range []struct {
		kind, body   string
		context      int
		text, format catalog.Support
	}{
		{"anthropic", `{"data":[{"id":"harbor","display_name":"Harbor","max_input_tokens":8100}]}`, 8100, catalog.SupportUnknown, catalog.SupportUnknown},
		{"gemini", `{"models":[{"name":"models/harbor","displayName":"Harbor","inputTokenLimit":9200}]}`, 9200, catalog.SupportUnknown, catalog.SupportUnknown},
		{"openrouter", `{"data":[{"id":"harbor","name":"Harbor","architecture":{"output_modalities":["text"]},"pricing":{"prompt":0.00000019,"completion":-1},"context_length":2500}]}`, 2500, catalog.SupportSupported, catalog.SupportUnknown},
		{"custom", `{"data":[{"id":"harbor","name":"Harbor","context_length":6000,"supported_parameters":["response_format"]}]}`, 6000, catalog.SupportUnknown, catalog.SupportSupported},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			c := fixture(t, tc.kind, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected generation")
				}
				io.WriteString(w, tc.body)
			})
			v, err := c.Catalog(t.Context())
			if err != nil || len(v.Models) != 1 {
				t.Fatal("metadata", err)
			}
			m := v.Models[0]
			if m.ID != "harbor" || m.Name != "Harbor" || m.ContextLength != tc.context || m.TextOutput != tc.text || m.JSONOutput != tc.format {
				t.Fatal("wrong model properties", m)
			}
			if tc.kind == "openrouter" && (m.InputUSDPerToken != "0.00000019" || m.OutputUSDPerToken != "") {
				t.Fatal("incorrect pricing")
			}
		})
	}
	for _, body := range []string{
		`{"data":[{"id":"harbor","display_name":"reflected synthetic-credential"}]}`,
		`{"data":[{"id":"synthetic-credential"}]}`,
		`{"data":[{"id":"harbor","max_input_tokens":-1}]}`,
		`{"data":[{"id":"harbor"}],"has_more":true,"last_id":"synthetic-credential"}`,
		`{"data":[{"id":"harbor"}],"has_more":true,"last_id":"bad\ncursor"}`,
	} {
		var requests atomic.Int32
		c := fixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			io.WriteString(w, body)
		})
		if _, err := c.Catalog(t.Context()); !errors.Is(err, ErrResponse) || requests.Load() != 1 {
			t.Fatal("invalid catalog entered refresh or pagination", err)
		}
		if _, ok := c.CachedCatalog(); ok {
			t.Fatal("invalid directory published")
		}
	}
}

func TestBoundedCatalogAcrossPages(t *testing.T) {
	c := fixture(t, "gemini", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat(" ", maxCatalog/2))
		if r.URL.RawQuery == "" {
			io.WriteString(w, `{"models":[{"name":"models/first"}],"nextPageToken":"next"}`)
		} else {
			io.WriteString(w, `{"models":[{"name":"models/last"}]}`)
		}
	})
	if _, err := c.Catalog(t.Context()); !errors.Is(err, ErrResponse) {
		t.Fatal("accepted cumulative oversized pages", err)
	}
	if _, ok := c.CachedCatalog(); ok {
		t.Fatal("partial result published")
	}
}

func TestQueuedCatalogCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	c := fixture(t, "deepseek", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		io.WriteString(w, `{"data":[{"id":"harbor"}]}`)
	})
	finished := make(chan error, 1)
	go func() {
		_, err := c.Catalog(t.Context())
		finished <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Models(ctx)
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("queued request was not cancelled: %v", err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if got, ok := c.CachedCatalog(); !ok || got.Total != 1 {
		t.Fatal("successful refresh was lost")
	}
}
