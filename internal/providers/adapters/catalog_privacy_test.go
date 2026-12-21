package adapters

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCatalogFieldPrivacy(t *testing.T) {
	const authority = "127.0.0.1:18766"
	const root = "http://" + authority + "/sample/v1/"
	const key = "toy_47"
	// Syntactic validation is independent of the configured destination.
	for _, id := range []string{root + "model", "bad\r\nid", "bad\x00id", "bad\u202eid"} {
		if ValidModelFor("custom", id) {
			t.Fatal("invalid model ID accepted")
		}
	}
	if !ValidModelFor("custom", authority+"/sample/v1") || !ValidModelFor("custom", "team/model:3") {
		t.Fatal("expected ordinary model ID syntax")
	}

	// The transport below serves both replies in memory. No socket, DNS
	// lookup, external request, API credential or live model is used.
	const initial = `{"data":[{"id":"demo","name":"Café","display_name":"Café"}],"models":[{"model":"demo","name":"models/demo","displayName":"Café"}]}`
	for _, tc := range []struct{ name, kind, body string }{
		{"address in model ID", "custom", `{"data":[{"id":"` + authority + `/sample/v1"}]}`},
		{"configured path only", "custom", `{"data":[{"id":"sample/v1"}]}`},
		{"URL in display name", "custom", `{"data":[{"id":"demo","name":"source ` + root + `models"}]}`},
		{"escaped URL", "anthropic", `{"data":[{"id":"demo","display_name":"http:\/\/127.0.0.1:18766\/sample\/v1"}]}`},
		{"short credential in ID", "custom", `{"data":[{"id":"demo-` + key + `-latest"}]}`},
		{"short credential in title", "gemini", `{"models":[{"name":"models/demo","displayName":"model ` + key + `"}]}`},
		{"short credential in model", "ollama", `{"models":[{"name":"demo","model":"other-` + key + `"}]}`},
		{"control in ID", "custom", `{"data":[{"id":"demo\u0000model"}]}`},
		{"line break in display name", "anthropic", `{"data":[{"id":"demo","display_name":"one\r\ntwo"}]}`},
		{"bidi override", "gemini", `{"models":[{"name":"models/demo","displayName":"demo\u202emodel"}]}`},
		{"line separator", "custom", `{"data":[{"id":"demo","name":"one\u2028two"}]}`},
		{"address in cursor", "anthropic", `{"data":[{"id":"demo"}],"has_more":true,"last_id":"` + root + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(Config{Kind: tc.kind, BaseURL: root, APIKey: key})
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			c.http.Transport = cliFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				body := tc.body
				if calls == 1 {
					body = initial
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			first, err := c.Catalog(t.Context())
			if err != nil || len(first.Models) != 1 || first.Models[0].ID != "demo" {
				t.Fatal("expected a successful initial directory")
			}
			before, err := json.Marshal(first)
			if err != nil || bytes.Contains(before, []byte(authority)) || bytes.Contains(before, []byte(key)) {
				t.Fatal("initial public catalog was not clean")
			}
			if v, err := c.Catalog(t.Context()); err != ErrResponse || len(v.Models) != 0 || calls != 2 {
				t.Fatal("expected a generic error without partial results or pagination")
			}
			if v, err := c.Models(t.Context()); err != ErrResponse || len(v) != 0 || calls != 3 {
				t.Fatal("full-directory refresh exposed a rejected field")
			}
			cached, ok := c.CachedCatalog()
			after, err := json.Marshal(cached)
			if !ok || err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed refresh changed the serialized catalog")
			}
		})
	}
}
