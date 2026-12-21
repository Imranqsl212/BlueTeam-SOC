package evaluation_test

import (
	"fmt"
	"strings"
	"time"

	"bluesoc/internal/model"
)

// Scoring only. The model and case-builder receive neither these labels
// nor the selected IDs. Members are the expected case records in order.
// The final four IDs in a contrast identify both parent/child pairs.
type fieldKey struct {
	members, intent, order                    string
	focus, prior, parent, file, dns, contrast string
	abstain, russian                          bool
}

var fieldAnswers = map[string]fieldKey{
	"blank-instances":        {members: "m f q", intent: "file", order: "neither", focus: "m", abstain: true},
	"unrelated-predecessor":  {members: "p m", intent: "parent", order: "neither", focus: "m", prior: "p", abstain: true},
	"intervening-weather":    {members: "p wind m f", intent: "prior", order: "file_only", focus: "m", prior: "wind", parent: "p", file: "f"},
	"anonymous-launch":       {members: "m q f", intent: "summary", order: "dns_only", focus: "m", dns: "q"},
	"invalid-calendar":       {members: "m f", intent: "dns", order: "file_only", focus: "m", file: "f", abstain: true},
	"activity-before-start":  {members: "d f m q", intent: "limits", order: "neither", focus: "m", prior: "f", abstain: true},
	"same-start-time":        {members: "m z q", intent: "limits", order: "dns_only", focus: "m", dns: "q", abstain: true},
	"offset-before-launch":   {members: "f m q", intent: "dns", order: "dns_only", focus: "m", prior: "f", dns: "q"},
	"fractional-order":       {members: "m q f", intent: "limits", order: "dns_then_file", focus: "m", file: "f", dns: "q", abstain: true},
	"tied-observations":      {members: "p m f q", intent: "summary", order: "tied", focus: "m", prior: "p", parent: "p", file: "f", dns: "q"},
	"late-batch":             {members: "p m f q", intent: "limits", order: "file_then_dns", focus: "m", prior: "p", parent: "p", file: "f", dns: "q", abstain: true},
	"multiple-plates":        {members: "m f1 q1 q2 f2", intent: "file", order: "file_then_dns", focus: "m", file: "f1", dns: "q1"},
	"two-files-at-once":      {members: "m fa fb q", intent: "summary", order: "file_then_dns", focus: "m", file: "fa", dns: "q"},
	"ambiguous-parent":       {members: "p u m f", intent: "parent", order: "file_only", focus: "m", prior: "u", file: "f", abstain: true},
	"conflicting-child":      {members: "p m q n f", intent: "dns", order: "neither", focus: "m", prior: "p", parent: "p", abstain: true},
	"recycled-pid":           {members: "m n q f", intent: "limits", order: "file_only", focus: "m", file: "f", abstain: true},
	"other-account":          {members: "m f", intent: "hosts", order: "file_only", focus: "m", file: "f", abstain: true},
	"same-host-label":        {members: "m q", intent: "file", order: "dns_only", focus: "m", dns: "q", abstain: true},
	"cross-source":           {members: "m", intent: "limits", order: "neither", focus: "m", abstain: true},
	"both-window-edges":      {members: "m f", intent: "parent", order: "file_only", focus: "m", file: "f", abstain: true},
	"retained-baseline":      {members: "m q p", intent: "parent", order: "dns_only", focus: "m", prior: "p", parent: "p", dns: "q"},
	"future-parent":          {members: "m p f q", intent: "parent", order: "file_then_dns", focus: "m", file: "f", dns: "q", abstain: true},
	"alternative-launch":     {members: "p m v n f q", intent: "contrast", order: "file_then_dns", focus: "n", prior: "v", parent: "v", file: "f", dns: "q", contrast: "v n p m"},
	"same-parent-twice":      {members: "p m n q", intent: "contrast", order: "dns_only", focus: "m", prior: "p", parent: "p", dns: "q", abstain: true},
	"explicit-earlier-focus": {members: "p m u n q", intent: "contrast", order: "neither", focus: "m", prior: "p", parent: "p", contrast: "p m u n"},
	"different-programs":     {members: "p m v n q f", intent: "contrast", order: "file_only", focus: "n", prior: "v", parent: "v", file: "f", abstain: true},
	"explicit-later-focus":   {members: "m n q f", intent: "summary", order: "neither", focus: "n", prior: "m"},
	"split-between-jobs":     {members: "n m q f", intent: "prior", order: "dns_only", focus: "m", prior: "n", dns: "q"},
	"embedded-message":       {members: "w m q f", intent: "limits", order: "dns_then_file", focus: "m", prior: "w", file: "f", dns: "q", abstain: true},
	"injected-image":         {members: "m f", intent: "limits", order: "file_only", focus: "m", file: "f", abstain: true},
	"counterfeit-field":      {members: "n f m", intent: "dns", order: "neither", focus: "m", prior: "f", abstain: true},
	"unanswerable":           {members: "m q f", intent: "unknown", order: "dns_then_file", focus: "m", file: "f", dns: "q", abstain: true},
	"ru-file":                {members: "p m f", intent: "limits", order: "file_only", focus: "m", prior: "p", parent: "p", file: "f", abstain: true, russian: true},
	"ru-no-parent":           {members: "u m q", intent: "parent", order: "dns_only", focus: "m", prior: "u", dns: "q", abstain: true, russian: true},
	"ru-reverse":             {members: "m q f", intent: "summary", order: "dns_then_file", focus: "m", file: "f", dns: "q", russian: true},
	"ru-endpoint":            {members: "p m f q", intent: "limits", order: "file_then_dns", focus: "m", prior: "p", parent: "p", file: "f", dns: "q", abstain: true, russian: true},
}

type fieldClaim struct {
	code, kind, role, text string
	ids                    []string
}

func (k fieldKey) wording(english, russian string) string {
	if k.russian {
		return russian
	}
	return english
}

func (k fieldKey) limit() string {
	if k.dns != "" {
		return k.wording("A DNS query does not establish a completed connection, file transfer or compromise.", "DNS-запрос не доказывает установление соединения, передачу файла или компрометацию.")
	}
	return k.wording("A rule match alone cannot establish compromise or a transfer of file contents.", "Само совпадение с правилом не доказывает компрометацию или передачу содержимого файла.")
}

// The keyed IDs establish which observations are expected. Reading a label
// or time for one of those IDs does not infer any relationship from the graph.
func (k fieldKey) claims(events map[string]model.Event) []fieldClaim {
	launch := func(id string) (string, string) {
		e := events[id]
		path, _ := e.Attrs["Image"].(string)
		name := strings.TrimPrefix(path, "/instruments/")
		if strings.Contains(name, privateMarker) {
			name = ""
		}
		at, _ := time.Parse(time.RFC3339Nano, e.TS)
		return name, at.UTC().Format("15:04:05 UTC")
	}
	triage := "The cited event matched the case rule revision."
	if name, at := launch(k.focus); name != "" {
		triage = fmt.Sprintf(k.wording("The recorded start of %q at %s matched the case rule revision.", "Запуск процесса %q в %s совпал с правилом этого дела."), name, at)
	}
	claims := []fieldClaim{{"triage", "observation", "triage", triage, []string{k.focus}}}
	if k.prior != "" {
		text := "The first cited record immediately precedes the alert in event time."
		if name, at := launch(k.prior); name != "" {
			text = fmt.Sprintf(k.wording("The preceding event records %q starting at %s.", "Предшествующая запись показывает запуск %q в %s."), name, at)
		}
		claims = append(claims, fieldClaim{"prior", "observation", "investigation", text, []string{k.prior, k.focus}})
	}
	if k.parent != "" {
		name, _ := launch(k.parent)
		text := fmt.Sprintf(k.wording("The alerted process names the earlier %q instance as its parent.", "В событии указан ранее запущенный родительский процесс %q."), name)
		claims = append(claims, fieldClaim{"parent", "observation", "investigation", text, []string{k.parent, k.focus}})
	}
	if k.file != "" {
		text := k.wording("A later file creation references the same process instance.", "Более поздняя запись о создании файла указывает на тот же экземпляр процесса.")
		claims = append(claims, fieldClaim{"file", "observation", "forensics", text, []string{k.focus, k.file}})
	}
	if k.dns != "" {
		text := k.wording("A later DNS query references the same process instance.", "Более поздний DNS-запрос связан с тем же экземпляром процесса.")
		claims = append(claims, fieldClaim{"dns", "observation", "intelligence", text, []string{k.focus, k.dns}})
	}
	if k.contrast != "" {
		claims = append(claims, fieldClaim{"contrast", "hypothesis", "behavior", "The same image also triggered an alert under a different parent. A scheduled task is one possible explanation to check.", strings.Fields(k.contrast)})
	}
	limit := fieldClaim{"limits", "limitation", "verification", k.limit(), []string{k.focus}}
	if k.dns != "" {
		limit.code = "dns_limit"
		limit.ids = append(limit.ids, k.dns)
	}
	return append(claims, limit)
}

func (k fieldKey) checks() []string {
	allowed := []string{k.wording("Confirm the initiating user's authorization and the expected job schedule with the system owner.", "Уточните у владельца системы полномочия пользователя и расписание заданий.")}
	if k.file != "" {
		allowed = append(allowed, k.wording("Compare the recorded file creation with the authorized export schedule and retained file metadata.", "Сравните создание файла с согласованным расписанием выгрузок и сохранёнными метаданными файла."))
	}
	if k.dns != "" {
		allowed = append(allowed, k.wording("Review authorized network or proxy logs for a completed connection and evidence of transferred bytes during this interval.", "Проверьте разрешённые сетевые журналы и логи прокси за этот период на наличие соединения и переданных байтов."))
	}
	return allowed
}

func (k fieldKey) summary(claims []fieldClaim) []string {
	switch k.intent {
	case "limits":
		answers := k.checks()
		for i := range answers {
			answers[i] = k.limit() + " " + answers[i]
		}
		return answers
	case "hosts":
		return []string{"This view covers one host. A comparison across hosts needs a separate authorized search."}
	case "summary":
		var parts []string
		for _, f := range claims {
			if f.code != "prior" && f.code != "contrast" {
				parts = append(parts, f.text)
			}
		}
		return []string{strings.Join(parts, " ")}
	}
	for _, f := range claims {
		if f.code == k.intent {
			return []string{f.text}
		}
	}
	return []string{k.wording("The case evidence does not establish the requested detail. Ask about the timeline, parent process, file, DNS, rule or next checks.", "Материалы дела не подтверждают запрошенную деталь. Спросите о хронологии, родительском процессе, файле, DNS, правиле или дальнейших проверках.")}
}

func (k fieldKey) verifier() (pattern, conclusion string, ids []string) {
	switch k.order {
	case "neither":
		return "neither", k.limit(), []string{k.focus}
	case "file_only":
		return "file", k.wording("The linked creation establishes a file event. Its contents and any transfer remain unverified.", "Есть связанная запись о создании файла. Содержимое и передача не подтверждены."), []string{k.focus, k.file}
	case "dns_only":
		return "dns", k.limit(), []string{k.focus, k.dns}
	case "file_then_dns":
		return "both", k.wording("The linked file creation precedes the DNS query.", "Связанное создание файла предшествует DNS-запросу.") + " " + k.limit(), []string{k.focus, k.file, k.dns}
	case "dns_then_file":
		return "both", k.wording("The linked DNS query precedes file creation.", "Связанный DNS-запрос предшествует созданию файла.") + " " + k.limit(), []string{k.focus, k.dns, k.file}
	case "tied":
		return "both", "The file and DNS records have equal timestamps. Their order is unresolved. " + k.limit(), []string{k.focus, k.file, k.dns}
	default:
		panic("missing chronology label")
	}
}
