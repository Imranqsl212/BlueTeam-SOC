package analyst

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/providers/adapters"
)

type RoleReview struct {
	Role       string          `json:"role"`
	Provider   string          `json:"provider"`
	Model      string          `json:"model"`
	Conclusion string          `json:"conclusion"`
	EventIDs   []string        `json:"event_ids"`
	Verified   bool            `json:"verified"`
	Usage      adapters.Result `json:"usage"`
}

// ReviewRoles is the subset with an independent, bounded model question.
func ReviewRoles() []string {
	return []string{"triage", "investigation", "behavior", "forensics", "verification", "response"}
}

type reviewEvidence struct {
	*snapshot
	chain
	ru language
}

// Reconstruct the current focus rather than trusting prior model output,
// a stored "verified" flag, or the mere presence of an in-scope ID.
func checkedReview(req Request, report Report) (reviewEvidence, error) {
	if len(req.Question) > 2048 || !utf8.ValidString(req.Question) || strings.TrimSpace(req.Question) == "" {
		return reviewEvidence{}, ErrQuestion
	}
	s, err := newScope(req)
	if err != nil {
		return reviewEvidence{}, err
	}
	c, _ := s.focus(req)
	ru := language(strings.IndexFunc(req.Question, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0)
	want := s.observations(c, ru)
	if !report.Verified || len(want) != len(report.Findings) {
		return reviewEvidence{}, ErrProof
	}
	remaining := make(map[string][]string, len(want))
	for _, f := range want {
		remaining[f.Code] = f.EventIDs
	}
	for _, f := range report.Findings {
		if !f.Verified || !slices.Equal(remaining[f.Code], f.EventIDs) || !s.verify(f, ru) {
			return reviewEvidence{}, ErrProof
		}
		delete(remaining, f.Code)
	}
	return reviewEvidence{s, c, ru}, nil
}

type reviewTask struct {
	task    string
	choices []string
	facts   []string
}

func (e reviewEvidence) hasDigest(id string) bool {
	digest := e.byID[id].Hash
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// Only the vocabulary below leaves this package. Prompt alternatives stay
// fixed across cases. In particular the schema never forces the right answer.
func (e reviewEvidence) task(role string) reviewTask {
	q := reviewTask{facts: []string{}}
	switch role {
	case "triage", "response":
		if e.parent != "" {
			q.facts = append(q.facts, "parent_start")
		}
		if e.other != "" {
			q.facts = append(q.facts, "different_parents")
		}
		if e.file != "" {
			q.facts = append(q.facts, "file_creation")
		}
		if e.dns != "" {
			q.facts = append(q.facts, "dns_query")
		}
		if role == "triage" {
			q.task = "Pick one observed relation that deserves priority when reviewing a rule match. Pick match_only if the list is empty."
			q.choices = []string{"match_only", "parent_start", "different_parents", "file_creation", "dns_query"}
		} else {
			q.task = "Recommend one manual evidence check. Use launch_schedule for a parent start, compare_jobs for different parents, file_metadata for file creation, network_records for a DNS query, or authorization for an empty list. Never perform an action."
			q.choices = []string{"authorization", "launch_schedule", "compare_jobs", "file_metadata", "network_records"}
		}
	case "investigation":
		q.task = "Distinguish a direct parent from an unrelated prior record. Use no_prior for an empty list, time_only for a prior record alone, parent_latest for a parent at the latest preceding time, or parent_earlier for a parent before another prior record."
		q.choices = []string{"no_prior", "time_only", "parent_latest", "parent_earlier"}
		if e.prior != "" {
			q.facts = append(q.facts, "prior_record")
		}
		if e.parent != "" {
			if e.before(e.parent, e.prior) {
				q.facts = append(q.facts, "parent_before_prior")
			} else {
				q.facts = append(q.facts, "parent_at_latest_prior_time")
			}
		}
	case "behavior":
		q.task = "Classify the available comparison of launch contexts for one image. Choose different_parents only for two distinct linked parents, one_context for one linked parent, or no_context if none is linked."
		q.choices = []string{"no_context", "one_context", "different_parents"}
		if e.parent != "" {
			q.facts = append(q.facts, "linked_parent")
		}
		if e.other != "" {
			q.facts = append(q.facts, "same_image_second_parent")
		}
	case "forensics":
		q.task = "Classify the coverage of well-formed record digests. Choose complete for all present, partial for a mix or missing for all absent. A digest field does not verify file contents."
		q.choices = []string{"missing", "partial", "complete"}
		for _, id := range e.ids() {
			if e.hasDigest(id) {
				q.facts = append(q.facts, "present")
			} else {
				q.facts = append(q.facts, "absent")
			}
		}
	case "verification":
		q.task = `Check the chronological order of cited observations after the alert. Never infer transfer.
[] -> {"decision":"neither"}
["file"] -> {"decision":"file_only"}
["dns"] -> {"decision":"dns_only"}
["file","dns"] -> {"decision":"file_then_dns"}
["dns","file"] -> {"decision":"dns_then_file"}
["file_and_dns_equal_timestamps"] -> {"decision":"tied"}`
		q.choices = []string{"neither", "file_only", "dns_only", "file_then_dns", "dns_then_file", "tied"}
		if e.file != "" {
			q.facts = append(q.facts, "file")
		}
		if e.dns != "" {
			q.facts = append(q.facts, "dns")
		}
		if len(q.facts) == 2 {
			if e.before(e.dns, e.file) {
				slices.Reverse(q.facts)
			} else if !e.before(e.file, e.dns) {
				q.facts = []string{"file_and_dns_equal_timestamps"}
			}
		}
	}
	return q
}

func (q reviewTask) request(req Request) adapters.Request {
	facts, _ := json.Marshal(q.facts)
	r := adapters.Request{
		Model: req.Model, MaxTokens: 48, JSON: true,
		System: "Read-only case review. Use only the supplied observations. Return one JSON object with one key named decision.",
		Prompt: q.task + "\nAllowed decision values: " + strings.Join(q.choices, ", ") + "\nObservations: " + string(facts),
	}
	switch req.Provider {
	case "ollama", "ollama-local", "ollama-cli":
		r.Schema, _ = json.Marshal(map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"decision"},
			"properties": map[string]any{"decision": map[string]any{"type": "string", "enum": q.choices}},
		})
	}
	return r
}

func (q reviewTask) decision(text string) string {
	var compact bytes.Buffer
	if len(text) <= 128 && json.Compact(&compact, []byte(text)) == nil {
		for _, choice := range q.choices {
			if compact.String() == `{"decision":"`+choice+`"}` {
				return choice
			}
		}
	}
	return ""
}

// Validate against the case graph and timestamps, never against a model's
// explanation. Prioritization can have multiple supported answers.
func (e reviewEvidence) conclusion(role, decision string) (string, []string) {
	ru := e.ru
	alert := []string{e.alert}
	parent := []string{e.parent, e.alert}
	file := []string{e.alert, e.file}
	dns := []string{e.alert, e.dns}
	contrast := func() []string {
		return []string{e.parent, e.alert, e.chains[e.other].parent, e.other}
	}
	alone := e.parent == "" && e.file == "" && e.dns == ""
	switch role {
	case "triage":
		switch {
		case decision == "match_only" && alone:
			return ru.text("Triage starts with the rule match. No linked parent, file creation or DNS query adds context.", "Для первичного разбора есть совпадение с правилом. Связанных событий родителя, создания файла или DNS не найдено."), alert
		case decision == "parent_start" && e.parent != "":
			return ru.statement("parent").claim, parent
		case decision == "different_parents" && e.other != "":
			return ru.statement("contrast").claim, contrast()
		case decision == "file_creation" && e.file != "":
			return ru.statement("file").claim, file
		case decision == "dns_query" && e.dns != "":
			return ru.statement("dns").claim, dns
		}
	case "response":
		switch {
		case decision == "authorization" && alone:
			return nextAction("authorization", ru), alert
		case decision == "launch_schedule" && e.parent != "":
			return ru.text("Compare the parent launch time with the approved schedule for this host.", "Сверьте время запуска родителя с утверждённым расписанием этого узла."), parent
		case decision == "compare_jobs" && e.other != "":
			return ru.text("Ask the system owner whether both parent processes are expected to launch this image.", "Уточните у владельца системы, должны ли оба родителя запускать этот образ."), contrast()
		case decision == "file_metadata" && e.file != "":
			return nextAction("file", ru), file
		case decision == "network_records" && e.dns != "":
			return nextAction("network", ru), dns
		}
	case "investigation":
		switch {
		case decision == "no_prior" && e.prior == "" && e.parent == "":
			return ru.text("No earlier event in this case establishes a launch sequence.", "В деле нет более раннего события, подтверждающего последовательность запусков."), alert
		case decision == "time_only" && e.prior != "" && e.parent == "":
			return ru.text("The prior event establishes time order only. A parent link is unconfirmed.", "Предыдущее событие подтверждает порядок по времени. Родительская связь не установлена."), []string{e.prior, e.alert}
		case decision == "parent_latest" && e.parent != "" && e.at[e.parent].Equal(e.at[e.prior]):
			return ru.text("The linked parent started at the last recorded time before the alert.", "Связанный родитель запустился в последний зафиксированный момент перед оповещением."), parent
		case decision == "parent_earlier" && e.parent != "" && e.before(e.parent, e.prior):
			return ru.text("Another record falls between the parent start and the alert. The process relation identifies the parent.", "Между запуском родителя и оповещением есть ещё одна запись. Родителя определяет связь процессов."), []string{e.parent, e.prior, e.alert}
		}
	case "behavior":
		switch {
		case decision == "no_context" && e.parent == "":
			return ru.text("A comparison by parent is unavailable for this alert.", "Для этого оповещения сравнение по родителю невозможно."), alert
		case decision == "one_context" && e.parent != "" && e.other == "":
			return ru.text("One parent is linked. No same-image alert with a different verified parent was found.", "Установлен один родитель. Оповещений для того же образа с другим подтверждённым родителем не найдено."), parent
		case decision == "different_parents" && e.other != "" && e.contrast(e.alert, e.other):
			return ru.statement("contrast").claim, contrast()
		}
	case "forensics":
		ids := e.ids()
		n := 0
		for _, id := range ids {
			if e.hasDigest(id) {
				n++
			}
		}
		if (decision == "missing" && n == 0) || (decision == "partial" && n > 0 && n < len(ids)) ||
			(decision == "complete" && n == len(ids)) {
			return fmt.Sprintf(ru.text("A SHA-256 digest is recorded for %d of %d cited events. File contents were not checked.", "Для %d из %d указанных событий записана контрольная сумма SHA-256. Содержимое файлов не проверялось."), n, len(ids)), ids
		}
	case "verification":
		switch {
		case decision == "neither" && e.file == "" && e.dns == "":
			return ru.statement("limits").claim, alert
		case decision == "file_only" && e.file != "" && e.dns == "":
			return ru.text("The linked creation establishes a file event. Its contents and any transfer remain unverified.", "Есть связанная запись о создании файла. Содержимое и передача не подтверждены."), file
		case decision == "dns_only" && e.file == "" && e.dns != "":
			return ru.statement("dns_limit").claim, dns
		case e.file != "" && e.dns != "":
			limit := " " + ru.statement("dns_limit").claim
			switch {
			case decision == "file_then_dns" && e.before(e.file, e.dns):
				return ru.text("The linked file creation precedes the DNS query.", "Связанное создание файла предшествует DNS-запросу.") + limit, []string{e.alert, e.file, e.dns}
			case decision == "dns_then_file" && e.before(e.dns, e.file):
				return ru.text("The linked DNS query precedes file creation.", "Связанный DNS-запрос предшествует созданию файла.") + limit, []string{e.alert, e.dns, e.file}
			case decision == "tied" && e.at[e.file].Equal(e.at[e.dns]):
				return ru.text("The file and DNS records have equal timestamps. Their order is unresolved.", "Записи о файле и DNS имеют одинаковое время. Их порядок не установлен.") + limit, []string{e.alert, e.file, e.dns}
			}
		}
	}
	return "", nil
}

// Review makes exactly one bounded request. Only a locally checked decision,
// locally authored wording and its supporting citations may enter history.
func Review(ctx context.Context, req Request, report Report, role string, client Generator) (RoleReview, error) {
	if err := ctx.Err(); err != nil {
		return RoleReview{}, err
	}
	if client == nil || !slices.Contains(ReviewRoles(), role) || !adapters.ValidModelID(req.Model) ||
		(!slices.Contains(adapters.Kinds(), req.Provider) && req.Provider != "ollama-local" && req.Provider != "ollama-cli") {
		return RoleReview{}, adapters.ErrRequest
	}
	evidence, err := checkedReview(req, report)
	if err != nil {
		return RoleReview{}, err
	}
	task := evidence.task(role)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	input := task.request(req)
	result, err := client.Generate(ctx, input)
	if ctx.Err() != nil {
		return RoleReview{}, ctx.Err()
	}
	if err != nil {
		return RoleReview{}, err
	}
	decision := task.decision(result.Text)
	if decision == "" || result.OutputTokens < 0 || result.OutputTokens > input.MaxTokens || result.InputTokens < 0 {
		return RoleReview{}, ErrProof
	}
	result.Text = ""
	evidence, err = checkedReview(req, report)
	if err != nil {
		return RoleReview{}, err
	}
	conclusion, ids := evidence.conclusion(role, decision)
	if conclusion == "" || len(ids) == 0 || !slices.Equal(task.facts, evidence.task(role).facts) {
		return RoleReview{}, ErrProof
	}
	return RoleReview{Role: role, Provider: req.Provider, Model: req.Model, Conclusion: conclusion,
		EventIDs: ids, Verified: true, Usage: result}, nil
}
