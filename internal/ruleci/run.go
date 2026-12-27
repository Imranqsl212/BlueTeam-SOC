// Package ruleci implements the database-free "bluesoc rules test" command.
package ruleci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/bundle"
	"bluesoc/internal/detect"
	"bluesoc/internal/ruleimpact"
)

const usage = `Usage: bluesoc rules test --suite FILE_OR_DIRECTORY [--format text|json] [--variant candidate|broken | --rule FILE]
       bluesoc rules test --bundle FILE --reviewed [--format text|json] [--rule FILE]
Run reviewed offline suites with ` + detect.EngineVersion + " and " + detect.MappingVersion + `.
Use --reviewed only after checking one de-identified portable v2 case.
Exit 0 passed, 1 regression, 2 invalid input, insufficient data or interruption.
Only use reviewed, de-identified IDs and service labels in CI.
`

const schema = "blue-soc-rules-result/1"

// Keep actual and expected literals, event bodies, paths and rule text out
// of CI logs. IDs, field names and service labels must be reviewed inputs.
type explanation struct {
	ID     string      `json:"id"`
	Kind   string      `json:"kind"`
	Reason string      `json:"reason"`
	Before []predicate `json:"before"`
	After  []predicate `json:"after"`
}

type predicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	State string `json:"state"`
}

func describe(conditions []ruleimpact.Condition) []predicate {
	fields := make([]predicate, len(conditions))
	for i, p := range conditions {
		fields[i] = predicate{p.Field, p.Op, p.State}
	}
	return fields
}

type result struct {
	Name string `json:"name"`
	ruleimpact.Report
	Changes  []explanation `json:"changes"`
	positive []string      // Reviewed labels for text output only.
}

type output struct {
	Schema string   `json:"schema"`
	Status string   `json:"status"`
	Suites []result `json:"suites"`
	Error  string   `json:"error,omitempty"`
}

func safeComparisonError(err error) error {
	// Parser errors sometimes include the supplied YAML. Only expose their
	// stable category here. The local editor provides full diagnostics.
	switch {
	case errors.Is(err, detect.ErrUnsupportedCategory):
		return errors.New("unsupported source category, use a mapped Sigma Lite logsource")
	case errors.Is(err, detect.ErrUnsupportedCondition):
		return errors.New("unsupported condition, use one named selection")
	case errors.Is(err, detect.ErrUnsupportedModifier):
		return errors.New("unsupported modifier, use equality, endswith, startswith or contains")
	case errors.Is(err, detect.ErrInvalidValue):
		return errors.New("expected nonblank literal strings without wildcards")
	case errors.Is(err, detect.ErrUnsupportedTag):
		return errors.New("unsupported technique tag")
	default:
		return errors.New("check rule syntax and ID, scope, timestamps, unique events and labels")
	}
}

func evaluate(ctx context.Context, path, variant, rule string, portable bool) (output, error) {
	files := []string{path}
	limit := int64(bundle.MaxBytes)
	if !portable {
		var err error
		files, err = list(path)
		if err != nil {
			return output{}, err
		}
		limit = maxFile
	}
	var override string
	if rule != "" {
		if len(files) != 1 || variant != "candidate" {
			return output{}, errors.New("--rule requires one suite and cannot be combined with the broken variant")
		}
		raw, err := readFile(rule, 16<<10)
		if err != nil {
			return output{}, err
		}
		override = string(raw)
	}
	out := output{Schema: schema, Status: ruleimpact.Pass, Suites: []result{}}
	seen := map[string]bool{}
	remaining := 16 << 20
	resultBudget := 8 << 20
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return output{}, err
		}
		raw, err := readFile(file, min(limit, int64(remaining)))
		if err != nil {
			return output{}, err
		}
		remaining -= len(raw)
		name := "reviewed-case"
		var report ruleimpact.Report
		var positive []string
		if portable {
			report, positive, err = compareBundle(ctx, raw, override)
		} else {
			s, parseErr := parse(raw)
			if parseErr != nil {
				return output{}, fmt.Errorf("suite %d: %w", i+1, parseErr)
			}
			name = s.name
			if seen[name] {
				return output{}, errors.New("suite names must be unique")
			}
			seen[name] = true
			positive = s.input.Positive
			report, err = s.run(ctx, variant, override)
		}
		if err != nil {
			return output{}, fmt.Errorf("suite %d: %w", i+1, err)
		}
		r := result{
			Name: name, Report: report, positive: positive,
			Changes: make([]explanation, 0, len(report.Changes)),
		}
		for _, ch := range report.Changes {
			r.Changes = append(r.Changes, explanation{ch.ID, ch.Kind, ch.Reason, describe(ch.Before), describe(ch.After)})
		}
		r.Report.Changes = nil
		encoded, err := json.Marshal(r)
		if err != nil || len(encoded) > resultBudget {
			return output{}, errors.New("report exceeds the 8 MiB combined budget, run smaller suites separately")
		}
		resultBudget -= len(encoded)
		out.Suites = append(out.Suites, r)
		switch report.Status {
		case ruleimpact.InsufficientData:
			out.Status = report.Status
		case ruleimpact.Regression:
			if out.Status == ruleimpact.Pass {
				out.Status = report.Status
			}
		}
	}
	return out, nil
}

// Show only explicitly required matches in event order. Keep quoted IDs
// intact, even when escaping makes one longer than the display budget.
func printRequired(w io.Writer, retained, positive []string) {
	required := make(map[string]bool, len(positive))
	for _, id := range positive {
		required[id] = true
	}
	var shown []string
	total := 0
	for _, id := range retained {
		if !required[id] {
			continue
		}
		total++
		if len(shown) < 5 {
			shown = append(shown, strconv.Quote(id))
		}
	}
	if total == 0 {
		return
	}
	noun, omitted := "events", "IDs omitted for length"
	if total == 1 {
		noun, omitted = "event", "ID omitted for length"
	}
	ids := strings.Join(shown, ", ")
	for len(ids) > 96 {
		shown = shown[:len(shown)-1]
		ids = strings.Join(shown, ", ")
	}
	switch {
	case len(shown) == 0:
		ids = omitted
	case len(shown) < total:
		ids += fmt.Sprintf(", +%d more", total-len(shown))
	}
	fmt.Fprintf(w, "  Both rules matched %d required %s (%s).\n", total, noun, ids)
}

func printText(w io.Writer, out output) {
	for _, s := range out.Suites {
		fmt.Fprintf(w, "%s  %s  %d events, %d → %d matches",
			s.Name, s.Status, s.Total, s.BaseMatches, s.CandidateMatches)
		if len(s.Limitations) > 0 {
			fmt.Fprintln(w, "\n  Insufficient data:", strings.Join(s.Limitations, ", "))
		} else {
			fmt.Fprintf(w, " (%d retained, %d removed, %d added)\n", len(s.Retained), len(s.Removed), len(s.Added))
			printRequired(w, s.Retained, s.positive)
		}
		reasons := map[string]string{}
		for _, change := range s.Changes {
			reasons[change.ID] = change.Reason
		}
		for i, ids := range [][]string{s.Missed, s.Unexpected} {
			for _, id := range ids {
				fmt.Fprintf(w, "  %s %q: %s\n", []string{"Missed required event", "Matched negative example"}[i], id, reasons[id])
				delete(reasons, id)
			}
		}
		for _, ch := range s.Changes[:min(5, len(s.Changes))] {
			if _, pending := reasons[ch.ID]; pending {
				fmt.Fprintf(w, "  %s %q: %s\n", ch.Kind, ch.ID, ch.Reason)
			}
		}
		if len(s.Changes) > 5 {
			fmt.Fprintln(w, "  Use --format json to inspect all recorded changes.")
		}
	}
}

// Run receives arguments following "rules". Like the saved-test CLI, it
// returns 0 for a pass, 1 only for a verified regression and 2 for errors.
// No result is printed before all suites finish.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "test" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("rules test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {} // Print only the stable help text below.
	path := flags.String("suite", "", "reviewed suite file or directory")
	packet := flags.String("bundle", "", "one selected portable v2 case")
	reviewed := flags.Bool("reviewed", false, "confirm manual review of the selected case")
	format := flags.String("format", "text", "text or json")
	variant := flags.String("variant", "candidate", "candidate or broken")
	rule := flags.String("rule", "", "alternate draft for one suite")
	// A second file flag could silently replace the input just reviewed.
	flags.VisitAll(func(f *flag.Flag) { f.Value = &singleFlag{Value: f.Value} })
	err := flags.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, usage)
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out output
	var explicitVariant, explicitReview bool
	flags.Visit(func(f *flag.Flag) {
		explicitVariant = explicitVariant || f.Name == "variant"
		explicitReview = explicitReview || f.Name == "reviewed"
		if f.Value.String() == "" {
			err = errors.New("expected nonempty flags")
		}
	})
	if err != nil || flags.NArg() != 0 || (*format != "text" && *format != "json") ||
		(*variant != "candidate" && *variant != "broken") {
		err = errors.New("invalid options, see bluesoc rules test --help")
	} else if (*path == "") == (*packet == "") {
		err = errors.New("choose either --suite FILE_OR_DIRECTORY or --bundle FILE --reviewed")
	} else if *packet != "" && (!*reviewed || explicitVariant) || *path != "" && explicitReview {
		err = errors.New("use --bundle FILE --reviewed together, without --suite or --variant")
	} else if *packet != "" {
		out, err = evaluate(ctx, *packet, *variant, *rule, true)
	} else {
		out, err = evaluate(ctx, *path, *variant, *rule, false)
	}
	if ctx.Err() != nil {
		err = errors.New("comparison interrupted, no complete result")
	}
	if err != nil {
		out = output{Schema: schema, Status: "error", Suites: []result{}, Error: err.Error()}
	}
	var data bytes.Buffer
	switch {
	case *format == "json":
		if json.NewEncoder(&data).Encode(out) != nil {
			return 2
		}
	case err != nil:
		fmt.Fprintln(stderr, err)
		return 2
	default:
		printText(&data, out)
	}
	if _, err = data.WriteTo(stdout); err != nil {
		return 2
	}
	switch out.Status {
	case ruleimpact.Pass:
		return 0
	case ruleimpact.Regression:
		return 1
	default:
		return 2
	}
}

type singleFlag struct {
	flag.Value
	set bool
}

func (f *singleFlag) Set(value string) error {
	if f.set {
		return errors.New("repeated option")
	}
	f.set = true
	return f.Value.Set(value)
}

func (f *singleFlag) IsBoolFlag() bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}
