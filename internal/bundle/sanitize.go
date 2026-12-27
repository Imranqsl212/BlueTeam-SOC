package bundle

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"go.yaml.in/yaml/v3"
)

var (
	exerciseID = regexp.MustCompile(`^e[0-9]{2,6}$`)
	executable = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._ -]{0,62}\.exe$`)
	uuid       = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

// Names are local to the incident. Each namespace has a separate mapping,
// assigned on first use in the frozen input. No identity map is serialized.
type aliases map[string]map[string]string

func (a aliases) name(kind, original string) string {
	if original == "" {
		return ""
	}
	if a[kind] == nil {
		a[kind] = map[string]string{}
	}
	if a[kind][original] == "" {
		a[kind][original] = fmt.Sprintf("%s-%05d", kind, len(a[kind])+1)
	}
	return a[kind][original]
}

func product(s string) string {
	switch strings.ToLower(s) {
	case "windows", "linux", "macos":
		return strings.ToLower(s)
	}
	return "other"
}

// Replay compares IDs bytewise within a timestamp. Keep exercise IDs as
// anchors. "anon-" sorts before every anchor, and '-' sorts before a digit,
// so e01-00003 falls between e01 and e010. Fixed-width ranks are unique
// across the snapshot. Applying the mapping again gives the same IDs.
func eventAliases(events []model.Event, version int) (map[string]string, error) {
	ordered := slices.Clone(events)
	if version == currentVersion {
		slices.SortFunc(ordered, func(a, b model.Event) int {
			if a.TS != b.TS {
				return strings.Compare(a.TS, b.TS)
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	ids := make(map[string]string, len(events))
	var anchor string
	for i, e := range ordered {
		if e.ID == "" || ids[e.ID] != "" {
			return nil, errors.New("expected unique event IDs")
		}
		if i == 0 || e.TS != ordered[i-1].TS {
			anchor = "anon"
		}
		switch {
		case exerciseID.MatchString(e.ID):
			ids[e.ID] = e.ID
			anchor = e.ID
		case version == 1:
			ids[e.ID] = fmt.Sprintf("event-%05d", i+1)
		default:
			ids[e.ID] = fmt.Sprintf("%s-%05d", anchor, i+1)
		}
	}
	return ids, nil
}

func (a aliases) sanitize(e model.Event, id string) row {
	r := row{TS: e.TS, ID: id, Product: product(e.Product), Attrs: map[string]string{}}
	r.Proc = a.name("process", e.Proc)
	if e.Kind != "process_exit" {
		r.Parent = a.name("process", e.Parent)
	}
	switch e.Kind {
	case "process_start":
		r.Kind = e.Kind
		for _, k := range []string{"Image", "ParentImage"} {
			s, _ := e.Attrs[k].(string)
			if i := strings.LastIndexAny(s, `\/`); i >= 0 {
				s = s[i:]
			}
			if executable.MatchString(strings.TrimPrefix(s, `\`)) {
				r.Attrs[k] = s
			}
		}
	case "process_exit":
		// Only the process instance and timestamp end a lifetime. Never
		// forward a PID, parent reference, exit message or other attributes.
		r.Kind = e.Kind
	case "dns_query":
		r.Kind = e.Kind
		if domain, _ := e.Attrs["domain"].(string); domain != "" {
			r.Attrs["domain"] = a.name("domain", domain) + ".invalid"
		}
	case "file_create":
		r.Kind = e.Kind
		if path, _ := e.Attrs["path"].(string); path != "" {
			r.Attrs["path"] = a.name("file", path)
		}
	case "login":
		r.Kind = e.Kind
		if result, _ := e.Attrs["result"].(string); result == "success" || result == "failure" {
			r.Attrs["result"] = result
		}
	case "network_connection", "network_alert", "cloud_management", "security_event",
		"service_change", "process_observed", "file_integrity_observation", "file_integrity_change", "file_integrity_error":
		r.Kind = e.Kind
	}
	return r
}

// Rebuild executable rule semantics only. Comments, author, free-form titles,
// descriptions and unreviewable predicates never leave the workspace.
func (a aliases) sanitizeRule(text string, candidate bool) (*detect.Rule, string, error) {
	rule, err := detect.Parse(text)
	if err != nil {
		return nil, "", errors.New("invalid or unsupported Sigma rule")
	}
	// Portable rules intentionally have a smaller grammar than the local engine.
	// Rebuilding a wider predicate as equality may happen to preserve today's
	// match set while changing the rule for every future case.
	if rule.EventKind() == "http_request" {
		return a.portableHTTPRule(rule, candidate)
	}
	if rule.EventKind() != "process_start" {
		return nil, "", errors.New("portable rules require category process_creation")
	}
	if len(rule.Techniques) != 0 {
		return nil, "", errors.New("portable rules do not carry ATT&CK tags")
	}
	// Parse rejected explicit YAML tags, aliases and unrecognized structures.
	var meta struct{ Logsource struct{ Product string } }
	if err := yaml.Unmarshal([]byte(text), &meta); err != nil || product(meta.Logsource.Product) == "other" {
		return nil, "", errors.New("unsupported portable product")
	}
	src := product(meta.Logsource.Product)
	trace := rule.Eval(model.Event{Kind: "process_start", Product: src})
	if len(trace.Predicates) == 0 {
		return nil, "", errors.New("unable to recover rule predicates")
	}
	id := rule.ID
	if !uuid.MatchString(id) {
		id = "portable-rule"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "title: Portable process rule\nid: %s\nlogsource:\n    product: %s\n    category: process_creation\ndetection:\n    selection:\n", id, src)
	for _, p := range trace.Predicates {
		if p.MatchedIndex != nil || (p.Op != "equals" && p.Op != "endswith") {
			return nil, "", errors.New("portable rules support only scalar equality or endswith")
		}
		if (p.Field != "Image" && p.Field != "ParentImage") || !executable.MatchString(strings.TrimPrefix(p.Expected, `\`)) {
			return nil, "", errors.New("portable rules require reviewed Image or ParentImage .exe basenames")
		}
		key := p.Field
		if p.Op == "endswith" {
			key += "|endswith"
		}
		fmt.Fprintf(&out, "        %s: '%s'\n", key, p.Expected)
	}
	out.WriteString("    condition: selection\n")
	return rule, out.String(), nil
}
