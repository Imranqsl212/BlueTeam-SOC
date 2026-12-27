// Package cloudflare models zone-level rate-limit edits against synthetic
// API documents. It has no transport, credentials, provider endpoint or UI
// registration. Its readbacks only describe the local configuration fixture.
package cloudflare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"

	"bluesoc/internal/servicefixture"
	"bluesoc/internal/serviceid"
)

var (
	ErrScope    = errors.New("unsupported fixture scope or plan")
	ErrConflict = errors.New("ruleset differs from the reviewed policy")
	ErrUnknown  = errors.New("no conclusive configuration readback")
	providerID  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	labHost     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,38}[a-z0-9]\.test$`)
)

// Binding is supplied by the synthetic fixture owner. Enterprise requires a
// separately attested application-security entitlement and rule allowance.
type Binding struct {
	Workspace, Service, Environment string
	Host, ZoneID, RulesetID, RuleID string
	Plan                            string
	EnterpriseSlots                 int
}

// Operation is a relative resource description, never an HTTP client.
type Operation struct {
	Method, Resource string
	Body             []byte
}

type revision struct {
	Ruleset   uint64
	Rule      uint64
	Enabled   bool
	Neighbors string
}

// Review starts only from a preprovisioned, disabled rule.
type Review struct {
	target Binding
	before revision
}

// Receipt is proof of a matching changed fixture document. It does not
// attest to traffic enforcement, approval authority or observed effect.
type Receipt struct {
	target Binding
	after  revision
}

func (b Binding) slots() int {
	if !serviceid.Workspace(b.Workspace) || !serviceid.Valid(b.Service) || !serviceid.Valid(b.Environment) ||
		!labHost.MatchString(b.Host) || !providerID.MatchString(b.ZoneID) ||
		!providerID.MatchString(b.RulesetID) || !providerID.MatchString(b.RuleID) {
		return 0
	}
	switch b.Plan {
	case "pro":
		return 2
	case "business":
		return 5
	case "enterprise":
		if b.EnterpriseSlots > 0 && b.EnterpriseSlots <= 100 {
			return b.EnterpriseSlots
		}
	}
	// A path alone would affect sibling hosts. Never broaden the rule to
	// fit a plan that lacks host matching.
	return 0
}

func (b Binding) Read() (Operation, error) {
	if b.slots() == 0 {
		return Operation{}, ErrScope
	}
	return Operation{Method: "GET", Resource: "/zones/" + b.ZoneID + "/rulesets/phases/http_ratelimit/entrypoint"}, nil
}

func (b Binding) rule(enabled bool) map[string]any {
	return map[string]any{
		"ref":         "blue_soc_lab_login",
		"description": "Blue SOC fixture login",
		"expression":  `(http.host eq "` + b.Host + `" and http.request.uri.path eq "/api/login")`,
		"action":      "block",
		"enabled":     enabled,
		"ratelimit": map[string]any{
			"characteristics": []string{"cf.colo.id", "ip.src"},
			"period":          10, "requests_per_period": 10, "mitigation_timeout": 10,
		},
	}
}

func fingerprint(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type envelope struct {
	Success bool              `json:"success"`
	Errors  []json.RawMessage `json:"errors"`
	Result  struct {
		ID      string           `json:"id"`
		Kind    string           `json:"kind"`
		Phase   string           `json:"phase"`
		Version string           `json:"version"`
		Rules   []map[string]any `json:"rules"`
	} `json:"result"`
}

func (b Binding) inspect(raw []byte) (revision, error) {
	if b.slots() == 0 {
		return revision{}, ErrScope
	}
	var response envelope
	if !servicefixture.DecodeObject(raw, 256<<10, &response) || !response.Success ||
		response.Errors == nil || len(response.Errors) != 0 {
		return revision{}, ErrUnknown
	}
	rs := response.Result
	if rs.ID == "" || rs.Kind == "" || rs.Phase == "" || rs.Version == "" || rs.Rules == nil {
		return revision{}, ErrUnknown
	}
	if rs.ID != b.RulesetID || rs.Kind != "zone" || rs.Phase != "http_ratelimit" {
		return revision{}, ErrConflict
	}
	if len(rs.Rules) > b.slots() {
		return revision{}, ErrScope
	}
	version, err := strconv.ParseUint(rs.Version, 10, 63)
	if err != nil || version == 0 || rs.Version != strconv.FormatUint(version, 10) {
		return revision{}, ErrUnknown
	}
	state := revision{Ruleset: version}
	ids := map[string]bool{}
	limitsStarted := false
	for i, rule := range rs.Rules {
		// Rate-limit definitions must form the tail of the phase. A
		// single-rule edit cannot remedy misplaced unrelated entries.
		if limits, exists := rule["ratelimit"]; exists {
			if _, ok := limits.(map[string]any); !ok {
				return revision{}, ErrUnknown
			}
			limitsStarted = true
		} else if limitsStarted {
			return revision{}, ErrConflict
		}
		id, _ := rule["id"].(string)
		if !providerID.MatchString(id) || ids[id] {
			return revision{}, ErrConflict
		}
		ids[id] = true
		if id != b.RuleID {
			continue
		}
		v, _ := rule["version"].(string)
		state.Rule, err = strconv.ParseUint(v, 10, 63)
		if err != nil || state.Rule == 0 || v != strconv.FormatUint(state.Rule, 10) {
			return revision{}, ErrUnknown
		}
		enabled, ok := rule["enabled"].(bool)
		if !ok {
			return revision{}, ErrUnknown
		}
		state.Enabled = enabled
		delete(rule, "id")
		delete(rule, "version")
		delete(rule, "last_updated")
		// PATCH carries the complete definition. Reject an extra setting
		// instead of accidentally removing an operator's customization.
		if fingerprint(rule) != fingerprint(b.rule(enabled)) {
			return revision{}, ErrConflict
		}
		rs.Rules[i] = nil
	}
	if !ids[b.RuleID] {
		return revision{}, ErrConflict
	}
	// Include the position of our rule and all unrelated fields and order.
	state.Neighbors = fingerprint(rs.Rules)
	return state, nil
}

func (b Binding) Preview(current []byte) (Review, error) {
	s, err := b.inspect(current)
	if err != nil {
		return Review{}, err
	}
	if s.Enabled {
		return Review{}, ErrConflict
	}
	return Review{b, s}, nil
}

// Digest binds the review to one tenant, environment, host and both versions.
// A caller still needs an independent authorization check before a real edit.
func (p Review) Digest() string {
	return fingerprint([]any{p.target, p.before, p.target.rule(true)})
}

func (b Binding) change(expected revision, fresh []byte) (Operation, error) {
	current, err := b.inspect(fresh)
	if err != nil {
		return Operation{}, err
	}
	if current != expected {
		return Operation{}, ErrConflict
	}
	raw, err := json.Marshal(b.rule(!expected.Enabled))
	if err != nil {
		return Operation{}, ErrUnknown
	}
	return Operation{Method: "PATCH", Resource: "/zones/" + b.ZoneID + "/rulesets/" + b.RulesetID + "/rules/" + b.RuleID, Body: raw}, nil
}

func (p Review) Enable(confirmedDigest string, fresh []byte) (Operation, error) {
	if confirmedDigest != p.Digest() {
		return Operation{}, ErrConflict
	}
	return p.target.change(p.before, fresh)
}

// Reconcile always inspects an independent readback, including after a lost
// reply. Another operation, unexpected edits or an unchanged version cannot
// establish that the expected change occurred.
func (b Binding) reconcile(prior revision, fresh []byte) (revision, error) {
	now, err := b.inspect(fresh)
	if err != nil {
		return revision{}, err
	}
	if now.Neighbors != prior.Neighbors {
		return revision{}, ErrConflict
	}
	if now == prior {
		return revision{}, ErrUnknown
	}
	if now.Enabled == prior.Enabled || now.Rule != prior.Rule+1 || now.Ruleset != prior.Ruleset+1 {
		return revision{}, ErrConflict
	}
	return now, nil
}

func (p Review) Reconcile(fresh []byte) (Receipt, error) {
	after, err := p.target.reconcile(p.before, fresh)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{p.target, after}, nil
}

func (r Receipt) Restore(fresh []byte) (Operation, error) {
	return r.target.change(r.after, fresh)
}

func (r Receipt) ConfirmRestore(fresh []byte) error {
	_, err := r.target.reconcile(r.after, fresh)
	return err
}
