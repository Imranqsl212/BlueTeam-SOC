package detect

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	maxBytes      = 16 << 10
	maxPredicates = 16
	maxListItems  = 32
)

var (
	ErrUnsupportedCategory  = errors.New("unsupported logsource.category")
	ErrUnsupportedModifier  = errors.New("unsupported modifier")
	ErrUnsupportedCondition = errors.New("unsupported detection")
	ErrUnsupportedTag       = errors.New("unsupported technique tag")
	ErrInvalidValue         = errors.New("invalid predicate value")
	identifier              = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	selectionID             = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	techniqueTag            = regexp.MustCompile(`(?i)^attack\.(t[0-9]{4}(?:\.[0-9]{3})?)$`)
)

// Only map categories with an explicit normalized event kind. Attributes
// remain source-specific. No category implies a second product or a field alias.
func eventKind(category string) string {
	switch category {
	case "process_creation":
		return "process_start"
	case "process_termination":
		return "process_exit"
	case "authentication":
		return "login"
	case "file_event":
		return "file_create"
	case "process_observed", "network_connection", "network_alert", "dns_query", "login",
		"file_create", "file_integrity_observation", "file_integrity_change", "file_integrity_error",
		"service_change", "security_event", "cloud_management", "http_request":
		return category
	default:
		return ""
	}
}

// Parse inspects YAML nodes directly. Never expand aliases, coerce scalars,
// evaluate expressions, or accept unrecognized rule semantics.
func Parse(text string) (*Rule, error) {
	if len(text) > maxBytes || !utf8.ValidString(text) {
		return nil, fmt.Errorf("provide a UTF-8 rule of at most %d bytes", maxBytes)
	}
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("provide one YAML rule: %w", err)
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return nil, fmt.Errorf("expected exactly one YAML document, remove trailing content")
	}

	root, err := mapping(doc.Content[0], "rule", "title", "id", "status", "description", "author", "level", "tags", "logsource", "detection")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"id", "title", "status", "description", "author", "level"} {
		if root[key] == nil && key != "id" && key != "title" {
			continue
		}
		if !nonemptyString(root[key]) {
			return nil, fmt.Errorf("%s must be a non-empty string", key)
		}
	}
	if !identifier.MatchString(root["id"].Value) || utf8.RuneCountInString(root["title"].Value) > 256 {
		return nil, fmt.Errorf("use a simple rule ID up to 128 characters and a title up to 256 characters")
	}

	logsource, err := mapping(root["logsource"], "logsource", "product", "category")
	if err != nil {
		return nil, err
	}
	if !nonemptyString(logsource["product"]) || !identifier.MatchString(logsource["product"].Value) {
		return nil, fmt.Errorf("logsource.product must be a literal product name")
	}
	category := logsource["category"]
	if !nonemptyString(category) || !identifier.MatchString(category.Value) {
		return nil, fmt.Errorf("%w, provide a literal category name", ErrUnsupportedCategory)
	}
	kind := eventKind(category.Value)
	if kind == "" {
		return nil, fmt.Errorf("line %d: %w %q, use a mapped event category", category.Line, ErrUnsupportedCategory, category.Value)
	}

	detection, err := mapping(root["detection"], "detection")
	if err != nil {
		return nil, err
	}
	condition := detection["condition"]
	if !nonemptyString(condition) || !selectionID.MatchString(condition.Value) ||
		len(detection) != 2 || condition.Value == "condition" || detection[condition.Value] == nil ||
		slices.Contains([]string{"and", "or", "not", "of", "them", "all"}, strings.ToLower(condition.Value)) {
		return nil, fmt.Errorf("%w: provide one named selection and set condition to its name", ErrUnsupportedCondition)
	}
	selection := detection[condition.Value]
	if _, err := mapping(selection, "selection"); err != nil {
		return nil, err
	}
	if len(selection.Content) == 0 {
		return nil, fmt.Errorf("empty selection: add a field predicate")
	}

	r := &Rule{
		ID: root["id"].Value, Title: root["title"].Value,
		Digest:  fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
		product: logsource["product"].Value, kind: kind, selection: condition.Value,
	}
	r.Techniques, err = parseTechniques(root["tags"])
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(selection.Content); i += 2 {
		key, value := selection.Content[i], selection.Content[i+1]
		field, op, modified := strings.Cut(key.Value, "|")
		if !identifier.MatchString(field) {
			return nil, fmt.Errorf("line %d: use a literal attribute name", key.Line)
		}
		if !modified {
			op = "equals"
		} else if op != "endswith" && op != "contains" && op != "startswith" {
			return nil, fmt.Errorf("line %d: %w %q, use a plain field, |endswith, |startswith or |contains", key.Line, ErrUnsupportedModifier, op)
		}
		c, err := parseCriterion(field, op, value)
		if err != nil {
			return nil, err
		}
		r.predicates = append(r.predicates, c)
	}
	return r, nil
}

func validList(n *yaml.Node) bool {
	return n.Kind == yaml.SequenceNode && n.Tag == "!!seq" && n.Style&yaml.TaggedStyle == 0 &&
		n.Anchor == "" && len(n.Content) >= 1 && len(n.Content) <= maxListItems
}

func parseTechniques(node *yaml.Node) ([]string, error) {
	ids := []string{}
	if node == nil {
		return ids, nil
	}
	if !validList(node) {
		return nil, fmt.Errorf("line %d: %w, provide a list of 1–%d ATT&CK tags", node.Line, ErrUnsupportedTag, maxListItems)
	}
	for _, n := range node.Content {
		if !nonemptyString(n) || !identifier.MatchString(n.Value) || !techniqueTag.MatchString(n.Value) {
			return nil, fmt.Errorf("line %d: %w, expected attack.tXXXX or attack.tXXXX.XXX", n.Line, ErrUnsupportedTag)
		}
		id := strings.ToUpper(n.Value[len("attack."):])
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func parseCriterion(field, op string, value *yaml.Node) (criterion, error) {
	c := criterion{Predicate: Predicate{Field: field, Op: op}, list: value.Kind == yaml.SequenceNode}
	nodes := []*yaml.Node{value}
	if c.list {
		if !validList(value) {
			return criterion{}, fmt.Errorf("line %d: %w, provide a list of 1–%d strings", value.Line, ErrInvalidValue, maxListItems)
		}
		nodes = value.Content
	}
	values := make([]string, len(nodes))
	c.options = make([]literal, len(nodes))
	for i, n := range nodes {
		if !nonemptyString(n) || len(n.Value) > 1024 {
			return criterion{}, fmt.Errorf("line %d: %w, provide a non-empty string of up to 1024 bytes", n.Line, ErrInvalidValue)
		}
		if strings.ContainsAny(n.Value, "*?") {
			return criterion{}, fmt.Errorf("line %d: %w, wildcards are unsupported", n.Line, ErrInvalidValue)
		}
		values[i] = strings.ReplaceAll(n.Value, `\\`, `\`)
		c.options[i].text = values[i]
		// Quote the complete literal before compilation. RE2 simple folding
		// matches EqualFold even when the equivalent runes differ in width.
		if op == "contains" || op == "startswith" {
			prefix := "(?i)"
			if op == "startswith" {
				prefix += "^"
			}
			search, err := regexp.Compile(prefix + regexp.QuoteMeta(values[i]))
			if err != nil {
				return criterion{}, fmt.Errorf("line %d: %w, could not compile literal search", n.Line, ErrInvalidValue)
			}
			c.options[i].search = search
		}
	}
	c.Expected = values[0]
	if c.list {
		encoded, _ := json.Marshal(values) // []string is always encodable.
		c.Expected = string(encoded)
	}
	return c, nil
}

func nonemptyString(n *yaml.Node) bool {
	return n != nil && n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Style&yaml.TaggedStyle == 0 && n.Anchor == "" && strings.TrimSpace(n.Value) != ""
}

// A mapping may appear only at one of the explicit schema levels above.
func mapping(n *yaml.Node, name string, allowed ...string) (map[string]*yaml.Node, error) {
	if n == nil || n.Kind != yaml.MappingNode || n.Tag != "!!map" || n.Style&yaml.TaggedStyle != 0 || n.Anchor != "" {
		return nil, fmt.Errorf("%s must be a YAML map without aliases, anchors or tags", name)
	}
	if len(n.Content) > maxPredicates*2 {
		return nil, fmt.Errorf("%s exceeds the %d-entry limit", name, maxPredicates)
	}
	fields := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if !nonemptyString(key) || len(key.Value) > 140 {
			return nil, fmt.Errorf("line %d: use a plain string key of at most 140 bytes", key.Line)
		}
		if fields[key.Value] != nil {
			return nil, fmt.Errorf("line %d: duplicate %s key %q", key.Line, name, key.Value)
		}
		if len(allowed) > 0 && !slices.Contains(allowed, key.Value) {
			return nil, fmt.Errorf("line %d: unsupported %s key %q", key.Line, name, key.Value)
		}
		fields[key.Value] = n.Content[i+1]
	}
	return fields, nil
}
