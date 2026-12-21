package router

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
)

func localRoute(id string, cost Cost) Route {
	return Route{
		ID: id, Kind: RouteLocal, Provider: "ollama", Region: "device",
		Capabilities: []Capability{CapabilityTextOutput, CapabilityJSONOutput},
		Boundary:     BoundaryOnDevice, Configured: true, Available: true, UnitCost: cost,
	}
}

func cloudRoute(id, provider, region string, cost Cost) Route {
	return Route{
		ID: id, Kind: RouteDirect, Provider: provider, Region: region,
		Capabilities: []Capability{CapabilityTextOutput, CapabilityJSONOutput},
		Boundary:     BoundaryExternalProvider, Configured: true, Available: true, UnitCost: cost,
	}
}

func textRequest(id string, class DataClass) Requirements {
	return Requirements{RequestID: id, DataClass: class, Capabilities: []Capability{CapabilityTextOutput}, Units: 1}
}

func decisionFailure(t *testing.T, err error) *DecisionError {
	t.Helper()
	if !errors.Is(err, ErrNoEligibleRoute) {
		t.Fatalf("error %v does not wrap ErrNoEligibleRoute", err)
	}
	var decisionErr *DecisionError
	if !errors.As(err, &decisionErr) {
		t.Fatalf("error %T is not a DecisionError", err)
	}
	return decisionErr
}

func TestPrivateCaseHasZeroEligibleExternalRoutes(t *testing.T) {
	budget := NewBudget(1000)
	engine := &Engine{Budget: budget}
	policy := Policy{
		Mode: PolicyBalanced, ApprovedProviders: []string{"provider-a", "provider-b"},
		ApprovedRegions: []string{"eu", "us"}, RequireKnownCost: true,
	}
	routes := []Route{
		cloudRoute("direct", "provider-a", "eu", KnownCost(10)),
		cloudRoute("gateway", "provider-b", "us", KnownCost(10)),
	}
	routes[1].Kind = RouteGateway
	_, err := engine.Decide(context.Background(), policy, textRequest("private-case", DataPrivate), routes)
	failure := decisionFailure(t, err)
	if len(failure.Failures) != 2 {
		t.Fatalf("failures=%+v", failure.Failures)
	}
	for _, item := range failure.Failures {
		if item.Gate != GatePrivacyPermission || item.Reason != ReasonPrivacyDenied || item.Action == "" {
			t.Fatalf("external route did not fail at privacy gate: %+v", item)
		}
	}
	if snapshot := budget.Snapshot(); snapshot.Remaining != 1000 || snapshot.Reserved != 0 {
		t.Fatalf("privacy rejection touched budget: %+v", snapshot)
	}
}

func TestLocalOnlyNeverFallsBackToExternalOrNominalLocalProxy(t *testing.T) {
	local := localRoute("on-device", KnownCost(0))
	local.Available = false
	proxy := localRoute("nominal-local-proxy", KnownCost(0))
	proxy.Boundary = BoundaryExternalProvider // Kind is deliberately still local.
	proxy.Provider, proxy.Region = "proxy-provider", "us"
	cloud := cloudRoute("healthy-cloud", "cloud-provider", "eu", KnownCost(0))
	policy := Policy{Mode: PolicyOfflineLocalOnly}

	_, err := (&Engine{}).Decide(context.Background(), policy, textRequest("offline", DataPublic), []Route{proxy, cloud, local})
	failure := decisionFailure(t, err)
	if !failure.Has(ReasonExternalFallbackForbidden) || !failure.Has(ReasonUnavailable) {
		t.Fatalf("wrong local-only failures: %+v", failure.Failures)
	}
	for _, item := range failure.Failures {
		if (item.RouteID == proxy.ID || item.RouteID == cloud.ID) &&
			(item.Reason != ReasonExternalFallbackForbidden || item.Action == "") {
			t.Fatalf("external fallback was not explicitly forbidden: %+v", item)
		}
	}
}

func TestCapabilityAndRegionGatesAreTyped(t *testing.T) {
	local := localRoute("text-only", KnownCost(0))
	local.Capabilities = []Capability{CapabilityTextOutput}
	requireJSON := textRequest("needs-json", DataPrivate)
	requireJSON.Capabilities = []Capability{CapabilityJSONOutput}
	_, err := (&Engine{}).Decide(context.Background(), Policy{Mode: PolicyOfflineLocalOnly}, requireJSON, []Route{local})
	if failure := decisionFailure(t, err); !failure.Has(ReasonCapabilityMismatch) || failure.Failures[0].Gate != GateCapability {
		t.Fatalf("wrong capability failure: %+v", failure.Failures)
	}

	cloud := cloudRoute("wrong-region", "approved-provider", "us", KnownCost(0))
	policy := Policy{Mode: PolicyRestrictedCloud, ApprovedProviders: []string{"approved-provider"}, ApprovedRegions: []string{"eu"}}
	_, err = (&Engine{}).Decide(context.Background(), policy, textRequest("residency", DataPublic), []Route{cloud})
	if failure := decisionFailure(t, err); !failure.Has(ReasonRegionNotApproved) || failure.Failures[0].Gate != GateProviderRegion {
		t.Fatalf("wrong region failure: %+v", failure.Failures)
	}
}

func TestConcurrentReservationsNeverExceedHardCap(t *testing.T) {
	budget := NewBudget(100)
	engine := &Engine{Budget: budget}
	policy := Policy{Mode: PolicyOfflineLocalOnly, RequireKnownCost: true}
	route := localRoute("metered-local", KnownCost(10))
	requirements := textRequest("concurrent", DataPrivate)

	type result struct {
		reservation *Reservation
		err         error
	}
	results := make(chan result, 40)
	var workers sync.WaitGroup
	for i := 0; i < 40; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			decision, err := engine.Decide(context.Background(), policy, requirements, []Route{route})
			results <- result{reservation: decision.Reservation, err: err}
		}()
	}
	workers.Wait()
	close(results)

	var reservations []*Reservation
	for result := range results {
		if result.err == nil {
			if result.reservation == nil || result.reservation.Amount() != 10 {
				t.Fatalf("successful decision has wrong reservation: %+v", result.reservation)
			}
			reservations = append(reservations, result.reservation)
			continue
		}
		failure := decisionFailure(t, result.err)
		if !failure.Has(ReasonBudgetExceeded) {
			t.Fatalf("concurrent loser has wrong failure: %+v", failure.Failures)
		}
	}
	if len(reservations) != 10 {
		t.Fatalf("successful reservations=%d, want 10", len(reservations))
	}
	if snapshot := budget.Snapshot(); snapshot.Cap != 100 || snapshot.Reserved != 100 || snapshot.Committed != 0 || snapshot.Remaining != 0 {
		t.Fatalf("hard cap invariant failed: %+v", snapshot)
	}
	for i, reservation := range reservations {
		var err error
		if i < 5 {
			err = reservation.Commit()
		} else {
			err = reservation.Release()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Committed != 50 || snapshot.Remaining != 50 {
		t.Fatalf("commit/release accounting failed: %+v", snapshot)
	}
}

func TestCancellationAndReleaseRestoreRemainingBudget(t *testing.T) {
	budget := NewBudget(50)
	engine := &Engine{Budget: budget}
	policy := Policy{Mode: PolicyOfflineLocalOnly, RequireKnownCost: true}
	route := localRoute("cancel-local", KnownCost(30))
	requirements := textRequest("cancel", DataPrivate)

	decision, err := engine.Decide(context.Background(), policy, requirements, []Route{route})
	if err != nil || decision.Reservation == nil {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := engine.Decide(cancelled, policy, requirements, []Route{route}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled decision error=%v", err)
	}
	if err := decision.Reservation.Release(); err != nil {
		t.Fatal(err)
	}
	if snapshot := budget.Snapshot(); snapshot.Remaining != 50 || snapshot.Reserved != 0 || snapshot.Committed != 0 {
		t.Fatalf("release did not restore budget: %+v", snapshot)
	}

	committed, err := engine.Decide(context.Background(), policy, requirements, []Route{route})
	if err != nil || committed.Reservation == nil {
		t.Fatal(err)
	}
	if err := committed.Reservation.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := committed.Reservation.Release(); !errors.Is(err, ErrReservationClosed) {
		t.Fatalf("closed reservation error=%v", err)
	}
	if snapshot := budget.Snapshot(); snapshot.Committed != 30 || snapshot.Remaining != 20 {
		t.Fatalf("commit accounting failed: %+v", snapshot)
	}
}

func TestUnknownCostRequiresExplicitPolicyPermission(t *testing.T) {
	route := localRoute("unknown-cost", UnknownCost())
	requirements := textRequest("unknown", DataPrivate)
	requireKnown := Policy{Mode: PolicyOfflineLocalOnly, RequireKnownCost: true}
	_, err := (&Engine{}).Decide(context.Background(), requireKnown, requirements, []Route{route})
	if failure := decisionFailure(t, err); !failure.Has(ReasonUnknownCost) || failure.Failures[0].Gate != GateBudget {
		t.Fatalf("wrong unknown-cost failure: %+v", failure.Failures)
	}

	allowed, err := (&Engine{}).Decide(context.Background(), Policy{Mode: PolicyOfflineLocalOnly}, requirements, []Route{route})
	if err != nil || allowed.Route.ID != route.ID || allowed.TotalCost.State != CostUnknown || allowed.Reservation != nil {
		t.Fatalf("explicitly permitted unknown cost was not selected: decision=%+v err=%v", allowed, err)
	}
}

func TestFallbackRecomputesPolicyAndRemainingBudget(t *testing.T) {
	local := localRoute("local-primary", KnownCost(60))
	cloud := cloudRoute("cloud-reviewed", "provider-a", "eu", KnownCost(50))
	policy := Policy{
		Mode: PolicyLocalFirst, ApprovedProviders: []string{"provider-a"}, ApprovedRegions: []string{"eu"},
		ExplicitAlternatives: []string{cloud.ID}, RequireKnownCost: true,
	}
	requirements := textRequest("fallback", DataPublic)
	requirements.PreferredRouteIDs = []string{cloud.ID}
	budget := NewBudget(100)
	engine := &Engine{Budget: budget}

	first, err := engine.Decide(context.Background(), policy, requirements, []Route{cloud, local})
	if err != nil || first.Route.ID != local.ID || first.Reservation == nil {
		t.Fatalf("local-first decision=%+v err=%v", first, err)
	}
	if err := first.Reservation.Release(); err != nil {
		t.Fatal(err)
	}
	requirements.ExcludedRouteIDs = []string{local.ID}
	fallback, err := engine.Decide(context.Background(), policy, requirements, []Route{local, cloud})
	if err != nil || fallback.Route.ID != cloud.ID || fallback.Reservation == nil || fallback.TotalCost.MicroUnits != 50 {
		t.Fatalf("recomputed fallback=%+v err=%v", fallback, err)
	}
	if err := fallback.Reservation.Commit(); err != nil {
		t.Fatal(err)
	}
	if snapshot := budget.Snapshot(); snapshot.Committed != 50 || snapshot.Remaining != 50 {
		t.Fatalf("fallback used stale budget state: %+v", snapshot)
	}
}

func TestTraceIsDeterministicAndUsesRequiredGateOrder(t *testing.T) {
	routes := []Route{
		localRoute("z-preferred", KnownCost(0)),
		localRoute("a-eligible", KnownCost(0)),
		localRoute("m-unavailable", KnownCost(0)),
		cloudRoute("x-unapproved-fallback", "provider-a", "eu", KnownCost(0)),
		localRoute("c-capability", KnownCost(0)),
	}
	routes[2].Available = false
	routes[4].Capabilities = []Capability{CapabilityJSONOutput}
	policy := Policy{Mode: PolicyLocalFirst, ApprovedProviders: []string{"provider-a"}, ApprovedRegions: []string{"eu"}}
	requirements := textRequest("trace", DataPublic)
	requirements.PreferredRouteIDs = []string{"z-preferred"}

	first, err := (&Engine{}).Decide(context.Background(), policy, requirements, routes)
	if err != nil || first.Route.ID != "z-preferred" {
		t.Fatalf("first decision=%+v err=%v", first, err)
	}
	slices.Reverse(routes)
	second, err := (&Engine{}).Decide(context.Background(), policy, requirements, routes)
	if err != nil || second.Route.ID != first.Route.ID || !reflect.DeepEqual(first.Trace, second.Trace) {
		t.Fatalf("input order changed decision trace:\n%+v\n%+v\nerr=%v", first.Trace, second.Trace, err)
	}

	gateOrder := map[Gate]int{
		GatePrivacyPermission: 0, GateCapability: 1, GateProviderRegion: 2,
		GateBudget: 3, GateAvailability: 4, GatePreference: 5,
	}
	lastRoute, lastGate := "", -1
	for _, step := range first.Trace {
		if step.RouteID != lastRoute {
			if lastRoute != "" && step.RouteID < lastRoute {
				t.Fatalf("trace route order is not deterministic: %+v", first.Trace)
			}
			lastRoute, lastGate = step.RouteID, -1
		}
		if gateOrder[step.Gate] <= lastGate {
			t.Fatalf("route %s gate order regressed at %+v", step.RouteID, step)
		}
		lastGate = gateOrder[step.Gate]
	}
	var unavailable []Gate
	for _, step := range first.Trace {
		if step.RouteID == "m-unavailable" {
			unavailable = append(unavailable, step.Gate)
		}
	}
	if !slices.Equal(unavailable, []Gate{GatePrivacyPermission, GateCapability, GateProviderRegion, GateBudget, GateAvailability}) {
		t.Fatalf("unavailable route skipped ordered budget gate: %v", unavailable)
	}
}

func TestCustomPolicySelectsOnlyAllowedCLIAndBalancedUsesPreference(t *testing.T) {
	cli := localRoute("reviewed-cli", KnownCost(0))
	cli.Kind = RouteCLI
	other := localRoute("other-local", KnownCost(0))
	custom := Policy{Mode: PolicyCustom, AllowedRouteIDs: []string{cli.ID}, RouteOrder: []string{cli.ID}}
	decision, err := (&Engine{}).Decide(context.Background(), custom, textRequest("custom", DataPrivate), []Route{other, cli})
	if err != nil || decision.Route.ID != cli.ID || decision.Route.Kind != RouteCLI {
		t.Fatalf("custom CLI decision=%+v err=%v", decision, err)
	}

	balanced := Policy{Mode: PolicyBalanced}
	requirements := textRequest("balanced", DataPrivate)
	requirements.PreferredRouteIDs = []string{other.ID}
	decision, err = (&Engine{}).Decide(context.Background(), balanced, requirements, []Route{cli, other})
	if err != nil || decision.Route.ID != other.ID {
		t.Fatalf("balanced preference decision=%+v err=%v", decision, err)
	}
}

func TestMalformedRouteAndDuplicateIDsAreRejectedBeforeBudget(t *testing.T) {
	budget := NewBudget(100)
	engine := &Engine{Budget: budget}
	policy := Policy{Mode: PolicyOfflineLocalOnly, RequireKnownCost: true}
	requirements := textRequest("validation", DataPrivate)
	invalid := localRoute("invalid", Cost{State: CostUnknown, MicroUnits: 1})
	if _, err := engine.Decide(context.Background(), policy, requirements, []Route{invalid}); err == nil {
		t.Fatal("accepted unknown cost with a numeric value")
	}
	valid := localRoute("duplicate", KnownCost(10))
	if _, err := engine.Decide(context.Background(), policy, requirements, []Route{valid, valid}); err == nil {
		t.Fatal("accepted duplicate route IDs")
	}
	if snapshot := budget.Snapshot(); snapshot.Remaining != 100 {
		t.Fatalf("invalid metadata touched budget: %+v", snapshot)
	}
}
