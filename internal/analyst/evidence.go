package analyst

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
)

type snapshot struct {
	events []model.Event
	byID   map[string]model.Event
	at     map[string]time.Time
	alerts map[string]bool
	chains map[string]*chain
	// linkedStart maps a visible child, file or DNS event to its one supported
	// process instance after alias, identity and lifetime checks.
	linkedStart map[string]string
}

type chain struct{ alert, parent, file, dns, prior, other string }

func (c chain) ids() []string {
	var ids []string
	for _, id := range []string{c.parent, c.alert, c.file, c.dns} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func newScope(req Request) (*snapshot, error) {
	c := req.Case
	start, err := time.Parse(time.RFC3339Nano, c.Start)
	end, endErr := time.Parse(time.RFC3339Nano, c.End)
	if err != nil || endErr != nil || !end.After(start) || end.Sub(start) > 5*time.Minute || c.ID == "" || c.Workspace == "" || c.Source == "" ||
		len(req.Events) == 0 || len(req.Events) > 2000 || len(req.Events) != len(c.EventIDs) || len(c.Alerts) == 0 || len(c.Alerts) > 2000 {
		return nil, ErrScope
	}
	s := &snapshot{byID: map[string]model.Event{}, at: map[string]time.Time{}, alerts: map[string]bool{}, chains: map[string]*chain{}}
	// A behavior alert may deliberately bind earlier baseline records to
	// the case. Only explicit, server-owned evidence references may extend
	// its lower time bound, and the alert itself stays inside the bucket.
	// Store the last citing alert's one-based position. A baseline may
	// support several alerts, but one alert cannot cite it twice.
	history := map[string]int{}
	alertIDs := map[string]bool{}
	for i, a := range c.Alerts {
		if len(a.EvidenceIDs) > len(req.Events) || alertIDs[a.ID] {
			return nil, ErrScope
		}
		if a.ID != "" {
			alertIDs[a.ID] = true
		}
		for _, id := range a.EvidenceIDs {
			if history[id] == i+1 {
				return nil, ErrScope
			}
			history[id] = i + 1
		}
	}
	var device string
	for _, e := range req.Events {
		at, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || (at.Before(start) && history[e.ID] == 0) || !at.Before(end) || e.ID == "" || len(e.ID) > 512 || strings.IndexFunc(e.ID, unicode.IsControl) >= 0 || s.byID[e.ID].ID != "" ||
			e.Workspace != c.Workspace || e.Source != c.Source || e.Host != c.Host || e.User != c.User {
			return nil, ErrScope
		}
		if e.Source == "authenticated-endpoint" {
			id, _ := e.Attrs["device_id"].(string)
			if e.Product != "bluesoc-endpoint" || id == "" || (device != "" && device != id) {
				return nil, ErrScope
			}
			device = id
		}
		s.byID[e.ID], s.at[e.ID] = e, at
	}
	seen := map[string]bool{}
	for _, id := range c.EventIDs {
		if seen[id] || s.byID[id].ID == "" {
			return nil, ErrScope
		}
		seen[id] = true
	}
	for _, a := range c.Alerts {
		if !seen[a.EventID] || s.alerts[a.EventID] || s.at[a.EventID].Before(start) {
			return nil, ErrScope
		}
		for _, ref := range a.EvidenceIDs {
			if !seen[ref] || s.at[ref].After(s.at[a.EventID]) {
				return nil, ErrScope
			}
		}
		s.alerts[a.EventID] = true
		s.chains[a.EventID] = &chain{alert: a.EventID}
	}
	view := investigate.Snapshot(req.Events, c.Alerts, "")
	if len(view.Alerts) != len(c.Alerts) {
		// Replay can withhold a multi-record alert whose references belong
		// to another device. A report must honor the same evidence boundary.
		return nil, ErrScope
	}
	s.linkedStart = make(map[string]string, len(view.Edges))
	s.events = view.Events
	var previous, earlier string
	for _, event := range s.events {
		if previous != "" && s.before(previous, event.ID) {
			earlier = previous
		}
		if c := s.chains[event.ID]; c != nil {
			c.prior = earlier
		}
		previous = event.ID
	}
	nodes := map[string]string{}
	for _, n := range view.Nodes {
		nodes[n.ID] = n.EventID
	}
	for _, edge := range view.Edges {
		from, to := nodes[edge.From], nodes[edge.To]
		if !s.before(from, to) {
			continue
		}
		s.linkedStart[to] = from
		kind := s.byID[to].Kind
		if c := s.chains[to]; c != nil && kind == "process_start" {
			c.parent = from
		}
		if c := s.chains[from]; c != nil {
			switch kind {
			case "file_create":
				if c.file == "" {
					c.file = to
				}
			case "dns_query":
				if c.dns == "" {
					c.dns = to
				}
			}
		}
	}
	return s, nil
}

func (s *snapshot) before(a, b string) bool { return s.at[a].Before(s.at[b]) }

func (s *snapshot) focus(req Request) (chain, bool) {
	tokens := strings.FieldsFunc(req.Question, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("?!,;()[]", r) })
	var prior []string
	if n := len(req.Memory); n > 0 {
		m := req.Memory[n-1]
		if len(m.EventIDs) > 0 && len(m.EventIDs) <= 2000 {
			prior = m.EventIDs
			for _, id := range prior {
				if s.byID[id].ID == "" {
					prior = nil
					break
				}
			}
		}
	}
	score, best, remembered := -1, chain{}, false
	for _, e := range s.events {
		c := s.chains[e.ID]
		if c == nil {
			continue
		}
		n := 0
		if c.parent != "" {
			n++
		}
		if c.file != "" {
			n += 2
		}
		if c.dns != "" {
			n += 2
		}
		memory := slices.Contains(prior, e.ID)
		switch {
		case slices.Contains(tokens, e.ID):
			n += 50
			memory = false
		case slices.ContainsFunc(c.ids(), func(id string) bool { return slices.Contains(tokens, id) }):
			n += 30
			memory = false
		case memory:
			n += 10
		}
		if n > score {
			score, best, remembered = n, *c, memory
		}
	}
	for _, e := range s.events {
		if s.contrast(best.alert, e.ID) {
			best.other = e.ID
			break
		}
	}
	return best, remembered
}

func image(e model.Event) string {
	name, _ := e.Attrs["Image"].(string)
	return name
}

func processName(e model.Event) string {
	if e.Kind != "process_start" {
		return ""
	}
	name := image(e)
	if name == "" {
		name, _ = e.Attrs["name"].(string)
	}
	name = name[strings.LastIndexAny(name, "/\\")+1:]
	if !filename.MatchString(name) {
		return ""
	}
	return name
}

func (s *snapshot) contrast(focus, other string) bool {
	a, b := s.chains[focus], s.chains[other]
	return a != nil && b != nil && a.parent != "" && b.parent != "" && a.parent != b.parent &&
		image(s.byID[focus]) != "" && strings.EqualFold(image(s.byID[focus]), image(s.byID[other]))
}

func (s *snapshot) provenance(c chain) string {
	n := 0
	for _, id := range c.ids() {
		if hash, err := hex.DecodeString(s.byID[id].Hash); err == nil && len(hash) == 32 {
			n++
		}
	}
	return fmt.Sprintf("%d of %d referenced records carry a SHA-256 digest. Original file contents were not inspected.", n, len(c.ids()))
}

type statement struct{ kind, role, claim string }

func (ru language) statement(code string) statement {
	switch code {
	case "triage":
		return statement{"observation", "triage", ru.text("The cited event matched the case rule revision.", "Указанное событие соответствует версии правила этого дела.")}
	case "parent":
		return statement{"observation", "investigation", ru.text("The alerted process identifies an earlier parent instance on this host.", "В событии указан ранее запущенный родительский процесс на том же хосте.")}
	case "prior":
		return statement{"observation", "investigation", ru.text("The first cited record immediately precedes the alert in event time.", "Первая из указанных записей непосредственно предшествует оповещению по времени события.")}
	case "file":
		return statement{"observation", "forensics", ru.text("A later file creation references the same process instance.", "Более поздняя запись о создании файла указывает на тот же экземпляр процесса.")}
	case "dns":
		return statement{"observation", "intelligence", ru.text("A later DNS query references the same process instance.", "Более поздний DNS-запрос связан с тем же экземпляром процесса.")}
	case "contrast":
		return statement{"hypothesis", "behavior", ru.text("The same image also triggered an alert under a different parent. A scheduled task is one possible explanation to check.", "Тот же образ вызвал оповещение с другим родителем. Одна из версий для проверки — плановое задание.")}
	case "limits":
		return statement{"limitation", "verification", ru.text("A rule match alone cannot establish compromise or a transfer of file contents.", "Само совпадение с правилом не доказывает компрометацию или передачу содержимого файла.")}
	case "dns_limit":
		return statement{"limitation", "verification", ru.text("A DNS query does not establish a completed connection, file transfer or compromise.", "DNS-запрос не доказывает установление соединения, передачу файла или компрометацию.")}
	}
	return statement{}
}

func (s *snapshot) finding(code string, ru language, ids ...string) Finding {
	st := ru.statement(code)
	firstEvent := s.byID[ids[0]]
	if name := processName(firstEvent); name != "" {
		switch code {
		case "triage":
			st.claim = fmt.Sprintf(ru.text("The recorded start of %q at %s matched the case rule revision.", "Запуск процесса %q в %s совпал с правилом этого дела."), name, s.at[firstEvent.ID].UTC().Format("15:04:05 UTC"))
		case "parent":
			st.claim = fmt.Sprintf(ru.text("The alerted process names the earlier %q instance as its parent.", "В событии указан ранее запущенный родительский процесс %q."), name)
		case "prior":
			st.claim = fmt.Sprintf(ru.text("The preceding event records %q starting at %s.", "Предшествующая запись показывает запуск %q в %s."), name, s.at[firstEvent.ID].UTC().Format("15:04:05 UTC"))
		}
	}
	first, last := s.at[ids[0]], s.at[ids[0]]
	for _, id := range ids {
		if s.at[id].Before(first) {
			first = s.at[id]
		}
		if s.at[id].After(last) {
			last = s.at[id]
		}
	}
	return Finding{Code: code, Kind: st.kind, Role: st.role, Claim: st.claim, EventIDs: ids,
		Start: first.UTC().Format(time.RFC3339Nano), End: last.UTC().Format(time.RFC3339Nano)}
}

func (s *snapshot) observations(c chain, ru language) []Finding {
	f := []Finding{s.finding("triage", ru, c.alert)}
	if c.prior != "" {
		f = append(f, s.finding("prior", ru, c.prior, c.alert))
	}
	if c.parent != "" {
		f = append(f, s.finding("parent", ru, c.parent, c.alert))
	}
	if c.file != "" {
		f = append(f, s.finding("file", ru, c.alert, c.file))
	}
	if c.dns != "" {
		f = append(f, s.finding("dns", ru, c.alert, c.dns))
	}
	if c.other != "" {
		f = append(f, s.finding("contrast", ru, c.parent, c.alert, s.chains[c.other].parent, c.other))
	}
	if c.dns != "" {
		f = append(f, s.finding("dns_limit", ru, c.alert, c.dns))
	} else {
		f = append(f, s.finding("limits", ru, c.alert))
	}
	return f
}

// Verify independently resolves raw event relationships. An in-scope event
// ID is insufficient. Wording, role, kind, time span and links must agree.
func Verify(req Request, f Finding) bool {
	s, err := newScope(req)
	if err != nil {
		return false
	}
	return s.verify(f, false) || s.verify(f, true)
}

func (s *snapshot) verify(f Finding, ru language) bool {
	ids := f.EventIDs
	if len(ids) < 1 || len(ids) > 4 {
		return false
	}
	for _, id := range ids {
		if s.byID[id].ID == "" {
			return false
		}
	}
	expected := s.finding(f.Code, ru, ids...)
	if f.Claim != expected.Claim || f.Role != expected.Role || f.Kind != expected.Kind || f.Start != expected.Start || f.End != expected.End {
		return false
	}
	switch f.Code {
	case "triage", "limits":
		return len(ids) == 1 && s.alerts[ids[0]]
	case "prior":
		if len(ids) != 2 || !s.alerts[ids[1]] || !s.before(ids[0], ids[1]) {
			return false
		}
		for _, e := range s.events {
			if s.before(ids[0], e.ID) && s.before(e.ID, ids[1]) {
				return false
			}
		}
		return true
	case "parent":
		return len(ids) == 2 && s.alerts[ids[1]] && s.link(ids[0], ids[1], "process_start")
	case "file":
		return len(ids) == 2 && s.alerts[ids[0]] && s.link(ids[0], ids[1], "file_create")
	case "dns", "dns_limit":
		return len(ids) == 2 && s.alerts[ids[0]] && s.link(ids[0], ids[1], "dns_query")
	case "contrast":
		return len(ids) == 4 && ids[0] != ids[2] && s.contrast(ids[1], ids[3]) &&
			s.link(ids[0], ids[1], "process_start") && s.link(ids[2], ids[3], "process_start")
	}
	return false
}

func (s *snapshot) link(first, second, kind string) bool {
	a, b := s.byID[first], s.byID[second]
	if a.Kind != "process_start" || b.Kind != kind || a.Host == "" || a.Proc == "" || !s.before(first, second) {
		return false
	}
	ref := b.Proc
	if kind == "process_start" {
		ref = b.Parent
	}
	// Re-check the raw reference even for a graph edge. A matching process
	// identifier alone is insufficient after exit or alias reuse. Replay
	// excludes ambiguous starts within the device's actual scope.
	return a.Proc == ref && s.linkedStart[second] == first
}
