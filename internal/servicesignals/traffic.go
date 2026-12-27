// Package servicesignals evaluates cleaned service evidence only. It has
// no access to network clients, policy controls or analyst credentials.
package servicesignals

import (
	"math"
	"slices"
	"strconv"
	"time"

	"bluesoc/internal/serviceinput"
)

// Traffic counts observed requests, never unique people. Latencies are
// milliseconds. The percentile uses the nearest rank of observed values.
type Traffic struct {
	Requests         int            `json:"requests"`
	TrainingRequests int            `json:"training_requests"`
	ByDecision       map[string]int `json:"by_decision"`
	Paired           int            `json:"paired"`
	Ambiguous        int            `json:"ambiguous"`
	Success          int            `json:"success"`
	Denied           int            `json:"denied"`
	Limited          int            `json:"limited"`
	Predicted        int            `json:"predicted"`
	Errors           int            `json:"errors"`
	P95              float64        `json:"p95_ms"`
	ByMethod         map[string]int `json:"by_method"`
	ByStatus         map[string]int `json:"by_status"`
	ByRoute          map[string]int `json:"by_route"`
}

type Bucket struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Requests int    `json:"requests"`
	Errors   int    `json:"errors"`
	Limited  int    `json:"limited"`
}

func percentile95(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return v[int(math.Ceil(0.95*float64(len(v))))-1]
}

func denial(r serviceinput.Request) bool {
	return r.Confidence == "paired" && r.Auth == "denied" && (r.Status == 401 || r.Status == 403)
}

// Summarize takes half-open event-time bounds. Bucket ends are exposed as
// inclusive nanosecond instants so a drill-down selects the same interval.
func Summarize(reqs []serviceinput.Request, from, until time.Time, route string, n int) (Traffic, []Bucket) {
	out := Traffic{ByDecision: map[string]int{}, ByMethod: map[string]int{}, ByStatus: map[string]int{}, ByRoute: map[string]int{}}
	if n <= 0 || n > 120 || !from.Before(until) || until.Sub(from) < time.Duration(n) {
		return out, []Bucket{}
	}
	width := until.Sub(from) / time.Duration(n)
	buckets := make([]Bucket, n)
	for i := range buckets {
		start := from.Add(time.Duration(i) * width)
		end := start.Add(width)
		if i == n-1 {
			end = until
		}
		buckets[i].From = start.UTC().Format(time.RFC3339Nano)
		buckets[i].To = end.Add(-time.Nanosecond).UTC().Format(time.RFC3339Nano)
	}
	latencies := make([]float64, 0, len(reqs))
	for _, r := range reqs {
		at, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || at.Before(from) || !at.Before(until) || route != "" && r.Route != route {
			continue
		}
		if r.Confidence == "ambiguous" || r.Confidence == "untrusted" || !r.Counted {
			out.Ambiguous++
		}
		if !r.Counted {
			continue
		}
		i := min(int(at.Sub(from)/width), n-1)
		out.Requests++
		if r.Training {
			out.TrainingRequests++
		}
		if r.Decision != "" {
			out.ByDecision[r.Decision]++
		}
		buckets[i].Requests++
		if r.Confidence == "paired" {
			out.Paired++
		}
		if r.Status >= 200 && r.Status < 300 {
			out.Success++
		}
		if denial(r) {
			out.Denied++
		}
		if r.Status >= 500 {
			out.Errors++
			buckets[i].Errors++
		}
		switch r.Decision {
		case "REJECTED":
			out.Limited++
			buckets[i].Limited++
		case "REJECTED_DRY_RUN":
			out.Predicted++
		}
		latencies = append(latencies, r.LatencyMS)
		out.ByMethod[r.Method]++
		out.ByStatus[strconv.Itoa(r.Status)]++
		out.ByRoute[r.Route]++
	}
	out.P95 = percentile95(latencies)
	return out, buckets
}
