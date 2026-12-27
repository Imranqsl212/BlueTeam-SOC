package serviceinput

import (
	"encoding/json"
	"math"
	"testing"

	"bluesoc/internal/model"
)

func TestReadAvailabilityDoesNotInferFromHTTP(t *testing.T) {
	good := func() model.Event {
		return model.Event{Workspace: "svc-one", ID: "one", Host: "shop", Kind: "availability", Source: "service-journal", Product: Product,
			Attrs: map[string]any{"service": "shop", "source_id": "app", "reader": "availability/1", "resource": "server",
				"environment": "staging", "outcome": "up", "status": json.Number("204"), "latency_ms": float64(0)}}
	}
	if got, ok := ReadAvailability(good()); !ok || got.Status != 204 || got.Outcome != "up" || got.LatencyMS != 0 {
		t.Fatal(got, ok)
	}
	for _, edit := range []func(*model.Event){
		func(e *model.Event) { e.Kind = "http_request" }, func(e *model.Event) { e.Product = "other" },
		func(e *model.Event) { delete(e.Attrs, "resource") }, func(e *model.Event) { e.Attrs["reader"] = "app/1" },
		func(e *model.Event) { e.Attrs["latency_ms"] = math.Inf(1) }, func(e *model.Event) { e.Attrs["latency_ms"] = -1 },
		func(e *model.Event) { e.Attrs["status"] = 200.1 }, func(e *model.Event) { e.Attrs["status"] = 503 },
		func(e *model.Event) { e.Attrs["status"] = "200" }, func(e *model.Event) { e.Attrs["outcome"] = "timeout" },
		func(e *model.Event) { delete(e.Attrs, "status") }, func(e *model.Event) { e.Attrs["outcome"] = "http" },
		func(e *model.Event) { e.Attrs["outcome"] = "unknown" }, func(e *model.Event) { e.Attrs["status"] = 600 },
	} {
		e := good()
		edit(&e)
		if _, valid := ReadAvailability(e); valid {
			t.Fatal("malformed check was accepted")
		}
	}
}
