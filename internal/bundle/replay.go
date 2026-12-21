package bundle

import (
	"slices"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

// Check the actual replay projection before returning bytes. Event order,
// kind and the one-to-one process mapping preserve lifetime boundaries on
// rewind. Compare links and citations without comparing private display text.
func preservesReplay(original, clean []model.Event, triggers []model.Alert, ids map[string]string) bool {
	mapped := make([]model.Alert, len(triggers))
	for i, a := range triggers {
		mapped[i].EventID = ids[a.EventID]
	}
	left := investigate.Snapshot(original, triggers, "")
	right := investigate.Snapshot(clean, mapped, "")
	sameID := func(a, b string) bool { return ids[a] == b }
	if !slices.EqualFunc(left.Events, right.Events, func(a, b model.Event) bool {
		return sameID(a.ID, b.ID) && a.TS == b.TS && a.Kind == b.Kind
	}) || len(left.Nodes) != len(right.Nodes) {
		return false
	}
	nodes := make(map[string]string, len(left.Nodes))
	for i, a := range left.Nodes {
		b := right.Nodes[i]
		if a.Kind != b.Kind || !sameID(a.EventID, b.EventID) {
			return false
		}
		nodes[a.ID] = b.ID
	}
	return slices.EqualFunc(left.Edges, right.Edges, func(a, b investigate.Edge) bool {
		return nodes[a.From] == b.From && nodes[a.To] == b.To && a.Reason == b.Reason && sameID(a.EventID, b.EventID)
	}) && slices.EqualFunc(left.Findings, right.Findings, func(a, b investigate.Finding) bool {
		return slices.EqualFunc(a.EventIDs, b.EventIDs, sameID)
	})
}
