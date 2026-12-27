// Package serviceexample supplies synthetic, time-shiftable JSONL examples.
// It does not make requests, open logs or read workspace state.
package serviceexample

import (
	"encoding/json"
	"fmt"
	"time"
)

type Sample struct {
	Format string
	Row    json.RawMessage
}

// Scenario contains eight sign-in outcomes on the same route
// (six explicit denials) and two ordinary orders. It ends at end.UTC().
func Scenario(end time.Time) []Sample {
	return traffic(end, 10, 6)
}

// Control contains twice as much traffic without authentication denials.
func Control(end time.Time) []Sample {
	return traffic(end, 20, 0)
}

func traffic(end time.Time, n, denied int) []Sample {
	end = end.UTC().Truncate(time.Millisecond)
	out := make([]Sample, 0, n*2)
	for i := 0; i < n; i++ {
		at := end.Add(-time.Duration(n-1-i) * time.Second)
		id := fmt.Sprintf("%016x%08x%08x", uint64(end.UnixMilli()), n, i+1)
		method, route, status, auth := "POST", "/api/login", 200, "success"
		if (i+1)%5 == 0 {
			method, route, auth = "GET", "/api/orders", ""
		} else if denied > 0 {
			status, auth = 401, "denied"
			denied--
		}
		proxy := map[string]any{
			"id": id, "ts": at.Format(time.RFC3339), "request_id": id,
			"method": method, "route": route, "status": status,
			"request_time": 0.021, "decision": "PASSED",
		}
		if at.Unix() >= 0 {
			proxy["msec"] = json.Number(fmt.Sprintf("%d.%03d", at.Unix(), at.Nanosecond()/1e6))
		}
		app := map[string]any{
			"id": id, "ts": at.Add(-time.Millisecond).Format(time.RFC3339Nano), "request_id": id,
			"method": method, "route": route, "status": status, "latency_ms": 18,
		}
		if auth != "" {
			app["auth"] = auth
		}
		// Reverse the arrival order on alternating requests.
		a, b := sample("nginx", proxy), sample("app", app)
		if i%2 == 0 {
			a, b = b, a
		}
		out = append(out, a, b)
	}
	return out
}

func sample(format string, row map[string]any) Sample {
	data, err := json.Marshal(row)
	if err != nil {
		panic(err)
	}
	return Sample{format, data}
}
