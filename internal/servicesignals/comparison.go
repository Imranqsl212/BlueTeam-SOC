package servicesignals

import "time"

// APIMinute summarizes counted requests on the affected route. Percentiles
// are nearest-rank over request latencies, never averages of bucket p95s.
type APIMinute struct {
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	P95MS    float64 `json:"p95_ms"`
}

// APIComparison belongs to the positive assessment. Record it before
// clipping the case evidence so a sample is never presented as the baseline.
type APIComparison struct {
	End        time.Time  `json:"end"`
	Previous   *APIMinute `json:"previous,omitempty"`
	Current    APIMinute  `json:"current"`
	ErrorsMet  bool       `json:"errors_met"`
	LatencyMet bool       `json:"latency_met"`
}

func (v interval) minute() APIMinute {
	return APIMinute{Requests: v.count, Errors: v.errors, P95MS: percentile95(v.latency)}
}

func compareAPI(end time.Time, previous, current interval, minimum int) APIComparison {
	out := APIComparison{End: end.UTC(), Current: current.minute()}
	if previous.count >= 5 {
		a := previous.minute()
		out.Previous = &a
	}
	out.ErrorsMet, out.LatencyMet = out.conditions(minimum)
	return out
}

func (c APIComparison) conditions(minimum int) (bool, bool) {
	a, b := c.Previous, c.Current
	errors := b.Errors >= minimum && b.Errors*10 >= b.Requests*3 &&
		(a == nil || 5*(b.Errors*a.Requests-a.Errors*b.Requests) >= a.Requests*b.Requests)
	latency := b.P95MS >= 1000 && a != nil && b.P95MS >= a.P95MS*2
	return errors, latency
}

func (v APIMinute) valid(limit int) bool {
	return v.Requests >= 5 && v.Requests <= limit && v.Errors >= 0 && v.Errors <= v.Requests && v.P95MS >= 0 && v.P95MS <= 86400000
}

// Valid checks a stored positive assessment against the original rule
// minimum. Later tuning must not change the meaning of an earlier case.
func (c APIComparison) Valid(minimum, limit int) bool {
	thresholds := StandardMinimums()
	thresholds.Errors = minimum
	if !thresholds.Valid() || c.End.IsZero() ||
		!c.Current.valid(limit) || c.Previous != nil && !c.Previous.valid(limit-c.Current.Requests) {
		return false
	}
	errors, latency := c.conditions(minimum)
	return (errors || latency) && c.ErrorsMet == errors && c.LatencyMet == latency
}
