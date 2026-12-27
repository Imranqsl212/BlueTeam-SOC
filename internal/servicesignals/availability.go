package servicesignals

import (
	"cmp"
	"slices"
	"time"
)

type availabilityPoint struct {
	when time.Time
	id   string
	ok   bool
}

// Keep two distinct failure times from the same approved source. A
// subsequent observed success may clear an existing episode, silence may
// not. A single failure never becomes an incident by redelivery.
func lastCheck(subject string, points []availabilityPoint) (Finding, bool) {
	slices.SortFunc(points, func(a, b availabilityPoint) int { return cmp.Or(b.when.Compare(a.when), cmp.Compare(b.id, a.id)) })
	var pair []availabilityPoint
	seen := make(map[string]bool)
	for _, p := range points {
		if p.id == "" || seen[p.id] {
			continue
		}
		seen[p.id] = true
		if len(pair) > 0 && pair[len(pair)-1].when.Equal(p.when) {
			if pair[len(pair)-1].ok != p.ok {
				return Finding{}, false
			}
			continue
		}
		if len(pair) == 2 {
			break
		}
		pair = append(pair, p)
	}
	if len(pair) == 0 {
		return Finding{}, false
	}
	last := pair[0]
	f := Finding{Rule: Availability, Subject: subject, Confidence: "direct", Severity: "medium", Trigger: last.id,
		Start: last.when, End: last.when, Conclusive: true, Evidence: []string{last.id}, Count: 1}
	if last.ok {
		f.Reason = "The local application confirmed readiness again. Public availability is unknown."
		f.Next = "Review the gap with the service owner and confirm the external route separately."
		return f, true
	}
	if len(pair) != 2 || pair[1].ok || last.when.Sub(pair[1].when) > 90*time.Second {
		return Finding{}, false
	}
	f.Active = true
	f.Count = 2
	f.Start = pair[1].when
	f.Evidence = []string{pair[1].id, last.id}
	f.Reason = "Two consecutive local application checks did not confirm readiness. Public availability is unknown."
	f.Next = "Check the approved application, its readiness response and recent deployments."
	return f, true
}
