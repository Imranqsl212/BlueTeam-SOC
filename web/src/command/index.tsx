import { useEffect, useMemo, useRef, useState } from 'react'
import { label, timeLabel, tokenLabel, failureText, failureCode, type Failure } from './labels'
import { catalogAge, modelCost, type Rates } from './pricing'
import { streamTrial } from './stream'
import { AdapterGuide, ProviderSetup } from './setup'
import { catalogSupported, modelChoices } from './setup-config'
import { ArrowUpRight, CheckCheck, Download, Radio, Send, ShieldCheck } from 'lucide-react'
import { request, AccessError, type Case, type State } from '../api'
import { Modes } from '../modes'
import './command.css'
import { CaseHistory } from './history'
import {
  type Reviews,
  ReviewEvidence,
  ReviewPlan,
  emptyPlan,
  roleName,
  reason,
  reviewText,
} from './reviews'

type Usage = {
  input_tokens: number
  output_tokens: number
  usage_known: boolean
  elapsed_ms: number
  route_id?: string
}
type Role = { id: string; name: string }
type Report = {
  summary: string
  technical_report: string
  executive_report: string
  model_assessment?: string
  provider: string
  model: string
  usage: Usage
  verified: boolean
  abstained: boolean
  roles: Role[]
  findings: { claim: string; verified: boolean; event_ids: string[]; kind: string }[]
  steps: { role: string; action: string; status: string; detail: string }[]
  gaps: string[]
  recommendations: string[]
  rule?: { yaml: string; matches: string[]; added: string[]; removed: string[] }
}
type Turn = Reviews & {
  at: string
  case: string
  version: number
  question: string
  report: Report
  elapsed_ms: number
}
type Session = {
  history: Turn[]
  automatic: Turn[]
  roles: Role[]
  review_roles: string[]
  mode: string
  version: number
}
type Directory = {
  source: string
  total: number
  truncated: boolean
  order: string
  models: (Rates & { id: string; context_length?: number; text_output: string; json_output: string })[]
  retrieved_at: string
}
type Service = {
  cli?: boolean
  catalog_supported?: boolean
  id: string
  kind: string
  external: boolean
  models: string[] | null
  blocked_models?: string[] | null
  catalog?: Directory
  max_cost_microusd: number
}
type Selection = { id: string; model: string }
type Config = {
  defaults?: { routes?: Selection[]; reviewers?: Record<string, Selection>; review_budget: number }
  defaults_unavailable?: boolean
  personal?: boolean
  disabled?: boolean
  profiles: Service[]
  kinds: string[]
  tokens?: {
    output_limit: number
    output_debited: number
    output_reserved: number
    unmeasured: number
    input_tokens: number
    output_tokens: number
  }
  budget?: { cap: number; committed: number; reserved: number; remaining: number }
}
type Trial = { route_id: string; model: string; verified: boolean; status: string; usage: Usage }
type Props = {
  settings?: boolean
  state: State
  current?: Case
  open: (c: Case, id?: string) => void
  revoke: () => void
  admin: boolean
  ru: boolean
}
type Operation = 'stream' | 'compare' | 'run' | 'catalog' | 'save'
type Probe = 'checking' | 'ok' | Failure
const key = (v: Service, m: string) => v.id + ' · ' + m
const selectionLabel = (v?: Selection) => (v ? v.id + ' · ' + v.model : '')
function write(t: Turn, ru: boolean) {
  const r = t.report
  const content = [
    'Blue SOC · ' + t.case + ' · v' + t.version,
    t.at,
    t.question,
    r.provider + ' ' + r.model,
    r.executive_report,
    r.technical_report,
    ...reviewText(t, r.roles, ru),
    ...r.gaps,
    ...r.recommendations,
  ].join('\n\n')
  const url = URL.createObjectURL(new Blob([content], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = t.case + '-report.txt'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 500)
}
function Answer({ item, follow, ru }: { item: Turn; follow: (id: string) => void; ru: boolean }) {
  const r = item.report
  const [tab, show] = useState('evidence')
  const reviews = <ReviewEvidence turn={item} roles={r.roles} follow={follow} ru={ru} />
  return (
    <article className="ai-answer">
      <div className="fc-line">
        <span className="ai-kicker">
          {r.model || r.provider} · v{item.version} · {timeLabel(item.at, ru)}
        </span>
        <button onClick={() => write(item, ru)}>
          <Download size={14} />
          {ru ? 'Скачать отчёт' : 'Download report'}
        </button>
      </div>
      <h3>{item.question}</h3>
      <p>{r.summary}</p>
      <div className="ai-facts">
        {r.verified && (
          <span>
            <CheckCheck size={14} /> {ru ? 'Ссылки проверены' : 'Citations verified'}
          </span>
        )}
        <span>
          {item.elapsed_ms} {ru ? 'мс' : 'ms'}
        </span>
        {r.usage.usage_known && <span>{tokenLabel(r.usage, ru)}</span>}
        {r.abstained && <span>{ru ? 'Недостаточно данных' : 'Evidence limited'}</span>}
      </div>
      <div className="ai-nav">
        {[
          ['evidence', ru ? 'Наблюдения' : 'Evidence'],
          ['steps', ru ? 'Ход проверки' : 'Agent activity'],
          ['report', ru ? 'Отчёт' : 'Reports'],
          ...(r.rule ? [['rule', ru ? 'Правило' : 'Rule draft']] : []),
        ].map(([id, label]) => (
          <button key={id} aria-pressed={tab === id} onClick={() => show(id)}>
            {label}
          </button>
        ))}
      </div>
      {tab === 'evidence' && (
        <>
          {r.findings.map((f, i) => (
            <section key={i} className="ai-finding">
              <small>{label(f.kind, ru)}</small>
              <p>{f.claim}</p>
              {f.event_ids.map((id) => (
                <button key={id} className="ai-cite" onClick={() => follow(id)}>
                  {id}
                  <ArrowUpRight size={14} />
                </button>
              ))}
            </section>
          ))}
          {reviews}
          <h3>{ru ? 'Что проверить' : 'Recommended checks'}</h3>
          {r.recommendations.map((s, i) => (
            <p key={i}>{s}</p>
          ))}
        </>
      )}
      {tab === 'steps' && (
        <ol className="ai-steps">
          {r.steps.map((step, i) => (
            <li key={i}>
              <div className="fc-line">
                <b>{roleName(r.roles, step.role, ru)}</b>
                <small>{label(step.status, ru)}</small>
              </div>
              {step.detail}
              {item.reviews
                ?.filter((v) => v.role === step.role)
                .map((v) => (
                  <p key={v.role}>
                    <CheckCheck size={14} /> {v.model} · {v.conclusion}
                  </p>
                ))}
              {item.review_gaps?.[step.role] && <p>{reason(item.review_gaps[step.role], ru)}</p>}
            </li>
          ))}
        </ol>
      )}
      {tab === 'report' && (
        <>
          <h3>{ru ? 'Для руководителя' : 'Executive summary'}</h3>
          <p>{r.executive_report}</p>
          <h3>{ru ? 'Технический отчёт' : 'Technical report'}</h3>
          <pre>{r.technical_report}</pre>
          {reviews}
          <h3>{ru ? 'Ограничения' : 'Evidence gaps'}</h3>
          {r.gaps.map((v, i) => (
            <p key={i}>{v}</p>
          ))}
        </>
      )}
      {tab === 'rule' && r.rule && (
        <>
          <p>
            {ru
              ? 'Предпросмотр в рамках дела. Изменения не применены.'
              : 'Preview within this case. No rule was changed.'}
          </p>
          <pre>{r.rule.yaml}</pre>
          <small>
            {ru ? (
              <>
                Совпадений {r.rule.matches.length} · добавлено {r.rule.added.length} · удалено{' '}
                {r.rule.removed.length}
              </>
            ) : (
              <>
                {r.rule.matches.length} matched · {r.rule.added.length} added · {r.rule.removed.length}{' '}
                removed
              </>
            )}
          </small>
        </>
      )}
    </article>
  )
}

function CatalogDetails({
  catalog,
  entries,
  ru,
}: {
  catalog: Directory
  entries: Directory['models']
  ru: boolean
}) {
  const [input, setInput] = useState('1000')
  const [output, setOutput] = useState('250')
  const estimates = entries.map((model) => modelCost(model, input, output, ru))
  const canEstimate = estimates.some((p) => p.priced)
  return (
    <details>
      <summary>
        {ru ? 'Каталог' : 'Catalog'} · {label(catalog.order, ru)} · {entries.length}
      </summary>
      {canEstimate && (
        <fieldset className="ai-estimator">
          <legend>{ru ? 'Примерная стоимость запроса' : 'Estimate a request'}</legend>
          <label>
            {ru ? 'Входные токены' : 'Input tokens'}
            <input
              type="text"
              inputMode="numeric"
              maxLength={9}
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
          <label>
            {ru ? 'Выходные токены' : 'Output tokens'}
            <input
              type="text"
              inputMode="numeric"
              maxLength={9}
              value={output}
              onChange={(e) => setOutput(e.target.value)}
            />
          </label>
          <small>
            {ru
              ? 'Расчёт по опубликованным ставкам без доплат и скидок. Запрос к модели не отправляется. Бюджет регулируется отдельно.'
              : 'Uses listed rates before surcharges and discounts. This calculation stays local. The configured budget is separate.'}
          </small>
          {!estimates[0].valid && (
            <small role="alert">
              {ru
                ? 'Укажите целое число от 0 до 999999999 в обоих полях.'
                : 'Enter a whole number from 0 to 999999999 in each field.'}
            </small>
          )}
        </fieldset>
      )}
      <div className="ai-model-metadata">
        {entries.map((m, i) => {
          const estimate = estimates[i]
          return (
            <section key={m.id}>
              <code>{m.id}</code>
              <small>
                {ru ? 'Текст' : 'Text'} · {label(m.text_output, ru)} · JSON · {label(m.json_output, ru)}
                {m.context_length
                  ? (ru ? ' · Контекст в токенах ' : ' · Context tokens ') + m.context_length
                  : ''}
              </small>
              <small data-price={estimate.priced ? 'listed' : 'incomplete'}>
                {ru ? 'За 1 млн токенов · вход ' : 'Per million tokens · input '}
                {estimate.input}
                {ru ? ' · выход ' : ' · output '}
                {estimate.output}
              </small>
              {estimate.total && (
                <strong>
                  {ru ? 'Оценка запроса' : 'Estimated request'} · {estimate.total}
                </strong>
              )}
            </section>
          )
        })}
      </div>
    </details>
  )
}

function CatalogTime({ catalog, ru }: { catalog: Directory; ru: boolean }) {
  const [now, update] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => update(Date.now()), 60000)
    return () => window.clearInterval(timer)
  }, [])
  const age = catalogAge(catalog.retrieved_at, now)
  return (
    <small data-age={age}>
      {catalog.source} · {ru ? 'Последний успешный запрос ' : 'Last successful discovery '}
      {age === 'unknown'
        ? ru
          ? 'время неизвестно'
          : 'time unavailable'
        : timeLabel(catalog.retrieved_at, ru)}{' '}
      · {ru ? 'Найдено моделей' : 'Models found'} {catalog.total}
      {age === 'stale' && (
        <strong>
          {ru
            ? ' · Старше суток. Обновите каталог перед выбором.'
            : ' · At least 24 hours old. Refresh before choosing.'}
        </strong>
      )}
    </small>
  )
}

export function CommandCenter({ state, current, open, revoke, admin, ru, settings }: Props) {
  const [caseID, choose] = useState(current?.id || state.cases[0]?.id || '')
  const [session, setSession] = useState<Session>(),
    [config, setConfig] = useState<Config>()
  const [error, fail] = useState<Failure>(),
    [item, pick] = useState<Turn>(),
    [typedQuestion, ask] = useState<string>()
  const question = typedQuestion ?? (ru ? 'Что произошло?' : 'What happened?')
  const [reload, refresh] = useState(0)
  const [route, setRoute] = useState(''),
    [checked, check] = useState<string[]>([]),
    [results, compare] = useState<Trial[]>()
  const [retry, fallback] = useState('')
  const [search, filter] = useState('')
  const [plan, assign] = useState(emptyPlan)
  const [saved, notice] = useState<'' | 'cleared' | 'saved'>('')
  const loaded = useRef(false)
  const [auto, poll] = useState(false)
  const [health, status] = useState<Map<string, Probe>>(new Map())
  const [stream, setStream] = useState<{ model: string; bytes: number; chunks: number }>()
  const [running, setRunning] = useState<Operation | 'refresh'>()
  const busy = !!running
  const active = useRef<AbortController | undefined>(undefined)
  useEffect(
    () => () => {
      active.current?.abort()
      active.current = undefined
    },
    [],
  )
  const [view, show] = useState(settings ? 'providers' : 'case')
  const incident = state.cases.find((c) => c.id === caseID)
  const profiles = useMemo(
    () => config?.profiles.map((service) => ({ service, ...modelChoices(service) })) || [],
    [config],
  )
  const options = useMemo(
    () =>
      profiles.flatMap(({ service, selectable }) =>
        selectable.map((model) => ({ service, model, id: service.id, label: key(service, model) })),
      ),
    [profiles],
  )
  const chosen = options.find((o) => o.label === route && !o.service.external)
  const local = options.filter((o) => !o.service.external)
  const selected = Object.entries(plan.choices).filter(([, value]) => !!value)
  const blocked =
    selected.length > plan.limit ||
    selected.some(
      ([role, value]) => !session?.review_roles.includes(role) || !local.some((o) => o.label === value),
    )
  const alternatives = chosen
    ? options.filter((o) => o.model === chosen.model && o.id !== chosen.id && !o.service.external)
    : []
  const missingRoute = !!route && !chosen
  const missingFallback = !!retry && !alternatives.some((o) => o.id === retry)
  const invalidSelection = blocked || missingRoute || missingFallback
  const hasSelection = !!route || !!retry || selected.length > 0
  const defaults = config?.defaults
  const matchesDefaults =
    defaults &&
    route === selectionLabel(defaults.routes?.[0]) &&
    retry === (defaults.routes?.[1]?.id || '') &&
    selected.length === Object.keys(defaults.reviewers || {}).length &&
    (!selected.length || defaults.review_budget === plan.limit) &&
    selected.every(([id, value]) => value === selectionLabel(defaults.reviewers?.[id]))
  function restoreChoices(saved: NonNullable<Config['defaults']>) {
    notice('')
    const [first, second] = saved.routes || []
    setRoute(selectionLabel(first))
    fallback(second?.id || '')
    assign({
      limit: saved.review_budget || 1,
      choices: Object.fromEntries(
        Object.entries(saved.reviewers || {}).map(([id, v]) => [id, selectionLabel(v)]),
      ),
    })
  }
  function selectRules() {
    notice('')
    setRoute('')
    fallback('')
    assign(emptyPlan)
  }
  function setProbe(id: string, probe: Probe) {
    status((prev) => new Map(prev).set(id, probe))
  }
  async function probe(id: string, external: boolean, signal: AbortSignal) {
    setProbe(id, 'checking')
    try {
      const catalog = await request<Directory>(
        '/providers/test',
        { id, approve_external_synthetic: external },
        'POST',
        {},
        signal,
      )
      if (signal.aborted) return
      setProbe(id, 'ok')
      setConfig(
        (prev) =>
          prev && { ...prev, profiles: prev.profiles.map((p) => (p.id === id ? { ...p, catalog } : p)) },
      )
    } catch (e) {
      if (signal.aborted) return
      if (e instanceof AccessError) throw e
      setProbe(id, failureCode(e, 'catalog'))
    }
  }
  const localCatalogs = profiles.filter((p) => p.autoCheck)
  const localIDs = JSON.stringify(localCatalogs.map((p) => p.service.id))
  useEffect(() => {
    if (!auto || view !== 'providers' || localIDs === '[]') return
    const c = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function run() {
      try {
        for (const id of JSON.parse(localIDs) as string[]) {
          if (c.signal.aborted) return
          await probe(id, false, c.signal)
        }
        if (!c.signal.aborted && !active.current) {
          const updated = await services(c.signal)
          if (!c.signal.aborted && !active.current) setConfig(updated)
        }
      } catch (e) {
        if (!c.signal.aborted) problem(e)
        return
      }
      if (!c.signal.aborted) timer = setTimeout(run, 60000)
    }
    void run()
    return () => {
      c.abort()
      clearTimeout(timer)
      status((prev) => new Map([...prev].filter(([, s]) => s !== 'checking')))
    }
  }, [auto, view, localIDs])
  useEffect(() => {
    const remaining = checked.filter((value) => options.some((o) => o.label === value))
    if (remaining.length === checked.length) return
    check(remaining)
    compare(undefined)
    setStream(undefined)
  }, [options, checked])
  const read = (signal: AbortSignal) =>
    request<Session>('/analyst?case=' + encodeURIComponent(caseID), undefined, 'GET', {}, signal)
  const services = (signal: AbortSignal) => request<Config>('/providers', undefined, 'GET', {}, signal)
  function problem(e: unknown, reason: Failure = 'load') {
    if (e instanceof AccessError) revoke()
    else fail(failureCode(e, reason))
  }
  useEffect(() => {
    const controller = new AbortController()
    setSession(undefined)
    pick(undefined)
    fail(undefined)
    if (caseID)
      read(controller.signal)
        .then((s) => {
          if (!controller.signal.aborted) {
            setSession(s)
            pick(s.history[0] || s.automatic[0])
          }
        })
        .catch((e) => {
          if (!controller.signal.aborted) problem(e, 'session')
        })
    services(controller.signal)
      .then((c) => {
        if (controller.signal.aborted) return
        setConfig(c)
        if (!loaded.current && c.defaults) restoreChoices(c.defaults)
        loaded.current = true
      })
      .catch((e) => {
        if (!controller.signal.aborted) problem(e)
      })
    return () => controller.abort()
  }, [caseID, reload])
  // Each manual action owns its cancellation boundary. A fresh request for
  // accounting follows a user cancellation, but never a workspace change.
  async function action(fn: (signal: AbortSignal) => Promise<void>, reason: Operation) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setRunning(reason)
    fail(undefined)
    try {
      await fn(controller.signal)
    } catch (e) {
      if (active.current !== controller) return
      if (e instanceof AccessError) {
        active.current = undefined
        revoke()
        return
      }
      if (controller.signal.aborted) fail(reason === 'run' ? 'cancelRun' : 'cancelStream')
      else problem(e, reason)
    } finally {
      if (active.current === controller) {
        const refresh = new AbortController()
        active.current = refresh
        setRunning('refresh')
        try {
          const updated = await services(refresh.signal)
          if (!refresh.signal.aborted) setConfig(updated)
        } catch (e) {
          if (!refresh.signal.aborted) problem(e)
        } finally {
          if (active.current === refresh) {
            active.current = undefined
            setRunning(undefined)
          }
        }
      }
    }
  }
  const cancel = () => active.current?.abort()
  function selection() {
    const routes = chosen ? [{ model: chosen.model, id: chosen.id }] : []
    const second = alternatives.find((o) => o.id === retry)
    if (second) routes.push({ model: second.model, id: second.id })
    const reviewers = Object.fromEntries(
      selected.map(([role, label]) => {
        const { id, model } = local.find((o) => o.label === label)!
        return [role, { id, model }]
      }),
    )
    return {
      routes,
      reviewers,
      review_budget: selected.length ? plan.limit : 0,
    }
  }
  async function saveChoices(clear: boolean, signal: AbortSignal) {
    if (!clear && invalidSelection) return
    await request('/providers/defaults', clear ? {} : selection(), 'POST', {}, signal)
    signal.throwIfAborted()
    if (clear) selectRules()
    notice(clear ? 'cleared' : 'saved')
  }

  async function submit(signal: AbortSignal) {
    if (invalidSelection || !session || !question.trim()) return
    const answer = await request<Turn>(
      '/analyst/run',
      { case: caseID, question, ...selection() },
      'POST',
      {},
      signal,
    )
    signal.throwIfAborted()
    pick(answer)
    ask('')
    const updated = await read(signal)
    if (!signal.aborted) setSession(updated)
  }
  const selectedTests = options.filter((o) => checked.includes(o.label))
  const external = selectedTests.some((o) => o.service.external)
  const target =
    checked.length === 1 && selectedTests.length === 1 && !selectedTests[0].service.cli
      ? selectedTests[0]
      : undefined
  async function evaluate(signal: AbortSignal) {
    setStream(undefined)
    compare(undefined)
    const choices = selectedTests.map(({ id, model }) => ({ id, model }))
    const trials = await request<Trial[]>(
      '/providers/compare',
      { choices, approve_external_synthetic: external },
      'POST',
      {},
      signal,
    )
    signal.throwIfAborted()
    compare(trials)
  }
  async function trial(signal: AbortSignal) {
    if (!target || (target.service.external && !approve())) return
    setStream(undefined)
    compare(undefined)
    const result = await streamTrial(
      { id: target.id, model: target.model },
      target.service.external,
      signal,
      setStream,
    )
    signal.throwIfAborted()
    compare([result])
  }
  const approve = () =>
    admin &&
    window.confirm(
      ru
        ? 'Разрешить внешний запрос по выбранному профилю? Данные дела не отправляются. Возможны расходы.'
        : 'Authorize an external provider request? Charges may apply. Case data is excluded.',
    )
  const methodControls = (
    <div className="ai-methods">
      <div className="fc-line">
        <label>
          {ru ? 'Метод анализа' : 'Analysis method'}
          <select
            value={route}
            disabled={busy}
            onChange={(e) => {
              notice('')
              setRoute(e.target.value)
              fallback('')
            }}
          >
            <option value="">{ru ? 'Локальные правила без модели' : 'Local rules · no model'}</option>
            {missingRoute && (
              <option value={route} disabled>
                {route} · {ru ? 'Недоступно' : 'Unavailable'}
              </option>
            )}
            {local.map((o) => (
              <option key={o.label}>{o.label}</option>
            ))}
          </select>
        </label>
        {(alternatives.length > 0 || missingFallback) && (
          <label>
            {ru ? 'Резервный локальный маршрут' : 'Local fallback'}
            <select
              value={retry}
              onChange={(e) => {
                notice('')
                fallback(e.target.value)
              }}
              disabled={busy}
            >
              <option value="">{ru ? 'Выключен' : 'Off'}</option>
              {missingFallback && (
                <option value={retry} disabled>
                  {retry} · {ru ? 'Недоступно' : 'Unavailable'}
                </option>
              )}
              {alternatives.map((o) => (
                <option key={o.label} value={o.id}>
                  {o.label}
                </option>
              ))}
            </select>
          </label>
        )}
        <ShieldCheck size={20} />
      </div>
      <div className="ai-method-note">
        {hasSelection ? (
          <>
            <small>
              {ru
                ? 'Модели получают только признаки связей событий. Исходные записи остаются в деле.'
                : 'Local models receive only relationship flags. Raw records stay in the case.'}
              {selected.length > 0 &&
                (ru ? ' Дополнительных запросов по ролям · ' : ' Extra role requests · ') +
                  selected.length}
            </small>
            <button type="button" onClick={selectRules} disabled={busy}>
              {ru ? 'Без моделей для этого анализа' : 'Use no models for this analysis'}
            </button>
          </>
        ) : (
          <small>
            {ru
              ? 'Только локальные правила. Запросов к моделям не будет.'
              : 'Local rules only. No model will be called.'}
          </small>
        )}
      </div>
      {session && local.length > 0 && (
        <ReviewPlan
          roles={session.roles.filter((r) => session.review_roles.includes(r.id))}
          options={local.map((o) => o.label)}
          plan={plan}
          update={(next) => {
            notice('')
            assign(next)
          }}
          ru={ru}
          busy={busy}
        />
      )}
      {invalidSelection && (
        <p role="alert">
          {ru
            ? 'Проверьте доступность моделей, резервное подключение и лимит запросов.'
            : 'Check model availability, fallback and the request limit.'}
        </p>
      )}
      {(local.length > 0 || config?.defaults || config?.defaults_unavailable) && (
        <div className="ai-preferences">
          <small>
            {ru
              ? 'Выбор действует до выхода из этого раздела. Сохраните его для следующих расследований. Сброс удалит сохранённый выбор в этом пространстве.'
              : 'Your selection applies until you leave this section. Save it for future investigations. Clearing defaults removes your saved selection for this workspace.'}
          </small>
          <div className="fc-line">
            {config?.defaults_unavailable && (
              <small>
                {ru
                  ? 'Сохранённые модели сейчас недоступны. Проверьте каталог и настройки.'
                  : 'Saved models are unavailable. Check the catalog and settings.'}
              </small>
            )}
            <button
              type="button"
              disabled={busy || invalidSelection || (!chosen && !selected.length)}
              onClick={() => void action((signal) => saveChoices(false, signal), 'save')}
            >
              {ru ? 'Запомнить выбор моделей' : 'Save model defaults'}
            </button>
            {defaults && !matchesDefaults && (
              <button type="button" disabled={busy} onClick={() => restoreChoices(defaults)}>
                {ru ? 'Вернуть сохранённый выбор' : 'Restore saved selection'}
              </button>
            )}
            {(config?.defaults || config?.defaults_unavailable) && (
              <button
                type="button"
                disabled={busy}
                onClick={() => void action((signal) => saveChoices(true, signal), 'save')}
              >
                {ru ? 'Сбросить настройки' : 'Clear defaults'}
              </button>
            )}
            {saved && !config?.defaults_unavailable && (
              <small role="status">
                {saved === 'cleared'
                  ? ru
                    ? 'Настройки удалены'
                    : 'Defaults cleared'
                  : ru
                    ? 'Настройки сохранены'
                    : 'Defaults saved'}
              </small>
            )}
          </div>
        </div>
      )}
    </div>
  )
  return (
    <section className="ai-main">
      <div className="fc-line">
        <div>
          <span className="ai-kicker">
            {state.workspace} · {ru ? 'Только чтение' : 'Read-only investigation'}
          </span>
          <h1>{ru ? 'Центр анализа' : 'AI Command Center'}</h1>
        </div>
        <div className="ai-nav">
          {[
            ['case', ru ? 'Расследование' : 'Investigation'],
            ['providers', ru ? 'Провайдеры' : 'Providers'],
            ...(admin ? [['modes', ru ? 'Автоматизация' : 'Automation']] : []),
          ].map(([id, n]) => (
            <button disabled={busy} key={id} aria-pressed={view === id} onClick={() => show(id)}>
              {n}
            </button>
          ))}
        </div>
      </div>
      {error && (
        <div role="alert" className="ai-error">
          {failureText(error, ru)}{' '}
          {(!config || (!session && !!caseID) || error === 'load') && (
            <button disabled={busy} onClick={() => refresh(reload + 1)}>
              {ru ? 'Повторить загрузку' : 'Retry loading'}
            </button>
          )}
        </div>
      )}
      {!error && ((view === 'providers' && !config) || (view === 'case' && !!caseID && !session)) && (
        <p role="status">{ru ? 'Загрузка…' : 'Loading…'}</p>
      )}
      {busy && (
        <div role="status" className="ai-busy">
          <progress />
          {ru ? 'Выполняется запрос' : 'Request in progress'}
          {running === 'run' && (
            <button onClick={cancel}>{ru ? 'Отменить' : 'Cancel investigation'}</button>
          )}
        </div>
      )}
      {view === 'modes' && <Modes state={state} inspect={open} />}
      {view === 'case' &&
        (!incident ? (
          <article className="fc-panel">
            {ru ? 'В рабочем пространстве пока нет дел.' : 'This workspace has no cases yet.'}
          </article>
        ) : (
          <div className="ai-columns">
            <aside className="fc-panel">
              <label>
                {ru ? 'Инцидент' : 'Incident'}
                <select value={caseID} disabled={busy} onChange={(e) => choose(e.target.value)}>
                  {state.cases.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.host} · {c.alerts[0]?.rule_id} · {timeLabel(c.start, ru)}
                    </option>
                  ))}
                </select>
              </label>
              <div className="ai-kicker">
                {ru ? 'Оповещения' : 'Alerts'} · {incident.alerts.length} · {ru ? 'События' : 'Events'} ·{' '}
                {incident.event_ids.length} · {session && label(session.mode, ru)}
              </div>
              <button onClick={() => open(incident)}>
                {ru ? 'Открыть доказательства' : 'Open case evidence'}
                <ArrowUpRight size={14} />
              </button>
              <CaseHistory
                current={incident}
                cases={state.cases}
                select={choose}
                busy={busy}
                ru={ru}
                onAccessRevoked={revoke}
                candidate={state.role === 'approver' ? undefined : state.rule_b}
              />
              <h3>{ru ? 'История дела' : 'Case memory'}</h3>
              {session &&
                [...session.history, ...session.automatic].map((t) => (
                  <button
                    key={t.at}
                    className="ai-past"
                    aria-pressed={item?.at === t.at}
                    onClick={() => pick(t)}
                  >
                    {t.question}
                    <small>
                      v{t.version} · {timeLabel(t.at, ru)}
                    </small>
                  </button>
                ))}
              {session && !session.history.length && !session.automatic.length && (
                <small>
                  {ru ? 'Здесь появятся результаты проверок.' : 'No investigations recorded yet.'}
                </small>
              )}
            </aside>
            <div className="ai-work">
              <form
                className="fc-panel"
                onSubmit={(e) => {
                  e.preventDefault()
                  void action(submit, 'run')
                }}
              >
                {methodControls}
                <textarea
                  required
                  maxLength={2048}
                  value={question}
                  disabled={busy}
                  rows={2}
                  aria-label={ru ? 'Вопрос по делу' : 'Case question'}
                  placeholder={
                    ru
                      ? 'Спросите о процессе, правиле или следующем шаге'
                      : 'Ask about a process, rule or next step'
                  }
                  onChange={(e) => ask(e.target.value)}
                />
                <div className="fc-line">
                  <small>
                    {ru
                      ? 'Каждый вывод можно сверить с событиями.'
                      : 'Open a citation to inspect its original event.'}
                  </small>
                  <button
                    className="primary"
                    disabled={!question.trim() || busy || !session || invalidSelection}
                  >
                    <Send size={15} />
                    {ru ? 'Начать анализ' : 'Investigate'}
                  </button>
                </div>
              </form>
              {item && <Answer key={item.at} item={item} follow={(id) => open(incident, id)} ru={ru} />}
            </div>
          </div>
        ))}
      {view === 'providers' && config && (
        <div className="ai-work">
          <h2>{ru ? 'Настройки подключений ИИ' : 'AI Connections'}</h2>
          <section className="fc-panel">
            <h2>
              {ru ? 'Разрешённые подключения' : 'Approved connections'} · {config.profiles.length}
            </h2>
            {config.profiles.length === 0 ? (
              <div
                className="ai-access"
                role="status"
                data-ai-access={config.disabled ? 'disabled' : 'unconfigured'}
              >
                <strong>
                  {config.disabled
                    ? config.personal
                      ? ru
                        ? 'ИИ отключён для вашей учётной записи'
                        : 'AI is disabled for your account'
                      : ru
                        ? 'ИИ отключён в этом рабочем пространстве'
                        : 'AI is disabled for this workspace'
                    : ru
                      ? 'Нет настроенных подключений ИИ'
                      : 'No AI connections configured'}
                </strong>
                <p>
                  {ru
                    ? 'Можно расследовать дела, проверять события и получать отчёты по локальным правилам.'
                    : 'Investigate cases, inspect events and generate reports with local rules.'}
                </p>
                <button onClick={() => show('case')}>
                  {ru ? 'К расследованию без модели' : 'Investigate without a model'}
                </button>
              </div>
            ) : (
              <small>
                {ru
                  ? 'Адреса, ключи и бюджеты задаёт оператор при запуске. Внешние подключения доступны только для ручных тестов на синтетических данных.'
                  : 'The operator sets endpoints, keys and limits at startup. External connections are available for manual synthetic tests only.'}
              </small>
            )}
            {config.tokens && (
              <div className="ai-facts">
                <span>
                  {config.personal
                    ? ru
                      ? 'Личный профиль'
                      : 'Personal profile'
                    : ru
                      ? 'Общий профиль пространства'
                      : 'Shared workspace profile'}
                </span>
                <span>{tokenLabel(config.tokens, ru)}</span>
                <span>
                  {config.tokens.output_debited} / {config.tokens.output_limit}{' '}
                  {ru ? 'выходных токенов' : 'output allowance'}
                </span>
                {config.tokens.output_reserved > 0 && (
                  <span>
                    {ru ? 'Зарезервировано токенов' : 'Reserved output tokens'} ·{' '}
                    {config.tokens.output_reserved}
                  </span>
                )}
                {config.tokens.unmeasured > 0 && (
                  <span>
                    {ru
                      ? 'Запросы без замера, списан максимум'
                      : 'Unmeasured requests charged at the maximum'}{' '}
                    · {config.tokens.unmeasured}
                  </span>
                )}
                {config.budget && config.budget.cap > 0 && (
                  <span>
                    {config.budget.committed} / {config.budget.cap} µUSD ·{' '}
                    {ru ? 'зарезервировано' : 'reserved'} {config.budget.reserved} µUSD
                  </span>
                )}
                <span>
                  {ru ? 'Остаток выходных токенов' : 'Output tokens remaining'} ·{' '}
                  {Math.max(
                    0,
                    config.tokens.output_limit -
                      config.tokens.output_debited -
                      config.tokens.output_reserved,
                  )}
                </span>
                <span>{ru ? 'Счётчики за сеанс сервера' : 'Server session counters'}</span>
              </div>
            )}
            {localCatalogs.length > 0 && (
              <label className="fc-confirm">
                <input type="checkbox" checked={auto} onChange={(e) => poll(e.target.checked)} />
                {ru
                  ? 'Проверять локальные каталоги каждую минуту, пока открыта эта вкладка'
                  : 'Check local model catalogs every minute while this panel is open'}
              </label>
            )}
            {(local.length > 0 || hasSelection || config.defaults_unavailable) && methodControls}
            {!local.length && localCatalogs.length > 0 && (
              <small>
                {ru
                  ? 'Чтобы выбрать локальную модель для дела, проверьте подключение и получите каталог.'
                  : 'Test the connection to discover a local model for case analysis.'}
              </small>
            )}
            <AdapterGuide kinds={config.kinds} ru={ru} />
          </section>
          {admin && <ProviderSetup workspace={state.workspace} kinds={config.kinds} ru={ru} />}
          {options.length > 8 && (
            <label className="ai-model-filter">
              {ru ? 'Фильтр моделей' : 'Filter models'}
              <input
                type="search"
                value={search}
                onChange={(event) => filter(event.target.value)}
                placeholder={ru ? 'Часть ID модели' : 'Part of a model ID'}
              />
            </label>
          )}
          {profiles.map(({ service: p, selectable: models, blocked: excluded }) => {
            const result = health.get(p.id)
            const failed = result && result !== 'checking' && result !== 'ok' ? result : undefined
            const catalog = p.catalog
            const query = options.length > 8 ? search.trim().toLowerCase() : ''
            const matches = (m: string) => m.toLowerCase().includes(query)
            const shown = models.filter((m) => matches(m) || checked.includes(key(p, m)))
            const entries = catalog?.models?.filter((m) => matches(m.id)) || []
            const unauthorized = p.external && !admin
            const unsupported = !catalogSupported(p)
            return (
              <article key={p.id} className="fc-panel ai-connection">
                <div className="fc-line">
                  <h2>
                    <Radio size={17} />
                    {p.id} · {p.kind} {p.cli ? 'CLI' : ''}
                  </h2>
                  <button
                    disabled={busy || unauthorized || unsupported || result === 'checking'}
                    onClick={() => {
                      if (!p.external || approve())
                        void action((signal) => probe(p.id, p.external, signal), 'catalog')
                    }}
                  >
                    {ru ? 'Проверить соединение' : 'Test connection'}
                  </button>
                </div>
                <div className="ai-connection-state">
                  <strong>
                    {p.external
                      ? (ru ? 'Внешнее подключение · до ' : 'External · up to ') +
                        p.max_cost_microusd +
                        (ru ? ' µUSD за запрос' : ' µUSD per request')
                      : ru
                        ? 'Только локально'
                        : 'Local only'}
                  </strong>
                  <small>
                    {unauthorized
                      ? ru
                        ? 'Внешние тесты может запустить только администратор.'
                        : 'Only an administrator can run external tests.'
                      : unsupported
                        ? failureText('noDiscovery', ru)
                        : p.cli
                          ? ru
                            ? 'Проверяется локальный HTTP-каталог. CLI запускается только при запросе к модели.'
                            : 'Checks the local HTTP catalog. The CLI runs only on a model request.'
                          : ru
                            ? 'Проверка запрашивает каталог без запуска модели.'
                            : 'Checks the catalog without running a model.'}
                  </small>
                  <div
                    role="status"
                    data-discovery={
                      unsupported ? 'unsupported' : result || (catalog ? 'cached' : 'unchecked')
                    }
                  >
                    {failed ? (
                      <>
                        <strong>{failureText(failed, ru)}</strong>
                        {catalog &&
                          (ru ? ' Показан предыдущий каталог.' : ' Showing the previous catalog.')}
                      </>
                    ) : result === 'checking' ? (
                      ru ? (
                        'Проверяем каталог…'
                      ) : (
                        'Checking catalog…'
                      )
                    ) : result === 'ok' ? (
                      ru ? (
                        'Каталог получен'
                      ) : (
                        'Catalog retrieved'
                      )
                    ) : !catalog && !unsupported ? (
                      ru ? (
                        'Каталог ещё не запрошен'
                      ) : (
                        'Discovery has not run'
                      )
                    ) : null}
                  </div>
                  {catalog && <CatalogTime key={catalog.retrieved_at} catalog={catalog} ru={ru} />}
                  {excluded.length > 0 && (
                    <small role="status" data-blocked-models>
                      {label('models_excluded', ru)} <code>{excluded.join(', ')}</code>
                    </small>
                  )}
                  {catalog && catalog.total === 0 && (
                    <small>
                      {ru ? 'В каталоге нет доступных моделей.' : 'The catalog has no available models.'}
                    </small>
                  )}
                  {catalog?.truncated && (
                    <small>
                      {ru
                        ? 'Показаны первые модели из каталога'
                        : 'First models retained from this catalog'}{' '}
                      · {catalog.models.length} / {catalog.total}
                    </small>
                  )}
                </div>
                {catalog && catalog.total > 0 && (
                  <CatalogDetails catalog={catalog} entries={entries} ru={ru} />
                )}
                {models.length > 0 && (
                  <fieldset className="ai-compare-list" disabled={unauthorized || busy}>
                    <legend>
                      {ru ? 'Модели для сравнения' : 'Models to compare'} ·{' '}
                      {p.models?.length
                        ? ru
                          ? 'Разрешённые ID'
                          : 'Allowed IDs'
                        : ru
                          ? 'Из каталога'
                          : 'From catalog'}
                    </legend>
                    {shown.length === 0 && <small>{ru ? 'Совпадений нет' : 'No matching models'}</small>}
                    {shown.map((m) => (
                      <label className="fc-confirm" key={m}>
                        <input
                          type="checkbox"
                          disabled={!checked.includes(key(p, m)) && checked.length >= 4}
                          checked={checked.includes(key(p, m))}
                          onChange={(e) => {
                            compare(undefined)
                            setStream(undefined)
                            check(
                              e.target.checked
                                ? [...checked, key(p, m)]
                                : checked.filter((k) => k !== key(p, m)),
                            )
                          }}
                        />
                        {m}
                      </label>
                    ))}
                  </fieldset>
                )}
              </article>
            )
          })}
          {options.length > 0 && (
            <div className="fc-panel">
              <h2>{ru ? 'Сравнение на синтетическом примере' : 'Synthetic comparison'}</h2>
              <small>
                {ru
                  ? 'Выберите до четырёх моделей. Проверяем, распознаёт ли модель, что создание файла и DNS-запрос сами по себе не доказывают передачу данных.'
                  : 'Select up to four models. The control checks that file creation and a DNS query alone do not establish a transfer.'}
              </small>
              <div className="ai-selected">
                {ru ? 'Выбрано' : 'Selected'} · {checked.length} / 4
                {selectedTests.length > 0 && (
                  <small>
                    {ru
                      ? 'По каждому запросу резервируется до 48 выходных токенов. При отмене без замера может списаться весь резерв.'
                      : 'Each request reserves up to 48 output tokens. An unmeasured cancellation can consume the full reservation.'}
                  </small>
                )}
                {checked.map((v) => (
                  <code key={v}>{v}</code>
                ))}
              </div>
              {running === 'compare' ? (
                <button onClick={cancel}>{ru ? 'Отменить сравнение' : 'Cancel comparison'}</button>
              ) : (
                <button
                  disabled={!selectedTests.length || selectedTests.length !== checked.length || busy}
                  onClick={() => {
                    if (!external || approve()) void action(evaluate, 'compare')
                  }}
                >
                  {ru ? 'Проверить выбранные модели' : 'Evaluate selection'}
                </button>
              )}
              <small>
                {ru
                  ? 'Для потока выберите одну HTTP-модель. Один синтетический запрос, до 48 выходных токенов.'
                  : 'Select one HTTP model to stream one synthetic question, up to 48 output tokens.'}
              </small>
              {running === 'stream' ? (
                <button onClick={cancel}>{ru ? 'Отменить запрос' : 'Cancel stream'}</button>
              ) : (
                <button disabled={!target || busy} onClick={() => void action(trial, 'stream')}>
                  {ru ? 'Проверить поток' : 'Test streaming'}
                </button>
              )}
              {stream && (
                <div role="status" data-stream={stream.chunks}>
                  {stream.model} · {stream.chunks} {ru ? 'фрагментов' : 'chunks'} · {stream.bytes}{' '}
                  {ru ? 'байт' : 'bytes'}
                </div>
              )}
              {results && (
                <div role="status" className="ai-trials">
                  {results.map((t, i) => (
                    <div key={i} data-trial={t.status}>
                      <code>
                        {t.route_id} · {t.model}
                      </code>
                      <strong>{label(t.status, ru)}</strong>
                      <small>
                        {t.usage.elapsed_ms} {ru ? 'мс' : 'ms'}
                        {t.usage.usage_known ? ' · ' + tokenLabel(t.usage, ru) : ''}
                      </small>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
