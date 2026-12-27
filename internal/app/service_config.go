package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"bluesoc/internal/access"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/team"
)

// Only a local operator can authorize a path or target. The UI can select
// an advertised binding but can neither inspect nor change these addresses.
type serviceConfig struct {
	Workspaces []string          `json:"workspaces"`
	Inputs     []fileBinding     `json:"inputs"`
	Lab        *serviceLab       `json:"lab,omitempty"`
	Receivers  []serviceReceiver `json:"receivers,omitempty"`
}

type fileBinding struct {
	Workspace         string               `json:"workspace"`
	Service           string               `json:"service"`
	Environment       string               `json:"environment"`
	Source            string               `json:"source"`
	Format            string               `json:"format"`
	Resource          string               `json:"resource"`
	Path              string               `json:"path,omitempty"`
	LocalCheck        *localCheckConfig    `json:"local_check,omitempty"`
	Fleet             *serviceFleetBinding `json:"fleet,omitempty"`
	ExpectedProcesses []string             `json:"expected_processes,omitempty"`
}

type serviceLab struct {
	Workspace  string   `json:"workspace"`
	ShopPort   int      `json:"shop_port"`
	SecondPort int      `json:"second_port"`
	Socket     string   `json:"socket"`
	Seconds    int      `json:"duration_seconds,omitempty"`
	Proposers  []string `json:"proposers,omitempty"`
	Approvers  []string `json:"approvers,omitempty"`
}

// The local receiver translates a minimal notification to the destination.
// No arbitrary webhook URL, recipient credential or command crosses the API.
type serviceReceiver = servicenotify.Target

var (
	resourceID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	errServiceConfig = errors.New("provide a private service configuration with unique workspace, source and receiver bindings")
)

func servicePort(port int) bool { return port >= 1024 && port <= 65535 }

func validInputFormat(format, mode string) bool {
	switch format {
	case "availability":
		return mode == "live"
	case "cloudflare":
		return mode == "import"
	case "nginx", "app", "linux", "docker", "cloudtrail":
		return mode == "live" || mode == "import"
	}
	return false
}

func (cfg *serviceConfig) validate(allowLab bool) error {
	if len(cfg.Workspaces) == 0 || len(cfg.Workspaces) > 32 || len(cfg.Inputs) > 256 || len(cfg.Receivers) > 64 {
		return errServiceConfig
	}
	spaces := map[string]bool{}
	for _, w := range cfg.Workspaces {
		if !serviceid.Workspace(w) || spaces[w] {
			return errServiceConfig
		}
		spaces[w] = true
	}
	inputs := map[[3]string]bool{}
	paths := map[string]bool{}
	checks := map[[2]string]bool{}
	ports := map[int]bool{}
	for _, b := range cfg.Inputs {
		key := [3]string{b.Workspace, b.Service, b.Source}
		if !spaces[b.Workspace] || inputs[key] || !serviceid.Valid(b.Service) || !serviceid.Valid(b.Environment) ||
			!serviceid.Valid(b.Source) || !resourceID.MatchString(b.Resource) || !validInputFormat(b.Format, "live") || reservedExample(b.Source) {
			return errServiceConfig
		}
		if (b.LocalCheck != nil) != (b.Format == "availability") {
			return errServiceConfig
		}
		if c := b.LocalCheck; c != nil {
			k := [2]string{b.Workspace, b.Service}
			if !servicePort(c.Port) || ports[c.Port] || checks[k] || len(checks) >= 16 || b.Path != "" || b.Fleet != nil {
				return errServiceConfig
			}
			ports[c.Port], checks[k] = true, true
		} else if b.Fleet != nil {
			if !b.validFleet() {
				return errServiceConfig
			}
		} else {
			if !filepath.IsAbs(b.Path) || filepath.Clean(b.Path) != b.Path || strings.ContainsAny(b.Path, "\x00\r\n") ||
				filepath.Ext(b.Path) != ".jsonl" || privatefs.RestrictedSource("", b.Path) || paths[b.Path] {
				return errServiceConfig
			}
			paths[b.Path] = true
		}
		if len(b.ExpectedProcesses) > 64 || len(b.ExpectedProcesses) > 0 && b.Format != "linux" {
			return errServiceConfig
		}
		for _, p := range b.ExpectedProcesses {
			if !resourceID.MatchString(p) {
				return errServiceConfig
			}
		}
		inputs[key] = true
	}
	targets := map[[3]string]bool{}
	for _, r := range cfg.Receivers {
		key := [3]string{r.Workspace, r.Service, r.ID}
		if !spaces[r.Workspace] || targets[key] || !serviceid.Valid(r.Service) || !serviceid.Valid(r.ID) ||
			!servicePort(r.Port) || ports[r.Port] || r.Channel != "webhook" {
			return errServiceConfig
		}
		targets[key] = true
	}
	l := cfg.Lab
	if l == nil {
		if allowLab {
			return errServiceConfig
		}
		return nil
	}
	if !allowLab || !spaces[l.Workspace] || !servicePort(l.ShopPort) || !servicePort(l.SecondPort) ||
		l.ShopPort == l.SecondPort || ports[l.ShopPort] || ports[l.SecondPort] || !filepath.IsAbs(l.Socket) || filepath.Clean(l.Socket) != l.Socket ||
		filepath.Base(l.Socket) != "control.sock" || l.Seconds < 0 || l.Seconds > 600 {
		return errors.New("gateway requires the explicit private lab option and matching local fixture settings")
	}
	if l.Seconds == 0 {
		l.Seconds = 600
	}
	actors := map[string]bool{}
	for _, list := range [][]string{l.Proposers, l.Approvers} {
		if len(list) > 64 {
			return errServiceConfig
		}
		for _, name := range list {
			if !resourceID.MatchString(name) || name == "local" || actors[name] {
				return errServiceConfig
			}
			actors[name] = true
		}
	}
	return nil
}

// The ordinary decoder accepts both repeated object members and aliases
// such as Port for port. A private binding must have one unambiguous target.
// Field names use lowercase ASCII letters and underscores. Only the two
// exact digest keys include digits.
func unambiguousServiceKeys(d *json.Decoder, depth int) bool {
	if depth > 12 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if token == json.Delim('{') {
			t, err := d.Token()
			k, ok := t.(string)
			if err != nil || !ok || seen[k] || k == "" || (k != "path_sha256" && k != "expected_sha256" && strings.IndexFunc(k, func(c rune) bool {
				return c != '_' && (c < 'a' || c > 'z')
			}) >= 0) {
				return false
			}
			seen[k] = true
		}
		if !unambiguousServiceKeys(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

// ConfigureServices runs before accepting requests and before PostgreSQL
// grant seeding. A configured path stays idle until registration in the UI.
func (s *Store) ConfigureServices(ctx context.Context, path, profile string, allowLab bool, policy *access.Policy) error {
	var cfg serviceConfig
	if path != "" {
		buf, err := privatefs.ReadFile(path, 256<<10)
		if err != nil {
			return errServiceConfig
		}
		if !utf8.Valid(buf) || !unambiguousServiceKeys(json.NewDecoder(bytes.NewReader(buf)), 0) {
			return errServiceConfig
		}
		d := json.NewDecoder(bytes.NewReader(buf))
		d.DisallowUnknownFields()
		if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF {
			return errServiceConfig
		}
		if err = cfg.validate(allowLab); err != nil {
			return err
		}
	} else if allowLab {
		return errServiceConfig
	}
	admins := map[string]bool{}
	if profile == "team" {
		if err := cfg.validFleetPolicy(policy); err != nil {
			return err
		}
		if err := policy.EachGrant(func(_, role, w string) {
			if role == "admin" {
				admins[w] = true
			}
		}); err != nil {
			return err
		}
	}
	configured := map[string]bool{}
	for _, w := range cfg.Workspaces {
		if profile == "team" && !admins[w] {
			return team.ErrDenied
		}
		configured[w] = true
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := checkServiceMode(ctx, tx, profile, configured); err != nil {
			return err
		}
		for _, w := range cfg.Workspaces {
			if err := ensureServiceSpace(tx, w, profile, false); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.services = cfg
		s.serviceAuth = policy
	}
	return err
}

func (cfg serviceConfig) binding(w, sid, iid string) (fileBinding, bool) {
	for _, b := range cfg.Inputs {
		if b.Workspace == w && b.Service == sid && b.Source == iid {
			return b, true
		}
	}
	return fileBinding{}, false
}

func (cfg serviceConfig) inLab(w string) bool {
	return cfg.Lab != nil && cfg.Lab.Workspace == w
}

func (cfg serviceConfig) labService(w string, item serviceDefinition) bool {
	return cfg.inLab(w) && item.Environment == "production" && (item.ID == "shop" || item.ID == "second") &&
		item.Domain == item.ID+".test" && slices.Contains(item.Routes, "/api/login") && slices.Contains(item.Routes, "/api/orders")
}

type serviceCapabilities struct {
	Manage  bool `json:"manage"`
	Propose bool `json:"propose"`
	Approve bool `json:"approve"`
	Notify  bool `json:"notify"`
	Lab     bool `json:"lab"`
}

func serviceActor(ctx context.Context) (string, string) {
	if actor, ok := access.From(ctx); ok {
		return actor.ID, actor.Role
	}
	return "local", "local"
}

func (s *Store) serviceCapabilities(ctx context.Context, w string) serviceCapabilities {
	name, role := serviceActor(ctx)
	local := role == "local" && s.teamDB == nil
	admin := local || role == "admin"
	c := serviceCapabilities{Manage: admin, Notify: admin, Lab: s.services.inLab(w)}
	if c.Lab {
		lab := s.services.Lab
		c.Propose = local || role == "analyst" && slices.Contains(lab.Proposers, name)
		c.Approve = local || role == "approver" && slices.Contains(lab.Approvers, name)
	}
	return c
}
