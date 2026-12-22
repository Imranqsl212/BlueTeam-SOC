package investigate

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"bluesoc/internal/model"
)

type View struct {
	Events     []model.Event `json:"events"`
	Alerts     []model.Alert `json:"alerts"`
	Nodes      []Node        `json:"nodes"`
	Edges      []Edge        `json:"edges"`
	Findings   []Finding     `json:"findings"`
	Superseded bool          `json:"superseded,omitempty"`
}
type Node struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	EventID string `json:"event_id"`
}
type Edge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Reason  string `json:"reason"`
	EventID string `json:"event_id"`
}
type Finding struct {
	Claim    string   `json:"claim"`
	EventIDs []string `json:"event_ids"`
}

// proc and parent are source-issued process instance IDs. Never substitute
// a PID, a filename, an address or a parent image for a missing instance ID.
type identity struct {
	scope
	proc string
}

type observations struct {
	process Node
	parent  Node
	file    Node
	query   Node
}

func nodeFor(e model.Event) Node {
	var label string
	switch e.Kind {
	case "process_start":
		label = basename(e.Attrs["Image"])
		if label == "" && e.Product == "bluesoc-endpoint" {
			if name, _ := e.Attrs["name"].(string); name != "<unavailable>" {
				label = name
			}
		}
		if label == "" {
			label = e.Proc
		}
	case "file_create":
		label = basename(e.Attrs["path"])
	case "dns_query":
		label, _ = e.Attrs["domain"].(string)
	default:
		return Node{}
	}
	if label == "" {
		label = e.Kind
	}
	return Node{ID: "event-" + e.ID, Label: label, Kind: e.Kind, EventID: e.ID}
}

func basename(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(s, "\\", "/"))
}

// File imports can include two endpoint devices reusing an alias. Keep
// process and evidence links separate even outside authenticated Fleet.
// This does not change any persisted incident IDs.
func replayScope(e model.Event) scope {
	s := scopeOf(e)
	if e.Product == "bluesoc-endpoint" {
		s.device, _ = e.Attrs["device_id"].(string)
	}
	return s
}

// Snapshot reconstructs only events at or before the inclusive cutoff. Empty
// means the full input. An invalid cutoff fails closed. Reject it at the API
// boundary so the caller can distinguish an error from a valid empty timeline.
func Snapshot(events []model.Event, alerts []model.Alert, cutoff string) View {
	v := View{Events: []model.Event{}, Alerts: []model.Alert{}, Nodes: []Node{}, Edges: []Edge{}, Findings: []Finding{}}
	rows := ordered(events, cutoff)
	visible := visibleIndex(rows)
	for _, row := range rows {
		v.Events = append(v.Events, row.event)
	}
	matches := alertsByEvent(rows, visible, alerts)
	starts := make(map[identity]int)
	for i, row := range rows {
		e := row.event
		if visible[e.ID] < 0 {
			continue
		}
		v.Alerts = append(v.Alerts, matches[e.ID]...)
		if e.Kind == "process_start" && e.Proc != "" && e.Host != "" {
			k := identity{replayScope(e), e.Proc}
			if _, ok := starts[k]; ok {
				// Conflicting starts make this identity unsafe to join.
				starts[k] = -1
			} else {
				starts[k] = i
			}
		}
	}

	chains := make(map[int]*observations)
	for i, row := range rows {
		e := row.event
		if visible[e.ID] < 0 {
			continue
		}
		if e.Kind == "process_exit" {
			key := identity{replayScope(e), e.Proc}
			if j, ok := starts[key]; ok && j >= 0 && j < i {
				delete(starts, key)
			}
			continue
		}
		n := nodeFor(e)
		if n.ID == "" {
			continue
		}
		v.Nodes = append(v.Nodes, n)
		ref := e.Proc
		reason := "Matching process instance on this host"
		if e.Kind == "process_start" {
			chains[i] = &observations{process: n}
			ref = e.Parent
			reason = "Child records this parent process instance"
		}
		j, ok := starts[identity{replayScope(e), ref}]
		// Forward-only edges also prevent cycles on conflicting parent data.
		if !ok || j < 0 || j >= i {
			continue
		}
		chain := chains[j]
		v.Edges = append(v.Edges, Edge{From: chain.process.ID, To: n.ID, Reason: reason, EventID: e.ID})
		switch e.Kind {
		case "process_start":
			chains[i].parent = chain.process
		case "file_create":
			if chain.file.ID == "" {
				chain.file = n
			}
		case "dns_query":
			if chain.query.ID == "" {
				chain.query = n
			}
		}
	}
	// Cite the first observed artifact of each type for brevity. Every
	// additional observation remains separately inspectable in the graph.
	for i := range rows {
		c := chains[i]
		if c == nil {
			continue
		}
		if c.file.ID != "" || c.query.ID != "" || (c.parent.ID != "" && len(matches[c.process.EventID]) != 0) {
			v.Findings = append(v.Findings, c.finding())
		}
	}
	slices.SortStableFunc(v.Findings, func(a, b Finding) int { return len(b.EventIDs) - len(a.EventIDs) })
	return v
}

func (c observations) finding() Finding {
	var f Finding
	if c.parent.ID != "" {
		f.Claim = fmt.Sprintf("%q lists %q as its parent.", c.process.Label, c.parent.Label)
		f.EventIDs = append(f.EventIDs, c.parent.EventID)
	} else {
		f.Claim = fmt.Sprintf("Observed %q starting.", c.process.Label)
	}
	f.EventIDs = append(f.EventIDs, c.process.EventID)
	if c.file.ID != "" {
		f.Claim += fmt.Sprintf(" A file creation (%q) records the same process instance.", c.file.Label)
		f.EventIDs = append(f.EventIDs, c.file.EventID)
	}
	if c.query.ID != "" {
		f.Claim += fmt.Sprintf(" A DNS query (%q) records that instance. These records establish neither a completed connection nor a file transfer. Check authorized network or proxy logs for corroboration.", c.query.Label)
		f.EventIDs = append(f.EventIDs, c.query.EventID)
	}
	return f
}
