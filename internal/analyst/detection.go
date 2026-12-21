package analyst

import (
	"fmt"
	"regexp"
	"strings"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
)

// Quote only bounded, simple file names. Never interpolate arbitrary log
// fields, user text or generated model output into a candidate rule.
var filename = regexp.MustCompile(`^[\p{L}\p{N}._ -]{1,128}$`)

func suffix(path string) string {
	i := strings.LastIndexAny(path, "/\\")
	if i < 0 || !filename.MatchString(path[i+1:]) {
		return ""
	}
	return path[i:]
}

func (s *snapshot) draft(c model.Case, focus chain) *Draft {
	if len(c.Alerts) == 0 {
		return nil
	}
	e := s.byID[focus.alert]
	parent, _ := e.Attrs["ParentImage"].(string)
	proc, pp := suffix(image(e)), suffix(parent)
	name, _ := e.Attrs["name"].(string)
	var predicates, basis string
	switch {
	case focus.parent != "" && proc != "" && pp != "" && strings.EqualFold(parent, image(s.byID[focus.parent])):
		predicates = fmt.Sprintf("        Image|endswith: '%s'\n        ParentImage|endswith: '%s'", proc, pp)
		basis = "image_and_parent"
	case e.Product == "bluesoc-endpoint" && filename.MatchString(name):
		// Endpoint records have a short name, not a full path. This is a
		// reproducible baseline for a regression, not an executable identity.
		predicates = fmt.Sprintf("        name: '%s'", name)
		basis = "process_name"
	default:
		return nil
	}
	candidate := fmt.Sprintf("title: Review observed process starts\nid: %q\nstatus: experimental\nlogsource:\n    product: %q\n    category: process_creation\ndetection:\n    selected:\n%s\n    condition: selected\n", c.Alerts[0].RuleID, e.Product, predicates)
	rule, err := detect.Parse(candidate)
	if err != nil || !rule.Eval(e).Match {
		return nil
	}
	d := &Draft{Basis: basis, YAML: candidate, Matches: []string{}, Added: []string{}, Removed: []string{}}
	for _, e := range s.events {
		if rule.Eval(e).Match {
			d.Matches = append(d.Matches, e.ID)
			if !s.alerts[e.ID] {
				d.Added = append(d.Added, e.ID)
			}
		} else if s.alerts[e.ID] {
			d.Removed = append(d.Removed, e.ID)
		}
	}
	return d
}
