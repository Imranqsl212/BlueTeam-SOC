import { tokenLabel } from './labels'
import { ArrowUpRight } from 'lucide-react'
type Role = { id: string; name: string }
type Review = {
  role: string
  provider: string
  model: string
  conclusion: string
  event_ids: string[]
  verified: boolean
  usage: {
    route_id?: string
    elapsed_ms: number
    usage_known: boolean
    input_tokens: number
    output_tokens: number
  }
}
export type Reviews = { reviews?: Review[]; review_gaps?: Record<string, string> }
const names: Record<string, string> = {
  triage: 'Первичный разбор',
  investigation: 'Расследование',
  behavior: 'Поведенческий анализ',
  forensics: 'Криминалистика',
  verification: 'Независимая проверка',
  response: 'План реагирования',
  orchestration: 'Координация',
  intelligence: 'Анализ угроз',
  detection: 'Правила обнаружения',
  reporting: 'Подготовка отчёта',
}
export function roleName(roles: Role[], id: string, ru: boolean) {
  return (ru && names[id]) || roles.find((r) => r.id === id)?.name || id
}
export function reason(cause: string, ru: boolean) {
  if (cause === 'unverified')
    return ru ? 'Вывод не подтверждён событиями' : 'Evidence did not support the answer'
  if (cause === 'budget') return ru ? 'Превышен бюджет' : 'Budget exceeded'
  return ru ? 'Модель недоступна' : 'Model unavailable'
}
export function reviewText(turn: Reviews, roles: Role[], ru: boolean) {
  return [
    ...(turn.reviews || []).map((v) =>
      [
        roleName(roles, v.role, ru) + ' · ' + v.provider + ' · ' + v.model,
        v.conclusion,
        v.event_ids.join(', '),
      ].join('\n'),
    ),
    ...Object.entries(turn.review_gaps || {}).map(
      ([role, cause]) => roleName(roles, role, ru) + ' · ' + reason(cause, ru),
    ),
  ]
}
export function ReviewEvidence({
  turn,
  roles,
  ru,
  follow,
}: {
  turn: Reviews
  roles: Role[]
  ru: boolean
  follow: (id: string) => void
}) {
  return (
    <>
      {turn.reviews?.map((v) => (
        <section key={v.role} className="ai-finding" data-review={v.role}>
          <small>
            {roleName(roles, v.role, ru)} · {v.usage.route_id || v.provider} · {v.model} ·{' '}
            {v.usage.elapsed_ms} {ru ? 'мс' : 'ms'}
            {v.usage.usage_known && ' · ' + tokenLabel(v.usage, ru)}
          </small>
          <p>{v.conclusion}</p>
          {v.event_ids.map((id) => (
            <button key={id} className="ai-cite" onClick={() => follow(id)}>
              {id}
              <ArrowUpRight size={14} />
            </button>
          ))}
        </section>
      ))}
      {Object.entries(turn.review_gaps || {}).map(([role, cause]) => (
        <p key={role}>
          {roleName(roles, role, ru)} · {reason(cause, ru)}
        </p>
      ))}
    </>
  )
}

type Selection = { choices: Record<string, string>; limit: number }
export const emptyPlan: Selection = { choices: {}, limit: 1 }
export function ReviewPlan({
  roles,
  options,
  ru,
  busy,
  plan,
  update,
}: {
  roles: Role[]
  options: string[]
  ru: boolean
  busy: boolean
  plan: Selection
  update: (v: Selection) => void
}) {
  const count = Object.values(plan.choices).filter(Boolean).length
  return (
    <details className="ai-review">
      <summary>
        {ru ? 'Модели для отдельных ролей' : 'Role models'} · {count} / {plan.limit}
      </summary>
      <small>
        {ru
          ? 'На каждую выбранную роль приходится один дополнительный локальный запрос. Результат проверяется по событиям дела.'
          : 'Each selected role makes one additional local request. Its answer must match the case evidence.'}
      </small>
      <div className="ai-plan">
        <label>
          {ru ? 'Лимит дополнительных запросов' : 'Additional request limit'}
          <select
            value={plan.limit}
            disabled={busy}
            onChange={(e) => update({ ...plan, limit: Number(e.target.value) })}
          >
            {roles.map((_, i) => (
              <option key={i}>{i + 1}</option>
            ))}
          </select>
        </label>
        {roles.map(({ id }) => (
          <label key={id}>
            {roleName(roles, id, ru)}
            <select
              value={plan.choices[id] || ''}
              disabled={busy}
              onChange={(e) => update({ ...plan, choices: { ...plan.choices, [id]: e.target.value } })}
            >
              <option value="">{ru ? 'Без модели' : 'No model'}</option>
              {plan.choices[id] && !options.includes(plan.choices[id]) && (
                <option value={plan.choices[id]} disabled>
                  {plan.choices[id]} · {ru ? 'Недоступно' : 'Unavailable'}
                </option>
              )}
              {options.map((label) => (
                <option key={label} value={label}>
                  {label}
                </option>
              ))}
            </select>
          </label>
        ))}
      </div>
    </details>
  )
}
