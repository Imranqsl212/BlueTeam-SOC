package serviceinput

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

// Each sample fits the same size and row limits as a manual import. Unlike
// a manual import, a live reader will only consume newline-terminated rows.
const MaxPairBytes = 1 << 20

// PairSample describes a single export. Invalid, duplicate and conflicting
// rows are excluded before HTTP records and deployments are counted.
type PairSample struct {
	Rows          int `json:"rows"`
	HTTP          int `json:"unique_http"`
	Deploy        int `json:"deployments"`
	Invalid       int `json:"invalid_rows"`
	OutsideRoutes int `json:"outside_routes"`
	BadID         int `json:"invalid_request_id"`
	Duplicates    int `json:"duplicate_rows"`
	Conflicts     int `json:"conflicting_rows"`
	MissingID     int `json:"missing_request_id"`
	IgnoredID     int `json:"ignored_request_id"`
}

// PairReview contains counts and one fixed suggestion. No values from the
// selected records, route list or file names can enter the report.
type PairReview struct {
	TrustGateway     bool       `json:"trust_gateway"`
	Nginx            PairSample `json:"nginx"`
	App              PairSample `json:"app"`
	Paired           int        `json:"paired_requests"`
	NginxOnly        int        `json:"nginx_only"`
	RejectedOnly     int        `json:"nginx_only_rejected"`
	AppOnly          int        `json:"app_only"`
	Reused           int        `json:"reused_request_id_rows"`
	DifferentRequest int        `json:"different_request_pairs"`
	DifferentMethod  int        `json:"different_method_pairs"`
	DifferentRoute   int        `json:"different_route_pairs"`
	ClockGap         int        `json:"clock_gap_pairs"`
	Rejected         int        `json:"gateway_rejected_pairs"`
	Counted          int        `json:"counted_requests"`
	Next             PairCheck  `json:"next_check"`
}

type PairCheck struct {
	Code     string `json:"code"`
	Guidance string `json:"guidance"`
}

// ValidatePairRoutes checks the literal templates an owner plans to register.
// Never infer allowed templates from a sample, which may contain raw URLs.
func ValidatePairRoutes(routes []string) error {
	if len(routes) == 0 || len(routes) > 32 {
		return errors.New("provide 1 to 32 route templates with -route")
	}
	for i, route := range routes {
		if !ValidRoute(route) || slices.Contains(routes[:i], route) {
			return errors.New("choose distinct route templates without query strings")
		}
	}
	return nil
}

// ReviewPair models two fresh sources for a single service. It knows
// nothing about earlier imports, stored evidence or live reader state.
func ReviewPair(nginx, app []byte, routes []string, trust bool) (PairReview, error) {
	if err := ValidatePairRoutes(routes); err != nil {
		return PairReview{}, err
	}
	if bytes.Equal(nginx, app) {
		return PairReview{}, errors.New("choose two distinct approved samples, one per source")
	}
	report := PairReview{TrustGateway: trust}
	var events []model.Event
	for _, in := range []struct {
		format string
		data   []byte
		stats  *PairSample
	}{{"nginx", nginx, &report.Nginx}, {"app", app, &report.App}} {
		b := Binding{Workspace: "svc-site", Service: "site", Environment: "production",
			Format: in.format, Source: in.format, Host: in.format, Routes: routes, TrustedRequestID: trust}
		sample, err := in.stats.read(b, in.data)
		if err != nil {
			return PairReview{}, err
		}
		events = append(events, sample...)
	}
	report.summarize(Correlate(events))
	report.Next = report.suggestion()
	return report, nil
}

func (s *PairSample) read(b Binding, data []byte) ([]model.Event, error) {
	if len(data) == 0 || len(data) > MaxPairBytes || data[len(data)-1] != '\n' || bytes.Count(data, []byte{'\n'}) > 500 {
		return nil, errors.New("select 1 to 500 complete newline-terminated records per sample, up to 1 MiB")
	}
	var clean bytes.Buffer
	var ignored []bool
	for line := range bytes.Lines(data) {
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		if len(line) > MaxRowBytes {
			return nil, errors.New("select records up to 64 KiB per line")
		}
		s.Rows++
		record, err := Normalize(b, line)
		if err != nil {
			// The live tail checks JSON syntax on the whole page before
			// handing individual, possibly invalid records to Normalize.
			if !json.Valid(line) {
				return nil, errors.New("the " + b.Format + " sample contains a blank line or malformed JSON")
			}
			s.Invalid++
			fields, _ := readRow(line)
			if route := value(fields["route"]); route != "" && !slices.Contains(b.Routes, route) {
				s.OutsideRoutes++
			}
			if id := fields["request_id"]; b.TrustedRequestID && id != nil && !identifier.MatchString(value(id)) {
				s.BadID++
			}
			continue
		}
		// Normalize drops untrusted IDs. Remember only whether one was
		// supplied, without comparing those values, even within a file.
		dropped := false
		if !b.TrustedRequestID {
			fields, _ := readRow(line)
			dropped = fields["request_id"] != nil
		}
		ignored = append(ignored, dropped)
		clean.Write(record)
		clean.WriteByte('\n')
	}
	var events []model.Event
	seen := map[string]string{}
	offset := 0
	fail := errors.New("could not project the selected sample")
	summary, err := ingest.Read(&clean, ingest.Settings{Workspace: b.Workspace, Source: serviceid.Source}, time.Time{},
		func(e model.Event, _ []byte) (string, error) {
			if offset >= len(ignored) {
				return "", fail
			}
			dropped := ignored[offset]
			offset++
			if prior, ok := seen[e.ID]; ok {
				if e.Hash == prior {
					return "duplicate", nil
				}
				return "conflict", nil
			}
			seen[e.ID] = e.Hash
			if e.Kind == "deploy" {
				s.Deploy++
				return "accepted", nil
			}
			s.HTTP++
			if dropped {
				s.IgnoredID++
			} else if attribute(e, "request_id") == "" {
				s.MissingID++
			}
			events = append(events, e)
			return "accepted", nil
		})
	if err != nil || summary.Invalid != 0 || offset != len(ignored) {
		return nil, fail
	}
	s.Duplicates, s.Conflicts = summary.Duplicates, summary.Conflicts
	return events, nil
}

// Count one pair for one-to-one disagreements. Correlate returns both
// projections for those, but only one projection for a successful match.
func (r *PairReview) summarize(requests []Request) {
	first := map[string]Request{}
	for _, q := range requests {
		if q.Counted {
			r.Counted++
		}
		switch q.Confidence {
		case "paired":
			r.Paired++
		case "proxy_only":
			r.NginxOnly++
			if q.Decision == "REJECTED" {
				r.RejectedOnly++
			}
		case "app_only":
			r.AppOnly++
		case "ambiguous":
			switch q.Reason {
			case "reused_request_id":
				r.Reused++
			case "different_request":
				prior, ok := first[q.RequestID]
				if !ok {
					first[q.RequestID] = q
					continue
				}
				r.DifferentRequest++
				if prior.Method != q.Method {
					r.DifferentMethod++
				}
				if prior.Route != q.Route {
					r.DifferentRoute++
				}
			case "clock_gap":
				if q.ProxyID != "" {
					r.ClockGap++
				}
			case "gateway_rejected":
				if q.ProxyID != "" {
					r.Rejected++
				}
			}
		}
	}
}

func (r PairReview) suggestion() PairCheck {
	n, a := r.Nginx, r.App
	switch {
	case n.OutsideRoutes+a.OutsideRoutes > 0:
		return PairCheck{"review_routes", "Compare exported route templates with the approved list. Never add raw URLs or query strings."}
	case n.BadID+a.BadID > 0:
		return PairCheck{"verify_id_format", "Check for a gateway-generated request_id of 32 lowercase hexadecimal characters in both exports."}
	case n.Invalid+a.Invalid > 0:
		return PairCheck{"review_format", "Check the JSONL fields, timestamps and units against the Nginx and application examples."}
	case n.Conflicts+a.Conflicts > 0:
		return PairCheck{"verify_event_ids", "Check for different observations sharing an event id within one file. The first observation takes precedence."}
	case n.HTTP == 0 || a.HTTP == 0:
		return PairCheck{"check_sample", "Choose samples containing the same ordinary request that reached the application."}
	case n.MissingID+a.MissingID > 0:
		return PairCheck{"export_request_id", "Check that both exports include the gateway-generated request_id."}
	case !r.TrustGateway:
		return PairCheck{"verify_gateway", "Before opting in, verify that the gateway replaces client IDs and the application trusts only its forwarded value."}
	case r.Reused > 0:
		return PairCheck{"check_reuse", "Check that each request has one distinct gateway ID and at most one observation per source."}
	case r.DifferentRoute > 0:
		return PairCheck{"compare_routes", "Compare the static route templates used by the two exporters for the same request."}
	case r.DifferentMethod > 0:
		return PairCheck{"compare_methods", "Check that both exporters record the same HTTP method for the original request."}
	case r.ClockGap > 0:
		return PairCheck{"check_clocks", "Compare the timestamp zones and clocks. Observations more than five minutes apart cannot pair."}
	case r.Rejected > 0:
		return PairCheck{"check_rejections", "Check why the application reports a request that the gateway rejected."}
	case r.AppOnly > 0 || r.NginxOnly > r.RejectedOnly || r.Paired == 0:
		return PairCheck{"compare_samples", "Compare the sample windows and confirm that the same gateway ID reaches both exports."}
	default:
		return PairCheck{"review_registration", "Recheck the service, routes and trust decision before connecting. This sample cannot verify a live reader."}
	}
}
