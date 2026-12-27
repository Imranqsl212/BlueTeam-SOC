package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
)

func parseProfile(t *testing.T, args ...string) profiles {
	t.Helper()
	var p profiles
	f := flag.NewFlagSet("profile-test", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	p.flags(f)
	if err := f.Parse(args); err != nil {
		t.Fatal(err)
	}
	return p
}

func profilePolicy(t *testing.T, space string) *access.Policy {
	t.Helper()
	file := filepath.Join(t.TempDir(), "policy.json")
	input := fmt.Sprintf(`[{"id":"test-admin","role":"admin","token_sha256":"%s","workspaces":[%q]}]`, strings.Repeat("a", 64), space)
	if err := os.WriteFile(file, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestProfilesValidate(t *testing.T) {
	explicit := profilePolicy(t, app.Demo)
	wildcard := profilePolicy(t, "*")
	lite := parseProfile(t)
	if lite != (profiles{profile: "lite", user: "bluesoc", database: "bluesoc", port: 15437}) {
		t.Fatal("unexpected startup defaults")
	}
	socket := t.TempDir()
	team := parseProfile(t, "-profile", "team", "-pg-socket", socket)
	for _, tc := range []struct {
		name, cmd string
		p         profiles
		policy    *access.Policy
		valid     bool
	}{
		{"default local", "serve", lite, nil, true},
		{"local wildcard", "serve", lite, wildcard, true},
		{"local explicit", "serve", lite, explicit, true},
		{"local with socket", "serve", parseProfile(t, "-pg-socket", socket), explicit, false},
		{"unknown profile", "serve", parseProfile(t, "-profile", "other"), nil, false},
		{"missing access", "serve", team, nil, false},
		{"empty policy", "serve", team, &access.Policy{}, false},
		{"missing socket", "serve", parseProfile(t, "-profile", "team"), explicit, false},
		{"non serve team", "search", team, explicit, false},
		{"team wildcard", "serve", team, wildcard, false},
		{"team explicit", "serve", team, explicit, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.p.validate(tc.cmd, tc.policy); (err == nil) != tc.valid {
				t.Fatalf("expected valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

const localTag = "qwen2.5-coder:1.5b"
const localEndpoint = "http://127.0.0.1:18434"

func TestProfilesModelFlags(t *testing.T) {
	policy := profilePolicy(t, app.Demo)
	socket := t.TempDir()
	for mask := 0; mask < 8; mask++ {
		args := []string{}
		for bit, pair := range [][]string{{"-ollama", localEndpoint}, {"-model", localTag}, {"-model-workspace", app.Demo}} {
			if mask&(1<<bit) != 0 {
				args = append(args, pair...)
			}
		}
		lite := parseProfile(t, args...)
		team := parseProfile(t, append(args, "-profile", "team", "-pg-socket", socket)...)
		for _, p := range []profiles{lite, team} {
			selector := p
			selector.serviceSelector = true
			if (selector.validate("serve", policy) == nil) != (mask == 7) || selector.validate("search", policy) == nil {
				t.Errorf("wrong service selector validation for %s, mask=%03b", p.profile, mask)
			}
			if ok := p.validate("serve", policy) == nil; ok != (mask == 0 || mask == 7) {
				t.Errorf("%s accepted incomplete model flags or rejected complete set, mask=%03b", p.profile, mask)
			}
		}
		if ok := lite.validate("search", nil) == nil; ok != (mask == 0) {
			t.Errorf("wrong non-serve validation for mask=%03b", mask)
		}
	}
}

func TestProfilesConnectRejectsLocalSettings(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "private")
	public := filepath.Join(dir, "public")
	regular := filepath.Join(dir, "regular")
	alias := filepath.Join(dir, "link")
	newline := filepath.Join(dir, "bad\nname")
	for _, path := range []string{socket, public, newline} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(public, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regular, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(socket, alias); err != nil {
		t.Fatal(err)
	}
	policy := profilePolicy(t, app.Demo)
	_, s := db(t, filepath.Join(dir, "test.db"))
	// Even if a validation path regresses, startup cannot use a live context
	// to contact PostgreSQL. Expect the local diagnostic, never a DB failure.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name, directory string
		flags           []string
	}{
		{"absent", filepath.Join(dir, "absent"), nil},
		{"shared", public, nil},
		{"file", regular, nil},
		{"symlink", alias, nil},
		{"newline", newline, nil},
		{"empty database", socket, []string{"-pg-database", ""}},
		{"database with spaces", socket, []string{"-pg-database", "two words"}},
		{"invalid user", socket, []string{"-pg-user", "0user"}},
		{"long user", socket, []string{"-pg-user", strings.Repeat("x", 64)}},
		{"negative port", socket, []string{"-pg-port", "-1"}},
		{"zero port", socket, []string{"-pg-port", "0"}},
		{"out of range", socket, []string{"-pg-port", "65536"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parseProfile(t, append([]string{"-profile", "team", "-pg-socket", tc.directory}, tc.flags...)...)
			if err := p.validate("serve", policy); err != nil {
				t.Fatal(err)
			}
			want := "invalid Team PostgreSQL options"
			if tc.directory != socket && tc.directory != newline {
				want = "Team needs a private PostgreSQL socket directory owned by this account"
			}
			pool, err := p.connect(ctx, s, policy)
			if pool != nil {
				pool.Close()
				t.Fatal("unexpected PostgreSQL pool")
			}
			if err == nil || err.Error() != want {
				t.Fatalf("expected local rejection %q, got %v", want, err)
			}
		})
	}
}

func TestProfilesConnectInferenceOffline(t *testing.T) {
	api, s := db(t, filepath.Join(t.TempDir(), "lite.db"))
	modelName := func(t *testing.T) string {
		t.Helper()
		var state struct {
			Name string `json:"local_model"`
		}
		c := api
		c.t = t
		c.call("GET", "state", nil, &state, 200)
		return state.Name
	}
	lite := parseProfile(t)
	if pool, err := lite.connect(t.Context(), s, nil); pool != nil || err != nil || modelName(t) != "" {
		t.Fatal("Lite should start without PostgreSQL or a model")
	}
	for _, tc := range []struct{ name, endpoint, model, workspace, want string }{
		{"remote origin", "http://example.invalid:18434", localTag, app.Demo, "local model endpoint"},
		{"hostname", "http://localhost:18434", localTag, app.Demo, "local model endpoint"},
		{"path", localEndpoint + "/api", localTag, app.Demo, "local model endpoint"},
		{"unknown model", localEndpoint, "other", app.Demo, "only " + localTag},
		{"missing workspace", localEndpoint, localTag, "unavailable", "choose one existing workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parseProfile(t, "-ollama", tc.endpoint, "-model", tc.model, "-model-workspace", tc.workspace)
			if err := p.validate("serve", nil); err != nil {
				t.Fatal(err)
			}
			pool, err := p.connect(t.Context(), s, nil)
			if pool != nil || err == nil || !strings.HasPrefix(err.Error(), tc.want) || modelName(t) != "" {
				t.Fatal("invalid configuration must fail locally and leave inference disabled")
			}
		})
	}
	// A successful configuration merely registers the client. No generation
	// request or running model service is required to read the profile.
	lite.endpoint, lite.model, lite.workspace = localEndpoint, localTag, app.Demo
	if pool, err := lite.connect(t.Context(), s, nil); pool != nil || err != nil || modelName(t) != localTag {
		t.Fatal("valid offline profile setup failed")
	}
}
