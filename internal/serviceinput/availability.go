package serviceinput

import (
	"math"

	"bluesoc/internal/model"
)

// Availability is emitted only by an operator-bound local check. An HTTP
// access log or a successful order cannot create a successful check.
type Availability struct {
	Outcome   string
	Status    int
	LatencyMS int
}

func (a Availability) Valid() bool {
	if a.LatencyMS < 0 || a.LatencyMS > 60000 {
		return false
	}
	switch a.Outcome {
	case "connection", "timeout":
		return a.Status == 0
	case "identity":
		return a.Status >= 100 && a.Status <= 599
	case "http":
		return a.Status >= 100 && a.Status <= 599 && a.Status != 200 && a.Status != 204
	case "up":
		return a.Status == 200 || a.Status == 204
	}
	return false
}

// ReadAvailability is shared by the detector and the retained service
// description. A malformed or incomplete observation cannot prove recovery.
func ReadAvailability(e model.Event) (Availability, bool) {
	if !inScope(e) || e.Kind != "availability" || attribute(e, "reader") != "availability/1" || attribute(e, "resource") == "" {
		return Availability{}, false
	}
	ms, ok := number(e.Attrs["latency_ms"])
	if !ok || math.Trunc(ms) != ms || ms < 0 || ms > 60000 {
		return Availability{}, false
	}
	a := Availability{Outcome: attribute(e, "outcome"), LatencyMS: int(ms)}
	if raw, has := e.Attrs["status"]; has {
		status, ok := number(raw)
		if !ok || math.Trunc(status) != status || status < 100 || status > 599 {
			return Availability{}, false
		}
		a.Status = int(status)
	}
	return a, a.Valid()
}
