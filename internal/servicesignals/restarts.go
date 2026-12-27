package servicesignals

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

type restart struct {
	at time.Time
	id string
}

// The latest qualifying event-time window wins. An isolated subsequent
// restart, a start notice or silence cannot confirm application recovery.
func restartBurst(subject string, points []restart) (Finding, bool) {
	slices.SortFunc(points, func(a, b restart) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.id, b.id)) })
	seen := map[string]bool{}
	distinct := points[:0]
	for _, p := range points {
		if p.id != "" && !seen[p.id] {
			distinct = append(distinct, p)
			seen[p.id] = true
		}
	}
	left, from, to := 0, 0, 0
	for i, p := range distinct {
		for p.at.Sub(distinct[left].at) >= time.Minute {
			left++
		}
		if i-left+1 >= 3 {
			from, to = left, i+1
		}
	}
	if to == 0 {
		return Finding{}, false
	}
	ids := make([]string, 0, to-from)
	for _, p := range distinct[from:to] {
		ids = append(ids, p.id)
	}
	last := distinct[to-1]
	return Finding{
		Rule: ContainerRestarts, Subject: subject, Severity: "medium", Confidence: "observed",
		Start: last.at.Add(-time.Minute), End: last.at, Count: len(ids), Trigger: last.id, Evidence: ids,
		Active: true, Conclusive: true,
		Reason: fmt.Sprintf("Docker recorded %d restarts for one container in 60 seconds. The cause and current availability are unknown.", len(ids)),
		Next:   "Check the deployment timeline, health checks and restart policy with the service owner.",
	}, true
}
