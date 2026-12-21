package router

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Engine owns only the shared budget ledger. Route execution remains outside
// this package and requires a new Decide call after every failed attempt.
type Engine struct {
	Budget *Budget
}

type routeEvaluation struct {
	route      Route
	steps      []TraceStep
	failure    *Failure
	cost       Cost
	budgetStep int
	candidate  bool
	policyRank int
	userRank   int
	tier       int
}

// Decide selects one route and reserves its known non-zero maximum cost. Gates
// are evaluated in the documented order; concurrent budget changes are checked
// again atomically before a route can be returned.
func (engine *Engine) Decide(ctx context.Context, policy Policy, requirements Requirements, routes []Route) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if err := validatePolicy(policy); err != nil {
		return Decision{}, err
	}
	if err := validateRequirements(requirements); err != nil {
		return Decision{}, err
	}
	ordered, err := validateAndCloneRoutes(routes)
	if err != nil {
		return Decision{}, err
	}
	var budget *Budget
	if engine != nil {
		budget = engine.Budget
	}

	evaluations := make([]*routeEvaluation, 0, len(ordered))
	for _, route := range ordered {
		if err := ctx.Err(); err != nil {
			return Decision{}, err
		}
		evaluation := &routeEvaluation{route: route, budgetStep: -1}
		evaluations = append(evaluations, evaluation)

		if step := privacyPermissionStep(policy, requirements, route); !step.Allowed {
			evaluation.reject(step)
			continue
		} else {
			evaluation.steps = append(evaluation.steps, step)
		}
		if step := capabilityStep(requirements, route); !step.Allowed {
			evaluation.reject(step)
			continue
		} else {
			evaluation.steps = append(evaluation.steps, step)
		}
		if step := approvalStep(policy, requirements, route); !step.Allowed {
			evaluation.reject(step)
			continue
		} else {
			evaluation.steps = append(evaluation.steps, step)
		}

		cost, step := budgetStep(policy, requirements, route, budget)
		evaluation.cost = cost
		evaluation.budgetStep = len(evaluation.steps)
		if !step.Allowed {
			evaluation.reject(step)
			continue
		}
		evaluation.steps = append(evaluation.steps, step)
		if step := availabilityStep(route); !step.Allowed {
			evaluation.reject(step)
			continue
		} else {
			evaluation.steps = append(evaluation.steps, step)
		}

		evaluation.candidate = true
		evaluation.tier, evaluation.policyRank, evaluation.userRank = preference(policy, requirements, route)
	}

	candidates := make([]*routeEvaluation, 0, len(evaluations))
	for _, evaluation := range evaluations {
		if evaluation.candidate {
			candidates = append(candidates, evaluation)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.tier != right.tier {
			return left.tier < right.tier
		}
		if left.policyRank != right.policyRank {
			return left.policyRank < right.policyRank
		}
		if left.userRank != right.userRank {
			return left.userRank < right.userRank
		}
		return left.route.ID < right.route.ID
	})

	var selected *routeEvaluation
	var reservation *Reservation
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return Decision{}, err
		}
		if candidate.cost.State == CostKnown && candidate.cost.MicroUnits > 0 {
			reservation, err = budget.reserve(candidate.cost.MicroUnits)
			if err != nil {
				candidate.atomicBudgetFailure()
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			if reservation != nil {
				_ = reservation.Release()
			}
			return Decision{}, err
		}
		selected = candidate
		break
	}

	if selected != nil {
		for _, evaluation := range evaluations {
			if !evaluation.candidate {
				continue
			}
			if evaluation == selected {
				evaluation.steps = append(evaluation.steps, pass(evaluation.route.ID, GatePreference, ReasonSelected, "route won policy and user preference ordering"))
				continue
			}
			evaluation.steps = append(evaluation.steps, deny(evaluation.route.ID, GatePreference, ReasonLowerPreference,
				"another eligible route ranked first", "Change PreferredRouteIDs only if policy and privacy requirements still permit the route."))
		}
		return Decision{Route: cloneRoute(selected.route), TotalCost: selected.cost, Trace: flattenTrace(evaluations), Reservation: reservation}, nil
	}

	decisionError := &DecisionError{Trace: flattenTrace(evaluations)}
	for _, evaluation := range evaluations {
		if evaluation.failure != nil {
			decisionError.Failures = append(decisionError.Failures, *evaluation.failure)
		}
	}
	return Decision{}, decisionError
}

func (evaluation *routeEvaluation) reject(step TraceStep) {
	evaluation.steps = append(evaluation.steps, step)
	evaluation.failure = &Failure{RouteID: step.RouteID, Gate: step.Gate, Reason: step.Reason, Action: step.Action}
	evaluation.candidate = false
}

func (evaluation *routeEvaluation) atomicBudgetFailure() {
	step := deny(evaluation.route.ID, GateBudget, ReasonBudgetExceeded,
		"remaining budget changed before the atomic reservation", "Release an unused reservation, reduce the request bound, or increase the approved hard cap.")
	if evaluation.budgetStep < 0 || evaluation.budgetStep >= len(evaluation.steps) {
		evaluation.steps = append(evaluation.steps, step)
	} else {
		evaluation.steps[evaluation.budgetStep] = step
		evaluation.steps = evaluation.steps[:evaluation.budgetStep+1]
	}
	evaluation.failure = &Failure{RouteID: step.RouteID, Gate: step.Gate, Reason: step.Reason, Action: step.Action}
	evaluation.candidate = false
}

func flattenTrace(evaluations []*routeEvaluation) []TraceStep {
	var trace []TraceStep
	for _, evaluation := range evaluations {
		trace = append(trace, evaluation.steps...)
	}
	return trace
}

func privacyPermissionStep(policy Policy, requirements Requirements, route Route) TraceStep {
	if contains(requirements.ExcludedRouteIDs, route.ID) {
		return deny(route.ID, GatePrivacyPermission, ReasonExcluded, "route was excluded after a prior failed attempt", "Inspect the failed attempt before allowing this route again.")
	}
	if !route.Configured {
		return deny(route.ID, GatePrivacyPermission, ReasonNotConfigured, "route is not explicitly configured", "Configure and review the route before use.")
	}
	if !dataClassAllows(requirements.DataClass, route.Boundary) {
		return deny(route.ID, GatePrivacyPermission, ReasonPrivacyDenied, "data classification does not permit this privacy boundary", "Use an on-device route or change classification only after an authorized review.")
	}
	switch policy.Mode {
	case PolicyOfflineLocalOnly:
		if route.Boundary.External() {
			return deny(route.ID, GatePrivacyPermission, ReasonExternalFallbackForbidden, "offline/local-only policy forbids every external boundary", "Restore an on-device route or explicitly choose a reviewed non-local policy; automatic cloud fallback is disabled.")
		}
	case PolicyRestrictedCloud:
		if !route.Boundary.External() {
			return deny(route.ID, GatePrivacyPermission, ReasonPolicyDenied, "restricted-cloud policy accepts only reviewed external routes", "Choose a cloud route approved by provider and region, or change policy.")
		}
	case PolicyCustom:
		if !contains(policy.AllowedRouteIDs, route.ID) {
			return deny(route.ID, GatePrivacyPermission, ReasonPolicyDenied, "custom policy does not allow this route ID", "Add the exact route ID to AllowedRouteIDs after review.")
		}
	}
	// Exclusions signal a retry even if the failed route left the catalog.
	// Local-first also requires approval for the initial external selection.
	if route.Boundary.External() && (policy.Mode == PolicyLocalFirst || len(requirements.ExcludedRouteIDs) > 0) &&
		!contains(policy.ExplicitAlternatives, route.ID) {
		return deny(route.ID, GatePrivacyPermission, ReasonAlternativeNotApproved, "external route is not an explicit alternative", "Add this exact route ID to ExplicitAlternatives after privacy, provider, and region review.")
	}
	return pass(route.ID, GatePrivacyPermission, ReasonPassed, "privacy boundary and route permission passed")
}

func capabilityStep(requirements Requirements, route Route) TraceStep {
	available := make(map[Capability]bool, len(route.Capabilities))
	for _, capability := range route.Capabilities {
		available[capability] = true
	}
	var missing []string
	for _, capability := range requirements.Capabilities {
		if !available[capability] {
			missing = append(missing, string(capability))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return deny(route.ID, GateCapability, ReasonCapabilityMismatch, "missing capabilities: "+strings.Join(missing, ", "), "Choose a route that explicitly advertises every required capability.")
	}
	return pass(route.ID, GateCapability, ReasonPassed, "all required capabilities are advertised")
}

func approvalStep(policy Policy, requirements Requirements, route Route) TraceStep {
	if route.Boundary.External() && !contains(policy.ApprovedProviders, route.Provider) {
		return deny(route.ID, GateProviderRegion, ReasonProviderNotApproved, "external provider is not policy-approved", "Add the exact provider ID to ApprovedProviders after review.")
	}
	if route.Boundary.External() && !contains(policy.ApprovedRegions, route.Region) {
		return deny(route.ID, GateProviderRegion, ReasonRegionNotApproved, "external region is not policy-approved", "Add the exact region to ApprovedRegions after residency review.")
	}
	if len(requirements.ApprovedProviders) > 0 && !contains(requirements.ApprovedProviders, route.Provider) {
		return deny(route.ID, GateProviderRegion, ReasonProviderNotApproved, "provider is outside request approvals", "Choose a request-approved provider.")
	}
	if len(requirements.ApprovedRegions) > 0 && !contains(requirements.ApprovedRegions, route.Region) {
		return deny(route.ID, GateProviderRegion, ReasonRegionNotApproved, "region is outside request approvals", "Choose a request-approved region.")
	}
	return pass(route.ID, GateProviderRegion, ReasonPassed, "provider and region approvals passed")
}

func budgetStep(policy Policy, requirements Requirements, route Route, budget *Budget) (Cost, TraceStep) {
	if route.UnitCost.State == CostUnknown {
		if policy.RequireKnownCost {
			return UnknownCost(), deny(route.ID, GateBudget, ReasonUnknownCost, "policy requires known unit cost", "Configure a verified unit cost or choose a policy that explicitly accepts unknown cost.")
		}
		return UnknownCost(), pass(route.ID, GateBudget, ReasonPassed, "unknown cost is explicitly permitted; no budget reservation was created")
	}
	high, total := bits.Mul64(route.UnitCost.MicroUnits, requirements.Units)
	if high != 0 {
		return Cost{}, deny(route.ID, GateBudget, ReasonCostOverflow, "unit cost multiplied by request units overflows the fixed-point range", "Reduce the request unit bound or correct route cost metadata.")
	}
	cost := KnownCost(total)
	if total > 0 && budget == nil {
		return cost, deny(route.ID, GateBudget, ReasonBudgetUnavailable, "known non-zero cost has no approved budget", "Attach an approved hard-cap budget before routing.")
	}
	if !budget.canReserve(total) {
		return cost, deny(route.ID, GateBudget, ReasonBudgetExceeded, "estimated maximum cost exceeds current remaining budget", "Release an unused reservation, reduce request units, or increase the approved hard cap.")
	}
	return cost, pass(route.ID, GateBudget, ReasonPassed, fmt.Sprintf("maximum cost %d micro-units fits current budget", total))
}

func availabilityStep(route Route) TraceStep {
	if !route.Available {
		return deny(route.ID, GateAvailability, ReasonUnavailable, "route is configured but currently unavailable", "Restore route health or select an eligible alternative.")
	}
	return pass(route.ID, GateAvailability, ReasonPassed, "route is currently available")
}

func preference(policy Policy, requirements Requirements, route Route) (tier, policyRank, userRank int) {
	tier = 0
	if policy.Mode == PolicyLocalFirst && route.Boundary.External() {
		tier = 1
	}
	policyRank = rank(policy.RouteOrder, route.ID)
	if policy.Mode == PolicyLocalFirst && route.Boundary.External() && len(policy.RouteOrder) == 0 {
		policyRank = rank(policy.ExplicitAlternatives, route.ID)
	}
	userRank = rank(requirements.PreferredRouteIDs, route.ID)
	return tier, policyRank, userRank
}

func rank(order []string, id string) int {
	for i, candidate := range order {
		if candidate == id {
			return i
		}
	}
	return len(order)
}

func dataClassAllows(class DataClass, boundary PrivacyBoundary) bool {
	switch class {
	case DataPublic:
		return true
	case DataInternal:
		return boundary != BoundaryExternalProvider
	case DataPrivate, DataRestricted:
		return boundary == BoundaryOnDevice
	}
	return false
}

func pass(routeID string, gate Gate, reason ReasonCode, detail string) TraceStep {
	return TraceStep{RouteID: routeID, Gate: gate, Allowed: true, Reason: reason, Detail: detail}
}

func deny(routeID string, gate Gate, reason ReasonCode, detail, action string) TraceStep {
	return TraceStep{RouteID: routeID, Gate: gate, Reason: reason, Detail: detail, Action: action}
}

func validatePolicy(policy Policy) error {
	switch policy.Mode {
	case PolicyOfflineLocalOnly, PolicyLocalFirst, PolicyRestrictedCloud, PolicyBalanced, PolicyCustom:
	default:
		return errors.New("unsupported provider routing policy")
	}
	for _, list := range []struct {
		name   string
		values []string
	}{
		{"approved providers", policy.ApprovedProviders},
		{"approved regions", policy.ApprovedRegions},
		{"explicit alternatives", policy.ExplicitAlternatives},
		{"allowed route IDs", policy.AllowedRouteIDs},
		{"route order", policy.RouteOrder},
	} {
		if err := validateExactList(list.name, list.values); err != nil {
			return err
		}
	}
	if policy.Mode == PolicyRestrictedCloud && (len(policy.ApprovedProviders) == 0 || len(policy.ApprovedRegions) == 0) {
		return errors.New("restricted-cloud policy requires approved providers and regions")
	}
	if policy.Mode == PolicyCustom && len(policy.AllowedRouteIDs) == 0 {
		return errors.New("custom policy requires allowed route IDs")
	}
	return nil
}

func validateRequirements(requirements Requirements) error {
	if err := validateExact("request ID", requirements.RequestID); err != nil {
		return err
	}
	switch requirements.DataClass {
	case DataPublic, DataInternal, DataPrivate, DataRestricted:
	default:
		return errors.New("unsupported request data classification")
	}
	if requirements.Units == 0 {
		return errors.New("request units must be positive")
	}
	if len(requirements.Capabilities) == 0 {
		return errors.New("request requires at least one capability")
	}
	if err := validateCapabilities("request", requirements.Capabilities); err != nil {
		return err
	}
	for _, list := range []struct {
		name   string
		values []string
	}{
		{"request approved providers", requirements.ApprovedProviders},
		{"request approved regions", requirements.ApprovedRegions},
		{"preferred route IDs", requirements.PreferredRouteIDs},
		{"excluded route IDs", requirements.ExcludedRouteIDs},
	} {
		if err := validateExactList(list.name, list.values); err != nil {
			return err
		}
	}
	return nil
}

func validateAndCloneRoutes(routes []Route) ([]Route, error) {
	if len(routes) == 0 || len(routes) > 10000 {
		return nil, errors.New("provide between 1 and 10000 routes")
	}
	result := make([]Route, len(routes))
	ids := map[string]bool{}
	for i, route := range routes {
		if err := validateRoute(route); err != nil {
			return nil, fmt.Errorf("route %d: %w", i+1, err)
		}
		if ids[route.ID] {
			return nil, fmt.Errorf("duplicate route ID %q", route.ID)
		}
		ids[route.ID] = true
		result[i] = cloneRoute(route)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func validateRoute(route Route) error {
	if err := validateExact("route ID", route.ID); err != nil {
		return err
	}
	if err := validateExact("provider ID", route.Provider); err != nil {
		return err
	}
	if err := validateExact("region", route.Region); err != nil {
		return err
	}
	switch route.Kind {
	case RouteLocal, RouteDirect, RouteGateway, RouteCLI:
	default:
		return errors.New("unsupported route kind")
	}
	switch route.Boundary {
	case BoundaryOnDevice, BoundaryPrivateNetwork, BoundaryExternalProvider:
	default:
		return errors.New("unsupported route privacy boundary")
	}
	if len(route.Capabilities) == 0 {
		return errors.New("route must advertise at least one capability")
	}
	if err := validateCapabilities("route", route.Capabilities); err != nil {
		return err
	}
	switch route.UnitCost.State {
	case CostKnown:
	case CostUnknown:
		if route.UnitCost.MicroUnits != 0 {
			return errors.New("unknown route unit cost cannot carry a value")
		}
	default:
		return errors.New("route unit cost must be known or unknown")
	}
	return nil
}

func validateCapabilities(owner string, capabilities []Capability) error {
	seen := map[Capability]bool{}
	for _, capability := range capabilities {
		switch capability {
		case CapabilityTextOutput, CapabilityJSONOutput, CapabilityToolUse, CapabilityVision, CapabilityEmbedding:
		default:
			return fmt.Errorf("%s has unsupported capability %q", owner, capability)
		}
		if seen[capability] {
			return fmt.Errorf("%s repeats capability %q", owner, capability)
		}
		seen[capability] = true
	}
	return nil
}

func validateExactList(name string, values []string) error {
	seen := map[string]bool{}
	for _, value := range values {
		if err := validateExact(name, value); err != nil {
			return err
		}
		if seen[value] {
			return fmt.Errorf("%s contains duplicate %q", name, value)
		}
		seen[value] = true
	}
	return nil
}

func validateExact(name, value string) error {
	if value == "" || len(value) > 512 || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return fmt.Errorf("%s must be an exact non-empty identifier of at most 512 bytes", name)
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func cloneRoute(route Route) Route {
	clone := route
	clone.Capabilities = append([]Capability(nil), route.Capabilities...)
	return clone
}
