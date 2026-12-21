// Package analyst runs read-only investigations on one already authorized
// case snapshot. It has no database, shell, response or approval capability.
// The caller must recheck authorization and snapshot freshness on disclosure.
package analyst

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
)

type Generator interface {
	Generate(context.Context, adapters.Request) (adapters.Result, error)
}

type Request struct {
	Case     model.Case
	Events   []model.Event
	Question string
	// Memory is supplied oldest first within this case and actor's scope.
	Memory   []Memory
	Model    string
	Provider string
}

type Memory struct {
	Question string   `json:"question"`
	Summary  string   `json:"summary"`
	EventIDs []string `json:"event_ids"`
}

type Role struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func Roles() []Role {
	return []Role{
		{"orchestration", "SOC orchestrator"},
		{"triage", "Alert triage"},
		{"investigation", "Case investigator"},
		{"intelligence", "Threat intelligence"},
		{"behavior", "Behavior analyst"},
		{"detection", "Detection engineer"},
		{"forensics", "Forensic analyst"},
		{"verification", "Independent verifier"},
		{"reporting", "Incident reporter"},
		{"response", "Response planner"},
	}
}

type Finding struct {
	Code     string   `json:"code"`
	Claim    string   `json:"claim"`
	Kind     string   `json:"kind"`
	Role     string   `json:"role"`
	EventIDs []string `json:"event_ids"`
	Start    string   `json:"start"`
	End      string   `json:"end"`
	Verified bool     `json:"verified"`
}

type Step struct {
	Role     string   `json:"role"`
	Action   string   `json:"action"`
	Status   string   `json:"status"`
	Detail   string   `json:"detail"`
	EventIDs []string `json:"event_ids"`
}

type Report struct {
	Summary         string          `json:"summary"`
	TechnicalReport string          `json:"technical_report"`
	ExecutiveReport string          `json:"executive_report"`
	Intent          string          `json:"intent"`
	Findings        []Finding       `json:"findings"`
	Steps           []Step          `json:"steps"`
	Roles           []Role          `json:"roles"`
	Recommendations []string        `json:"recommendations"`
	Gaps            []string        `json:"gaps"`
	Provider        string          `json:"provider"`
	Model           string          `json:"model"`
	Usage           adapters.Result `json:"usage"`
	ModelAssessment string          `json:"model_assessment,omitempty"`
	Verified        bool            `json:"verified"`
	Abstained       bool            `json:"abstained"`
	Rule            *Draft          `json:"rule,omitempty"`
}

type Draft struct {
	Basis   string   `json:"basis"`
	YAML    string   `json:"yaml"`
	Matches []string `json:"matches"`
	Removed []string `json:"removed"`
	Added   []string `json:"added"`
}

var (
	ErrScope    = errors.New("the case snapshot is incomplete, stale or outside the permitted scope")
	ErrQuestion = errors.New("provide a UTF-8 case question of 1 to 2048 bytes")
	ErrProof    = errors.New("the assessment could not be verified against the case evidence")
)

func (r *Report) step(role, action, status, detail string, ids ...string) {
	r.Steps = append(r.Steps, Step{role, action, status, detail, append([]string{}, ids...)})
}

type language bool

func (ru language) text(en, rus string) string {
	if ru {
		return rus
	}
	return en
}

func questionIntent(question string) string {
	q := strings.ToLower(question)
	match := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(q, word) {
				return true
			}
		}
		return false
	}
	switch {
	case match("transfer", "exfil", "left the", "leak", "upload", "connection", "compromis", "breach", "malicious", "evidence gap", "prove", "establish", "утеч", "переда", "отправ", "выгруз", "соединен", "компром", "доказ", "вредон", "пробел"):
		return "limits"
	case match("other host", "hosts", "which machines", "других хост", "хосты", "других машин"):
		return "hosts"
	case match("detection", "draft", "recommend a rule", "tune", "improve", "sigma", "предложи правил", "настро", "детек", "изменить правил"):
		return "detection"
	case match("rule", "why", "trigger", "matched", "почему", "сработ", "правил"):
		return "triage"
	case match("next", "respond", "plan", "action", "recommend", "далее", "дальше", "план", "делать", "реагир", "проверить"):
		return "response"
	case match("before", "prior", "preced", "раньше", "перед ", "до события"):
		return "prior"
	case match("compare", "different", "other launch", "alternative", "routine", "unusual", "отлич", "сравн", "другие запуск", "альтернатив", "штатн"):
		return "contrast"
	case match("parent", "child", "lineage", "launched", "родител", "запустил", "цепоч"):
		return "parent"
	case match("dns", "domain", "address", "network", "домен", "сеть", "сетев"):
		return "dns"
	case match("file", "artifact", "hash", "файл", "артефакт", "хеш", "хэш"):
		return "file"
	case match("summary", "summar", "incident", "report", "review", "investigat", "alert", "case", "timeline", "happened", "behavior", "process", "evidence", "расслед", "инцидент", "отч", "свод", "итог", "произош", "случил", "событ", "процесс", "разбер", "тревог", "опиши", "анализ", "хронолог", "кратко"):
		return "summary"
	default:
		return "unknown"
	}
}

// Run evaluates each role against the same immutable evidence. A model can
// classify the redacted relationships and suggest one approved next check.
// It cannot create observations, supply evidence IDs or invoke tools.
func Run(ctx context.Context, req Request, client Generator) (Report, error) {
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if strings.TrimSpace(req.Question) == "" || len(req.Question) > 2048 || !utf8.ValidString(req.Question) {
		return Report{}, ErrQuestion
	}
	scope, err := newScope(req)
	if err != nil {
		return Report{}, err
	}
	ru := language(strings.IndexFunc(req.Question, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0)
	r := Report{Roles: Roles(), Provider: "deterministic-local", Intent: questionIntent(req.Question), Gaps: []string{}, Recommendations: []string{}}
	chain, remembered := scope.focus(req)
	if remembered && r.Intent == "unknown" && len(req.Memory[len(req.Memory)-1].Question) <= 2048 && isFollowup(req.Question) {
		r.Intent = questionIntent(req.Memory[len(req.Memory)-1].Question)
	}
	if r.Intent == "unknown" && processName(scope.byID[chain.alert]) != "" && strings.Contains(strings.ToLower(req.Question), strings.ToLower(processName(scope.byID[chain.alert]))) {
		r.Intent = "summary"
	}
	detail := fmt.Sprintf("Checked %d events against one case, its source, host, user, UTC interval and explicit baseline references.", len(req.Events))
	if remembered {
		detail += " Reused the prior focus after rechecking its references."
	}
	r.step("orchestration", "scope_case", "complete", detail, chain.alert)
	facts := scope.observations(chain, ru)
	for i := range facts {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		if !scope.verify(facts[i], ru) {
			return Report{}, ErrProof
		}
		facts[i].Verified = true
	}
	r.Findings = facts
	r.Verified = len(facts) > 0
	r.step("triage", "rank_alerts", "complete", fmt.Sprintf("Reviewed %d alerts. The focus is based on the question, case memory or linked observations.", len(req.Case.Alerts)), chain.alert)
	r.step("investigation", "resolve_lineage", "complete", "Checked process identities in event-time order.", chain.ids()...)
	if chain.parent == "" {
		r.Gaps = append(r.Gaps, ru.text("A unique earlier parent start is missing.", "Нет однозначной записи о более раннем запуске родителя."))
	}
	if chain.dns != "" {
		r.step("intelligence", "inspect_dns", "limited", "A DNS query is linked. No reputation lookup was performed.", chain.dns)
	} else {
		r.step("intelligence", "inspect_dns", "limited", "No DNS query could be linked to this alert.", chain.alert)
	}
	if chain.other != "" {
		r.step("behavior", "compare_launches", "complete", "Compared the same image under two distinct parent instances.", chain.alert, chain.other)
	} else {
		r.step("behavior", "compare_launches", "limited", "No contrasting launch was established.", chain.alert)
	}
	r.Rule = scope.draft(req.Case, chain)
	if r.Rule == nil {
		r.step("detection", "preview_rule", "limited", "No safe process and parent image pair was available for a narrower rule.", chain.alert)
		r.Recommendations = append(r.Recommendations, ru.text("Check image and parent coverage before narrowing this rule.", "Проверьте наличие имён процесса и родителя перед уточнением правила."))
	} else {
		r.step("detection", "preview_rule", "complete", fmt.Sprintf("Preview only. %d matched, %d removed, %d added within this case.", len(r.Rule.Matches), len(r.Rule.Removed), len(r.Rule.Added)), r.Rule.Matches...)
		if r.Rule.Basis == "process_name" {
			r.Recommendations = append(r.Recommendations, ru.text("Use the short-name rule as a regression check. A process name alone cannot identify an executable or establish intent.", "Используйте правило по краткому имени для проверки регрессий. Имя не подтверждает подлинность файла или намерение."))
		} else {
			r.Recommendations = append(r.Recommendations, ru.text("Review the process and parent image preview against known routine launches before changing a rule.", "Сравните результат проверки процесса и родителя со штатными запусками до изменения правила."))
		}
	}
	r.step("forensics", "inspect_provenance", "complete", scope.provenance(chain), chain.ids()...)
	next := chain.defaultCheck()
	if client != nil {
		assessment, usage, err := chain.assess(ctx, client, req.Provider, req.Model, r.Intent)
		if err != nil {
			return Report{}, err
		}
		// The caller owns the event and alert slices. Rebuild the citation
		// checks after inference, just as for an independent role review.
		if _, err := checkedReview(req, r); err != nil {
			return Report{}, err
		}
		r.Usage, r.Model, r.Provider = usage, req.Model, req.Provider
		r.ModelAssessment = assessment.Pattern
		next = assessment.Check
		r.step("orchestration", "classify_relationships", "complete", "The model used relationship labels only. Its classification and proposed check passed evidence validation.", chain.ids()...)
	}
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	r.step("verification", "verify_citations", "complete", fmt.Sprintf("Verified the evidence and time range for %d claims, including their limitations.", len(r.Findings)), chain.ids()...)
	check := nextAction(next, ru)
	r.Recommendations = append([]string{check}, r.Recommendations...)
	r.compose(scope, ru)
	r.step("reporting", "summarize_case", "complete", "Prepared a technical report and an executive summary from checked findings.", chain.ids()...)
	r.step("response", "propose_review", "proposed", check, chain.ids()...)
	return r, nil
}

func isFollowup(q string) bool {
	q = strings.Trim(strings.ToLower(q), " .?!")
	switch q {
	case "and", "again", "tell me more", "explain more", "more", "go on", "repeat", "ещё", "еще", "подробнее", "повтори", "продолжай":
		return true
	}
	return false
}

func (r *Report) compose(s *snapshot, ru language) {
	claims := map[string]string{}
	var lines []string
	for _, f := range r.Findings {
		claims[f.Code] = f.Claim
		lines = append(lines, f.Claim+" ["+strings.Join(f.EventIDs, ", ")+"]")
	}
	if claims["dns_limit"] != "" {
		claims["limits"] = claims["dns_limit"]
	}
	r.TechnicalReport = strings.Join(lines, "\n")
	r.Gaps = append(r.Gaps, claims["limits"])
	var counts string
	if ru {
		counts = fmt.Sprintf("В деле оповещений — %d, событий — %d. ", len(s.alerts), len(s.events))
	} else {
		noun := func(n int, word string) string {
			if n != 1 {
				word += "s"
			}
			return fmt.Sprintf("%d %s", n, word)
		}
		counts = "The case contains " + noun(len(s.alerts), "alert") + " and " + noun(len(s.events), "event") + ". "
	}
	r.ExecutiveReport = counts + claims["triage"] + " " + claims["limits"]
	parts := []string{claims["triage"]}
	for _, key := range []string{"parent", "file", "dns", "limits"} {
		if claims[key] != "" {
			parts = append(parts, claims[key])
		}
	}
	switch r.Intent {
	case "summary":
		r.Summary = strings.Join(parts, " ")
	case "hosts":
		r.Summary = ru.text("This view covers one host. A comparison across hosts needs a separate authorized search.", "Здесь виден один хост. Для сравнения нескольких хостов нужен отдельный разрешённый поиск.")
		r.Abstained = true
	case "detection":
		r.Summary = r.Recommendations[1]
		r.Abstained = r.Rule == nil
	case "response":
		r.Summary = r.Recommendations[0]
	case "limits":
		r.Summary = claims["limits"] + " " + r.Recommendations[0]
		r.Abstained = true
	default:
		r.Summary = claims[r.Intent]
		if r.Summary == "" {
			r.Summary = ru.text("The case evidence does not establish the requested detail. Ask about the timeline, parent process, file, DNS, rule or next checks.", "Материалы дела не подтверждают запрошенную деталь. Спросите о хронологии, родительском процессе, файле, DNS, правиле или дальнейших проверках.")
			r.Abstained = true
		}
	}
}
