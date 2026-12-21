// Package router implements deterministic, policy-enforced provider routing.
// It makes no provider, SDK, HTTP, or other network calls.
package router

import (
	"errors"
	"fmt"
)

var (
	ErrNoEligibleRoute   = errors.New("no eligible provider route")
	ErrBudgetExceeded    = errors.New("provider budget hard cap exceeded")
	ErrReservationClosed = errors.New("provider budget reservation is already closed")
)

type PolicyMode string

const (
	PolicyOfflineLocalOnly PolicyMode = "offline_local_only"
	PolicyLocalFirst       PolicyMode = "local_first_explicit_alternatives"
	PolicyRestrictedCloud  PolicyMode = "restricted_cloud"
	PolicyBalanced         PolicyMode = "balanced"
	PolicyCustom           PolicyMode = "custom"
)

// Policy is operator-owned. External routes always require exact provider and
// region approvals even when the policy mode otherwise permits them.
type Policy struct {
	Mode                 PolicyMode `json:"mode"`
	ApprovedProviders    []string   `json:"approved_providers"`
	ApprovedRegions      []string   `json:"approved_regions"`
	ExplicitAlternatives []string   `json:"explicit_alternatives"`
	AllowedRouteIDs      []string   `json:"allowed_route_ids"`
	RouteOrder           []string   `json:"route_order"`
	RequireKnownCost     bool       `json:"require_known_cost"`
}

type RouteKind string

const (
	RouteLocal   RouteKind = "local"
	RouteDirect  RouteKind = "direct"
	RouteGateway RouteKind = "gateway"
	RouteCLI     RouteKind = "cli"
)

type PrivacyBoundary string

const (
	BoundaryOnDevice         PrivacyBoundary = "on_device"
	BoundaryPrivateNetwork   PrivacyBoundary = "private_network"
	BoundaryExternalProvider PrivacyBoundary = "external_provider"
)

func (boundary PrivacyBoundary) External() bool {
	return boundary != BoundaryOnDevice
}

type Capability string

const (
	CapabilityTextOutput Capability = "text_output"
	CapabilityJSONOutput Capability = "json_output"
	CapabilityToolUse    Capability = "tool_use"
	CapabilityVision     Capability = "vision_input"
	CapabilityEmbedding  Capability = "embedding"
)

type CostState string

const (
	CostUnknown CostState = "unknown"
	CostKnown   CostState = "known"
)

// Cost uses fixed-point micro-units. Unknown is distinct from known zero.
type Cost struct {
	State      CostState `json:"state"`
	MicroUnits uint64    `json:"micro_units,omitempty"`
}

func KnownCost(microUnits uint64) Cost {
	return Cost{State: CostKnown, MicroUnits: microUnits}
}

func UnknownCost() Cost {
	return Cost{State: CostUnknown}
}

// Route is metadata only. Kind does not establish privacy: Boundary is the
// authoritative data-egress declaration.
type Route struct {
	ID           string          `json:"id"`
	Kind         RouteKind       `json:"kind"`
	Provider     string          `json:"provider"`
	Region       string          `json:"region"`
	Capabilities []Capability    `json:"capabilities"`
	Boundary     PrivacyBoundary `json:"privacy_boundary"`
	Configured   bool            `json:"configured"`
	Available    bool            `json:"available"`
	UnitCost     Cost            `json:"unit_cost"`
}

type DataClass string

const (
	DataPublic     DataClass = "public"
	DataInternal   DataClass = "internal"
	DataPrivate    DataClass = "private"
	DataRestricted DataClass = "restricted"
)

// Requirements is one routing request. ExcludedRouteIDs is how a caller
// reports a failed attempt before asking the engine to recompute a fallback.
type Requirements struct {
	RequestID         string       `json:"request_id"`
	DataClass         DataClass    `json:"data_class"`
	Capabilities      []Capability `json:"capabilities"`
	ApprovedProviders []string     `json:"approved_providers"`
	ApprovedRegions   []string     `json:"approved_regions"`
	PreferredRouteIDs []string     `json:"preferred_route_ids"`
	ExcludedRouteIDs  []string     `json:"excluded_route_ids"`
	Units             uint64       `json:"units"`
}

type Gate string

const (
	GatePrivacyPermission Gate = "privacy_permission"
	GateCapability        Gate = "capability"
	GateProviderRegion    Gate = "provider_region"
	GateBudget            Gate = "budget"
	GateAvailability      Gate = "availability"
	GatePreference        Gate = "user_preference"
)

type ReasonCode string

const (
	ReasonPassed                    ReasonCode = "passed"
	ReasonNotConfigured             ReasonCode = "not_configured"
	ReasonExcluded                  ReasonCode = "excluded_after_failure"
	ReasonPrivacyDenied             ReasonCode = "privacy_boundary_denied"
	ReasonExternalFallbackForbidden ReasonCode = "external_fallback_forbidden"
	ReasonAlternativeNotApproved    ReasonCode = "explicit_alternative_required"
	ReasonPolicyDenied              ReasonCode = "policy_denied"
	ReasonCapabilityMismatch        ReasonCode = "capability_mismatch"
	ReasonProviderNotApproved       ReasonCode = "provider_not_approved"
	ReasonRegionNotApproved         ReasonCode = "region_not_approved"
	ReasonUnknownCost               ReasonCode = "unknown_cost_denied"
	ReasonCostOverflow              ReasonCode = "cost_overflow"
	ReasonBudgetUnavailable         ReasonCode = "budget_unavailable"
	ReasonBudgetExceeded            ReasonCode = "budget_exceeded"
	ReasonUnavailable               ReasonCode = "route_unavailable"
	ReasonSelected                  ReasonCode = "selected"
	ReasonLowerPreference           ReasonCode = "lower_preference"
)

// TraceStep is emitted in gate order for each route. Action is populated for
// denials and is safe to show to an operator.
type TraceStep struct {
	RouteID string     `json:"route_id"`
	Gate    Gate       `json:"gate"`
	Allowed bool       `json:"allowed"`
	Reason  ReasonCode `json:"reason"`
	Detail  string     `json:"detail"`
	Action  string     `json:"action,omitempty"`
}

type Failure struct {
	RouteID string     `json:"route_id"`
	Gate    Gate       `json:"gate"`
	Reason  ReasonCode `json:"reason"`
	Action  string     `json:"action"`
}

// DecisionError retains typed, actionable failures for every rejected route.
type DecisionError struct {
	Failures []Failure   `json:"failures"`
	Trace    []TraceStep `json:"trace"`
}

func (err *DecisionError) Error() string {
	if err == nil || len(err.Failures) == 0 {
		return ErrNoEligibleRoute.Error()
	}
	first := err.Failures[0]
	return fmt.Sprintf("%s: %s (%s)", ErrNoEligibleRoute, first.RouteID, first.Reason)
}

func (err *DecisionError) Unwrap() error { return ErrNoEligibleRoute }

func (err *DecisionError) Has(reason ReasonCode) bool {
	if err == nil {
		return false
	}
	for _, failure := range err.Failures {
		if failure.Reason == reason {
			return true
		}
	}
	return false
}

// Decision contains a reservation when known non-zero cost was admitted. The
// caller must Commit or Release it exactly once.
type Decision struct {
	Route       Route        `json:"route"`
	TotalCost   Cost         `json:"total_cost"`
	Trace       []TraceStep  `json:"trace"`
	Reservation *Reservation `json:"-"`
}
