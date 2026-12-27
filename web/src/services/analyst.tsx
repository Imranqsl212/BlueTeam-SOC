import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight } from 'lucide-react'
import { AccessError, APIError, type State } from '../api'
import { useRussian } from '../language'
import { permissions } from '../investigate/permissions'
import {
  checkedSelection,
  isAlternative,
  questions,
  sameReview,
  selectionRequest,
  validAnalysis,
  type Analysis,
  type Fact,
  type Question,
  type Selection,
} from './analysis'
import { factName, limitName, focusName, questionName } from './analysis-text'
import { APIEvidence } from './api-view'
import { post, useRead } from './client'
import { eventLink, servicePath, translate } from './model'
import { explain } from './signals'
import { restoreEvidence, type EvidencePosition } from './evidence-position'
import type { Incident } from './types'

type Props = {
  issue: Incident
  state: State
  revoke: () => void
  retry: () => void
  inspect: (id: string, category: NonNullable<EvidencePosition['category']>) => void
  returnPoint?: EvidencePosition
}

function FactLinks({
  fact,
  workspace,
  issue,
  inspect,
  highlight,
  returnPoint,
}: { fact: Fact; highlight: boolean } & Pick<Props, 'issue' | 'inspect' | 'returnPoint'> & {
    workspace: string
  }) {
  const t = translate(useRussian())
  const group = useRef<HTMLDetailsElement>(null)
  const ids = fact.event_ids
  const [all, reveal] = useState(!!returnPoint && ids.indexOf(returnPoint.event) >= 4)
  useLayoutEffect(() => {
    if (returnPoint) restoreEvidence(group.current, returnPoint)
  }, [returnPoint])
  const visible = all ? ids : ids.slice(0, 4)
  return (
    <details
      ref={group}
      data-focus={highlight || undefined}
      className="svc-analysis-fact"
      onToggle={(e) => {
        if (
          e.target === e.currentTarget &&
          e.currentTarget.open &&
          !e.currentTarget.querySelector('a:focus')
        )
          e.currentTarget.scrollIntoView({ block: 'nearest' })
      }}
    >
      <summary>
        {factName(fact.kind, issue.rule, t)} · <strong>{fact.count}</strong>
        <small>
          {t('Linked records', 'Связанные записи')} · {ids.length}
        </small>
      </summary>
      {fact.kind === 'paired_denials' && (
        <p>
          {t(
            'Each refusal pairs a gateway response of 401 or 403 with an explicit denial by the application.',
            'Каждому отказу соответствуют ответ шлюза 401 или 403 и явный отказ приложения.',
          )}
        </p>
      )}
      {fact.kind === 'successful_orders' && (
        <p>
          {t(
            'An HTTP response alone cannot confirm a purchase.',
            'Ответ HTTP сам по себе не подтверждает покупку.',
          )}
        </p>
      )}
      <ul className="svc-analysis-links">
        {visible.map((id, index) => (
          <li key={id}>
            <a
              data-evidence-ref={id}
              href={eventLink(workspace, issue.service, id)}
              aria-label={t('Open record ', 'Открыть запись ') + id}
              title={id}
              onClick={(e) => {
                if (e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
                e.preventDefault()
                inspect(id, fact.kind)
              }}
            >
              {t('Record', 'Запись')} {index + 1} <code>…{id.slice(-10)}</code>
              <ArrowRight size={14} />
            </a>
          </li>
        ))}
      </ul>
      {ids.length > 4 && (
        <button className="ghost" type="button" onClick={() => reveal(!all)}>
          {all
            ? t('Show first 4', 'Первые 4')
            : t('Show all linked records', 'Все связанные записи') + ' · ' + ids.length}
        </button>
      )}
    </details>
  )
}

type ReviewProps = Props & { path: string; data: Analysis; stale: () => void }
type RequestState = 'idle' | 'checking' | 'cancelled' | 'failed' | 'invalid'

function CheckedReview({ data, state, path, issue, revoke, inspect, stale, returnPoint }: ReviewProps) {
  const ru = useRussian()
  const t = translate(ru)
  const [question, select] = useState<Question>('lineage')
  const [result, record] = useState<Selection>()
  const [status, change] = useState<RequestState>('idle')
  const pending = useRef<AbortController | null>(null)
  const send = useRef<HTMLButtonElement>(null)
  const stop = useRef<HTMLButtonElement>(null)
  const body = selectionRequest(data, question, permissions(state.role).canReview)
  const checking = status === 'checking'
  const steps = explain(issue, ru)
  const next =
    data.next === 'review_history'
      ? t(
          'Review changes in the case timeline and verify the latest evidence.',
          'Сверьте историю дела и проверьте последние данные.',
        )
      : steps.next

  const content = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    // An async summary can extend beyond the bottom of a short dialog.
    // Follow the opening gesture only while focus remains on the disclosure.
    const panel = content.current?.closest('details')
    if (panel && panel.querySelector('summary') === document.activeElement)
      panel.scrollIntoView({ block: 'start' })
    return () => pending.current?.abort()
  }, [])
  useLayoutEffect(() => {
    if (
      checking &&
      (document.activeElement === document.body || document.activeElement === send.current)
    )
      stop.current?.focus()
  }, [checking])
  function cancel() {
    pending.current?.abort()
    pending.current = null
    change('cancelled')
    requestAnimationFrame(() => send.current?.focus({ preventScroll: true }))
  }
  async function ask() {
    if (!body || pending.current) return
    const controller = new AbortController()
    pending.current = controller
    record(undefined)
    change('checking')
    try {
      const answer = await post<Analysis>(path, body, controller.signal)
      if (controller.signal.aborted) return
      if (!sameReview(data, answer)) return stale()
      const selection = checkedSelection(data, question, answer)
      record(selection)
      change(selection ? 'idle' : 'invalid')
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof AccessError) return revoke()
      if (error instanceof APIError && error.status === 409) return stale()
      change('failed')
    } finally {
      if (pending.current === controller) pending.current = null
    }
  }

  return (
    <div className="svc-stack" ref={content}>
      <small>
        {t('Built-in checks', 'Встроенные проверки')} · {t('Case revision', 'Версия дела')}{' '}
        {data.version}.{' '}
        {t(
          'Counts cover the same case and may overlap.',
          'Показатели относятся к одному делу и могут пересекаться.',
        )}
      </small>
      <APIEvidence
        key={data.snapshot}
        review={data}
        route={issue.route}
        inspect={inspect}
        returnPoint={returnPoint?.category?.startsWith('api-') ? returnPoint : undefined}
      />
      {body && (
        <div className="svc-stack svc-model-choice">
          <h3>
            {t('AI Analyst', 'ИИ-аналитик')} · <code>{data.model}</code>
          </h3>
          <p>
            {t(
              'The optional local model can highlight one section. It receives a question key and numbered categories. Records, notes and identifiers stay in Blue SOC.',
              'Локальная модель может выделить один раздел. Ей передаются код вопроса и пронумерованные категории. Записи, заметки и идентификаторы остаются в Blue SOC.',
            )}
          </p>
          <div className="svc-actions">
            <label>
              {t('Review question', 'Вопрос для проверки')}
              <select
                disabled={checking}
                value={question}
                onChange={(e) => {
                  const value = questions.find((q) => q === e.target.value)
                  if (value) {
                    select(value)
                    record(undefined)
                    change('idle')
                  }
                }}
              >
                {questions.map((key) => (
                  <option key={key} value={key}>
                    {questionName(key, t)}
                  </option>
                ))}
              </select>
            </label>
            <button ref={send} type="button" disabled={checking} onClick={() => void ask()}>
              {t('Ask local model', 'Спросить локальную модель')}
            </button>
            {checking && (
              <button ref={stop} type="button" onClick={cancel}>
                {t('Cancel model request', 'Отменить запрос к модели')}
              </button>
            )}
          </div>
          {checking && <p role="status">{t('Checking the selection…', 'Проверяем выбор…')}</p>}
          {status === 'cancelled' && (
            <p role="status">
              {t(
                'Request cancelled. The built-in checks remain available.',
                'Запрос отменён. Встроенные проверки доступны.',
              )}
            </p>
          )}
          {status === 'invalid' && (
            <p role="alert">
              {t(
                'The model selection could not be verified. Only built-in results are shown.',
                'Выбор модели не подтверждён. Показаны только результаты встроенных проверок.',
              )}
            </p>
          )}
          {status === 'failed' && (
            <p role="alert">
              {t(
                'The local model is unavailable. Continue with the built-in checks.',
                'Локальная модель недоступна. Встроенные проверки остаются доступными.',
              )}
            </p>
          )}
          {result && (
            <div role="status">
              <strong>
                {t('Verified selection', 'Проверенный выбор')} · {focusName(result, t)}
              </strong>
              <small>
                {t('Input tokens', 'Токены на входе')} {result.usage.input_tokens} ·{' '}
                {t('Output tokens', 'На выходе')} {result.usage.output_tokens} ·{' '}
                {result.usage.elapsed_ms}
                {t(' ms', ' мс')} · {t('Cost unknown', 'Стоимость неизвестна')}
              </small>
            </div>
          )}
        </div>
      )}
      <section>
        <h3>{t('Facts in the case', 'Факты по делу')}</h3>
        {data.facts.map((fact) => (
          <FactLinks
            key={fact.kind}
            fact={fact}
            workspace={data.workspace}
            issue={issue}
            inspect={inspect}
            returnPoint={returnPoint?.category === fact.kind ? returnPoint : undefined}
            highlight={
              result?.focus === 'alternative'
                ? isAlternative(fact.kind)
                : result?.focus === 'evidence' && !isAlternative(fact.kind)
            }
          />
        ))}
      </section>
      {!!data.unknowns.length && (
        <section data-focus={result?.question === 'gap' || undefined}>
          <h3>{t('Limits of the evidence', 'Границы наблюдения')}</h3>
          <ul className="svc-report-notes">
            {data.unknowns.map((key, index) => (
              <li key={index}>
                <p>{limitName(key, t)}</p>
              </li>
            ))}
          </ul>
        </section>
      )}
      {next && (
        <section data-focus={result?.question === 'next' || undefined}>
          <h3>{t('Suggested next check', 'Рекомендуемая проверка')}</h3>
          <p>{next}</p>
        </section>
      )}
    </div>
  )
}

function Review(props: Props) {
  const { issue, state, revoke, retry } = props
  const t = translate(useRussian())
  const path = servicePath(issue.service) + '/cases/' + encodeURIComponent(issue.id) + '/analysis'
  const [revision, bump] = useState(0)
  const [changed, markChanged] = useState(false)
  const refresh = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    if (changed && document.activeElement === document.body) refresh.current?.focus()
  }, [changed])
  const result = useRead<Analysis>(path, revoke, revision, 0, path + '@' + revision)
  if (!result) return <p role="status">{t('Checking case references…', 'Проверяем ссылки дела…')}</p>
  const data = result.data
  const stale = changed || result.status === 409
  if (stale || result.failed || !validAnalysis(data, state.workspace, issue))
    return (
      <p role="alert">
        {stale
          ? t(
              'The case changed or the summary no longer matches. Refresh the summary to review current evidence.',
              'Дело изменилось или сводка больше не соответствует делу. Обновите сводку и проверьте текущие данные.',
            )
          : t(
              'The summary could not be verified. Review the case records directly.',
              'Проверить сводку не удалось. Изучите записи дела напрямую.',
            )}{' '}
        <button
          ref={refresh}
          type="button"
          onClick={() => {
            markChanged(false)
            bump((r) => r + 1)
            retry()
          }}
        >
          {t('Refresh summary', 'Обновить сводку')}
        </button>
      </p>
    )
  return <CheckedReview {...props} data={data} path={path} stale={() => markChanged(true)} />
}

export function CaseAnalysis(props: Props) {
  const [open, toggle] = useState(!!props.returnPoint)
  const [point, clear] = useState(props.returnPoint)
  const { issue } = props
  const t = translate(useRussian())
  return (
    <details
      className="svc-analysis"
      open={open}
      onToggle={(e) => {
        if (e.currentTarget === e.target) {
          if (!e.currentTarget.open) clear(undefined)
          toggle(e.currentTarget.open)
        }
      }}
    >
      <summary>
        {issue.rule === 'api_errors'
          ? t('API timing, 5xx and deployments', 'Задержки API, 5xx и обновления')
          : t('Case summary and evidence links', 'Сводка и ссылки на записи')}
      </summary>
      {open && (
        <Review
          key={JSON.stringify([issue.id, issue.case.version, issue.status])}
          {...props}
          returnPoint={point?.version === issue.case.version ? point : undefined}
        />
      )}
    </details>
  )
}
