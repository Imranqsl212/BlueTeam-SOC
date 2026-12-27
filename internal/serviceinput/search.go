package serviceinput

import (
	"encoding/json"
	"math"
	"time"

	"bluesoc/internal/model"
)

// Filter applies exact predicates within an already authorized set of records.
// The optional time range is inclusive and uses occurrence time.
type Filter struct {
	Workspace    string    `json:"workspace,omitempty"`
	Service      string    `json:"service,omitempty"`
	Environment  string    `json:"environment,omitempty"`
	SourceID     string    `json:"source_id,omitempty"`
	Resource     string    `json:"resource,omitempty"`
	Kind         string    `json:"kind,omitempty"`
	Method       string    `json:"method,omitempty"`
	Route        string    `json:"route,omitempty"`
	Process      string    `json:"process,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
	Auth         string    `json:"auth,omitempty"`
	Decision     string    `json:"decision,omitempty"`
	Action       string    `json:"action,omitempty"`
	EdgeSource   string    `json:"edge_source,omitempty"`
	ContainerRef string    `json:"container_ref,omitempty"`
	ActorRef     string    `json:"actor_ref,omitempty"`
	ResourceRef  string    `json:"resource_ref,omitempty"`
	Region       string    `json:"region,omitempty"`
	Status       int       `json:"status,omitempty"`
	From         time.Time `json:"from,omitzero"`
	To           time.Time `json:"to,omitzero"`
}

func attribute(e model.Event, key string) string {
	value, _ := e.Attrs[key].(string)
	return value
}

// ingest.Read returns json.Number and stored JSON can be decoded to float64.
func number(v any) (float64, bool) {
	var n float64
	switch x := v.(type) {
	case json.Number:
		var err error
		n, err = x.Float64()
		if err != nil {
			return 0, false
		}
	case int:
		n = float64(x)
	case float64:
		n = x
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

func inScope(e model.Event) bool {
	return e.Product == Product && e.Workspace != "" && e.Source != "" && e.ID != "" &&
		e.Host != "" && e.Host == attribute(e, "service") && attribute(e, "environment") != "" &&
		attribute(e, "source_id") != ""
}

func Match(e model.Event, f Filter) bool {
	if !inScope(e) || f.Workspace != "" && f.Workspace != e.Workspace ||
		f.Service != "" && f.Service != e.Host || f.Kind != "" && f.Kind != e.Kind {
		return false
	}
	for _, pair := range [...]struct{ key, want string }{
		{"environment", f.Environment}, {"source_id", f.SourceID}, {"resource", f.Resource},
		{"method", f.Method}, {"route", f.Route}, {"process", f.Process},
		{"request_id", f.RequestID}, {"auth", f.Auth}, {"decision", f.Decision},
		{"action", f.Action}, {"edge_source", f.EdgeSource}, {"container_ref", f.ContainerRef},
		{"actor_ref", f.ActorRef}, {"resource_ref", f.ResourceRef}, {"region", f.Region},
	} {
		if pair.want != "" && attribute(e, pair.key) != pair.want {
			return false
		}
	}
	if f.Status != 0 {
		if status, ok := number(e.Attrs["status"]); !ok || status != float64(f.Status) {
			return false
		}
	}
	if !f.From.IsZero() || !f.To.IsZero() {
		at, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || !f.From.IsZero() && at.Before(f.From) || !f.To.IsZero() && at.After(f.To) {
			return false
		}
	}
	return true
}
