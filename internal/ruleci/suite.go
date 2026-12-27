package ruleci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"go.yaml.in/yaml/v3"
)

const (
	suiteLimit = 32
	rowLimit   = 10_000
	maxFile    = 4 << 20
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errFile     = errors.New("select a readable, bounded, regular suite, case or rule file")
	errSchema   = errors.New("expected a single blue-soc-rules/1 document with reviewed disclosure, coverage, row count, SHA-256, rules and positive examples")
)

// Suite documents contain the selected input directly. No paths, templates or
// executable steps from a suite are followed.
type suite struct {
	name, coverage, hash, events, broken string
	rows                                 int
	settings                             ingest.Settings
	input                                ruleimpact.Input
}

func list(path string) ([]string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errFile
	}
	if info.Mode().IsRegular() {
		return []string{path}, nil
	}
	if !info.IsDir() {
		return nil, errFile
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, errFile
	}
	defer dir.Close()
	entries, err := dir.ReadDir(257)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > 256 {
		return nil, errors.New("use a suite directory containing at most 256 entries")
	}
	var files []string
	for _, entry := range entries {
		switch filepath.Ext(entry.Name()) {
		case ".yaml", ".yml":
			files = append(files, filepath.Join(path, entry.Name()))
		}
	}
	if len(files) == 0 || len(files) > suiteLimit {
		return nil, errors.New("select one to 32 YAML suites")
	}
	slices.Sort(files)
	return files, nil
}

func readFile(path string, max int64) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > max {
		return nil, errFile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errFile
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, errFile
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) != before.Size() || !utf8.Valid(b) {
		return nil, errFile
	}
	return b, nil
}

func plain(n *yaml.Node, kind yaml.Kind, tag string) bool {
	return n.Kind == kind && n.Tag == tag && n.Anchor == "" && n.Style&yaml.TaggedStyle == 0
}

// Inspect nodes directly. Decoding into Go strings would coerce some scalars,
// and YAML aliases or repeated fields could change the intended expectations.
func parse(data []byte) (suite, error) {
	var s suite
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(data))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(new(yaml.Node)) != io.EOF {
		return s, errSchema
	}
	root := doc.Content[0]
	if !plain(root, yaml.MappingNode, "!!map") || len(root.Content) > 40 {
		return s, errSchema
	}
	var schema, disclosure string
	fields := map[string]*string{
		"schema": &schema, "name": &s.name, "disclosure": &disclosure, "coverage": &s.coverage,
		"workspace": &s.settings.Workspace, "source": &s.settings.Source,
		"host": &s.settings.Host, "product": &s.settings.Product, "user": &s.settings.User,
		"from": &s.input.From, "to": &s.input.To, "events_sha256": &s.hash, "events": &s.events,
		"base": &s.input.Base, "candidate": &s.input.Candidate, "broken": &s.broken,
	}
	seen := map[string]bool{}
	for i := 0; i < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if !plain(k, yaml.ScalarNode, "!!str") || seen[k.Value] {
			return s, errSchema
		}
		seen[k.Value] = true
		switch k.Value {
		case "rows":
			if !plain(v, yaml.ScalarNode, "!!int") {
				return s, errSchema
			}
			n, err := strconv.Atoi(v.Value)
			if err != nil || n < 1 || n > rowLimit || strconv.Itoa(n) != v.Value {
				return s, errors.New("declare one to 10000 rows for each suite")
			}
			s.rows = n
		case "positive", "negative":
			if !plain(v, yaml.SequenceNode, "!!seq") || len(v.Content) > rowLimit {
				return s, errSchema
			}
			ids := &s.input.Positive
			if k.Value == "negative" {
				ids = &s.input.Negative
			}
			for _, id := range v.Content {
				if !plain(id, yaml.ScalarNode, "!!str") {
					return s, errSchema
				}
				*ids = append(*ids, id.Value)
			}
		default:
			field, ok := fields[k.Value]
			if !ok || !plain(v, yaml.ScalarNode, "!!str") || strings.TrimSpace(v.Value) == "" {
				return s, errSchema
			}
			*field = v.Value
		}
	}
	s.input.Workspace = s.settings.Workspace
	s.input.Source = s.settings.Source
	if schema != "blue-soc-rules/1" || !namePattern.MatchString(s.name) || disclosure != "reviewed" ||
		s.coverage != "complete" && s.coverage != "partial" || !hashPattern.MatchString(s.hash) ||
		s.rows == 0 || s.events == "" || len(s.input.Positive) == 0 || s.input.Workspace == "" || s.input.Source == "" ||
		s.input.Base == "" || s.input.Candidate == "" || s.input.From == "" || s.input.To == "" {
		return s, errSchema
	}
	return s, nil
}

func (s suite) run(ctx context.Context, variant, override string) (ruleimpact.Report, error) {
	in := s.input
	if variant == "broken" {
		if s.broken == "" {
			return ruleimpact.Report{}, errors.New("suite has no broken variant")
		}
		in.Candidate = s.broken
	}
	if override != "" {
		in.Candidate = override
	}
	if s.coverage != "complete" {
		in.Limitations = append(in.Limitations, "partial_history")
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(s.events))) != s.hash {
		return ruleimpact.Report{}, errors.New("event checksum mismatch, review the selected input")
	}
	// Use a fixed ingest clock so the saved event digest is stable on rerun.
	summary, err := ingest.Read(strings.NewReader(s.events), s.settings, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if len(in.Events) >= rowLimit {
			return "", errors.New("too many events")
		}
		in.Events = append(in.Events, e)
		return "accepted", nil
	})
	if err != nil || summary.Invalid != 0 {
		return ruleimpact.Report{}, errors.New("invalid JSONL input or row limit exceeded")
	}
	if summary.Accepted != s.rows {
		in.Limitations = append(in.Limitations, "row_count_mismatch")
	}
	report, err := ruleimpact.Compare(ctx, in)
	if err != nil {
		return ruleimpact.Report{}, safeComparisonError(err)
	}
	return report, nil
}
