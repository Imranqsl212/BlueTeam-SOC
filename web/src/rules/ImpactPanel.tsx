import { useEffect, useRef, useState } from 'react'
import { ArrowRight, ChartNoAxesCombined, ChevronRight, RotateCcw, Users, X } from 'lucide-react'
import { AccessError, APIError, request, streamHeaders, type State } from '../api'
import { useRussian } from '../language'
import { issueLine, lineSelection, ruleDiagnostic } from './diagnostic'
import { useRead } from '../services/client'
import { translate } from '../services/model'
import {
  filterChecks,
  scopeDraft,
  utc,
  type Scope,
  type Check,
  type Summary,
  type Monitor,
} from './impact'
import { Evidence, ImpactReport, resultName, stageName, useEvidence } from './ImpactReport'

export type ImpactScope = { state: State; revoke: () => void; done: (workspace: string) => void }
type Props = ImpactScope & {
  draft: string
  caseID: string
  testID?: string
  selectLine?: (line: number) => void
  viewingBase?: boolean
}

export function ImpactPanel(props: Props) {
  const { state, draft, caseID, testID, revoke } = props
  const ru = useRussian()
  const t = translate(ru)
  const [line, locate] = useState<number>()
  const tests = state.tests.filter((row) => row.case_id === caseID)
  const [target, targetTest] = useState(testID || tests.at(0)?.id || '')
  const [scope, select] = useState<Scope>(target ? 'test' : 'case')
  const [from, start] = useState('')
  const [to, end] = useState('')
  const [pending, wait] = useState(false)
  const [message, report] = useState('')
  const [result, show] = useState<{ key: string; check: Check }>()
  const controller = useRef<AbortController | undefined>(undefined)
  const identity = JSON.stringify([
    state.workspace,
    state.actor,
    state.role,
    state.active_digest,
    state.tests.map((t) => t.id),
    caseID,
    scope,
    target,
    from,
    to,
    draft,
  ])
  const latest = useRef(identity)
  latest.current = identity
  const check = result?.key === identity ? result.check : undefined
  useEffect(() => {
    wait(false)
    locate(undefined)
    report('')
    show(undefined)
    return () => controller.current?.abort()
  }, [identity])

  async function compare() {
    if (pending || streamHeaders()['X-Workspace'] !== state.workspace) return
    const ctrl = new AbortController()
    controller.current = ctrl
    locate(undefined)
    report('')
    show(undefined)
    let input
    try {
      input = scopeDraft(caseID, draft, scope, target, from, to)
    } catch {
      report(
        t(
          'Choose a valid UTC interval, earliest time first.',
          'Укажите интервал UTC от более ранней даты к поздней.',
        ),
      )
      return
    }
    wait(true)
    try {
      const reply = await request<Check>('/rule-impact', input, 'POST', {}, ctrl.signal)
      if (ctrl.signal.aborted || latest.current !== identity) return
      if (
        reply.workspace !== state.workspace ||
        reply.author !== state.actor ||
        reply.input.rule !== draft ||
        reply.case_id !== caseID ||
        reply.scope !== scope ||
        reply.report.status !== reply.status
      )
        throw Error('Invalid check')
      show({ key: identity, check: reply })
    } catch (e) {
      if (ctrl.signal.aborted || latest.current !== identity) return
      if (e instanceof AccessError) {
        revoke()
        return
      }
      if (e instanceof APIError && e.status === 400) locate(issueLine(e.message))
      const insufficient = t('Insufficient data.', 'Недостаточно данных.')
      report(
        e instanceof APIError && e.status === 429
          ? t(
              'Another comparison is running. Try again after it finishes.',
              'Выполняется другое сравнение. Повторите после его завершения.',
            )
          : e instanceof APIError && e.status === 400
            ? t('Check the rule and range. ', 'Проверьте правило и диапазон. ') +
              ruleDiagnostic(e.message, ru)
            : e instanceof APIError && e.status === 409
              ? t(
                  'Evidence or access changed. Reopen the case.',
                  'Изменились данные или доступ. Заново откройте дело.',
                )
              : insufficient +
                ' ' +
                t('Comparison interrupted. Run it again.', 'Сравнение прервано. Повторите проверку.'),
      )
    } finally {
      if (!ctrl.signal.aborted && latest.current === identity) wait(false)
    }
  }
  return (
    <section
      className="impact-panel"
      aria-label={t('Impact before activation', 'Последствия до активации')}
    >
      <div className="impact-line">
        <h2>
          <ChartNoAxesCombined size={18} />
          {t('Rule impact', 'Последствия правки')}
        </h2>
        <span className="impact-readonly">{t('Preview only', 'Без активации')}</span>
      </div>
      <p>
        {t(
          'Compare the draft with the current baseline on the same events. Preview A uses the case snapshot and may differ.',
          'Сравните черновик с действующей редакцией на одних событиях. В предварительном просмотре версия A взята из снимка дела и может отличаться.',
        )}
      </p>
      {props.viewingBase && (
        <strong className="impact-draft-hint" role="status">
          {t(
            'You are viewing A. Impact checks still use draft B.',
            'Открыто правило A. При проверке используется черновик B.',
          )}
        </strong>
      )}
      <div className="impact-controls">
        <select
          aria-label={t('Evidence scope', 'Набор событий')}
          value={scope}
          onChange={(e) => select(e.target.value as Scope)}
          disabled={pending}
        >
          <option value="case">{t('Current case', 'Текущее дело')}</option>
          {!!tests.length && <option value="test">{t('Saved test', 'Сохранённый тест')}</option>}
          <option value="history">
            {state.source === 'service-journal'
              ? t('Service history', 'История сервиса')
              : t('Workspace history', 'История пространства')}
          </option>
        </select>
        {pending ? (
          <button
            className="impact-cancel"
            onClick={() => {
              controller.current?.abort()
              wait(false)
              report(
                t('Insufficient data. Comparison cancelled.', 'Недостаточно данных. Проверка отменена.'),
              )
            }}
          >
            <X size={15} />
            {t('Cancel comparison', 'Отменить проверку')}
          </button>
        ) : (
          <button
            type="button"
            className="impact-check primary"
            disabled={!draft.trim() || (scope === 'test' && !target)}
            onClick={() => void compare()}
          >
            {t('Check impact', 'Проверить изменения')}
            <ArrowRight size={15} />
          </button>
        )}
      </div>
      {scope === 'test' && (
        <div className="impact-test">
          {tests.length > 1 ? (
            <select
              aria-label={t('Choose saved test', 'Выбрать тест')}
              disabled={pending}
              value={target}
              onChange={(e) => targetTest(e.target.value)}
            >
              {tests.map((row) => (
                <option value={row.id} key={row.id}>
                  {row.id.slice(0, 12)} · {row.positive.length} / {row.negative.length}
                </option>
              ))}
            </select>
          ) : (
            <code>{target.slice(0, 12)}</code>
          )}
          <span>
            {t('All saved expectations still apply.', 'Учитываются все сохранённые ожидания.')}
          </span>
        </div>
      )}
      {scope === 'history' && (
        <div className="impact-window">
          <label>
            {t('From UTC', 'С UTC')}
            <input
              type="datetime-local"
              step="1"
              value={from}
              disabled={pending}
              onChange={(e) => start(e.target.value)}
            />
          </label>
          <label>
            {t('To UTC', 'По UTC')}
            <input
              type="datetime-local"
              step="1"
              value={to}
              disabled={pending}
              onChange={(e) => end(e.target.value)}
            />
          </label>
          {from || to ? (
            <button
              disabled={pending}
              onClick={() => {
                start('')
                end('')
              }}
            >
              {t('Clear range', 'Сбросить интервал')}
            </button>
          ) : (
            <span>
              {t(
                'Empty dates include all retained events.',
                'Пустые даты включают всю доступную историю.',
              )}
            </span>
          )}
        </div>
      )}
      {pending && (
        <p role="status">
          {t(
            'Comparing both versions. Ingestion continues…',
            'Сравниваем версии. Приём событий продолжается…',
          )}
        </p>
      )}
      {message && (
        <p className="impact-fail" role="alert">
          {message}
          {line && props.selectLine && lineSelection(draft, line) && (
            <>
              {' '}
              <button type="button" onClick={() => props.selectLine?.(line)}>
                {t('Go to line ', 'К строке ')}
                {line}
              </button>
            </>
          )}
        </p>
      )}
      {check && <ImpactReport key={check.id} {...props} check={check} />}
    </section>
  )
}

export function SiteFilters({
  state,
  refresh,
  revoke,
  service,
}: {
  state: State
  refresh: number
  revoke: () => void
  service?: string
}) {
  const t = translate(useRussian())
  const { selected: event, open, close } = useEvidence<{ id: string; revision: string }>()
  const read = useRead<Monitor[]>(
    '/rule-impact/monitors',
    revoke,
    refresh,
    10000,
    JSON.stringify([state.workspace, state.actor, state.role, service]),
  )
  if (read?.failed)
    return (
      <p role="alert" className="impact-monitor-error">
        {t('Unable to refresh active filters.', 'Не удалось обновить действующие фильтры.')}
      </p>
    )
  const filters = read?.data?.filter((row) => !service || row.service === service)
  if (!filters?.length) return null
  return (
    <div className="impact-monitors">
      <h3>{t('Monitoring new events', 'Наблюдение за новыми событиями')}</h3>
      {filters.map((m) => (
        <details key={m.revision}>
          <summary>
            <strong>{m.service}</strong> · {m.title} · {t('Matches', 'Совпадения')} {m.matches}
          </summary>
          <p>
            {t('After position', 'После позиции')} #{m.through} · {utc(m.at)} · {m.reviewer}
          </p>
          {m.rule_id && (
            <p className="impact-filter-id">
              {t('Rule ID', 'ID правила')} <code>{m.rule_id}</code>.{' '}
              {t(
                'A new revision replaces this filter across the service. To keep several routes, list them together in the route field.',
                'Новая редакция заменит этот фильтр для всего сервиса. Чтобы сохранить несколько маршрутов, перечислите их в одном поле route.',
              )}
            </p>
          )}
          <p>
            {t(
              'Latest retained matches. This filter does not send alerts.',
              'Последние сохранённые совпадения. Этот фильтр не отправляет уведомления.',
            )}
          </p>
          <div className="impact-event-list">
            {m.recent.map((id) => (
              <button
                className="impact-event"
                key={id}
                title={id}
                onClick={(e) => open({ id, revision: m.revision }, e.currentTarget)}
              >
                {id.slice(-14)}
              </button>
            ))}
          </div>
          {event?.revision === m.revision && m.recent.includes(event.id) && (
            <Evidence
              workspace={state.workspace}
              id={event.id}
              service={m.service}
              role={state.role}
              journal={state.source === 'service-journal'}
              revoke={revoke}
              close={close}
            />
          )}
          <pre>{m.rule}</pre>
        </details>
      ))}
    </div>
  )
}

export function ImpactHistory(props: ImpactScope) {
  const { workspace, actor, role, profile } = props.state
  return <HistoryList key={JSON.stringify([workspace, actor, role, profile])} {...props} />
}

function HistoryList(props: ImpactScope) {
  const { state, revoke } = props
  const [search, filter] = useState('')
  const t = translate(useRussian())
  const [selected, open] = useState('')
  const [revision, refresh] = useState(0)
  const list = useRead<Summary[]>(
    '/rule-impact',
    revoke,
    revision,
    state.profile === 'team' ? 10000 : 0,
    state.workspace + '/checks',
  )
  const items = list?.data || []
  const matching = filterChecks(items, search)
  const current = matching.find((row) => row.id === selected)
  const record = useRead<Check>(
    current ? '/rule-impact/' + current.id : '',
    revoke,
    revision,
    0,
    [state.workspace, selected, current?.stage, Boolean(current?.needs_recheck)].join('/'),
  )
  if (!list && !state.workspace.startsWith('svc-')) return null
  const awaiting = (item: Summary) =>
    item.stage === 'pending' && !item.needs_recheck && Date.parse(item.expires_at) > Date.now()
  const pending = matching.filter(awaiting)
  const inspect =
    record?.data?.workspace === state.workspace &&
    record.data.id === current?.id &&
    record.data.stage === current.stage &&
    Boolean(record.data.needs_recheck) === Boolean(current.needs_recheck)
      ? record.data
      : undefined
  return (
    <section className="impact-history" aria-label={t('Rule check history', 'История проверки правил')}>
      <div className="impact-line">
        <h2>
          <Users size={17} />
          {t('Checks and approvals', 'Проверки и согласования')}
        </h2>
        <button className="ghost" onClick={() => refresh((n) => n + 1)}>
          <RotateCcw size={14} />
          {t('Refresh checks', 'Обновить проверки')}
        </button>
      </div>
      {state.profile === 'team' && !!items.length && !list?.failed && (
        <div className="impact-finder">
          <label>
            {t('Find by check ID', 'Найти по ID проверки')}
            <input
              type="search"
              value={search}
              autoComplete="off"
              spellCheck={false}
              maxLength={64}
              onChange={(e) => {
                open('')
                filter(e.target.value)
              }}
            />
          </label>
          {search && (
            <button
              type="button"
              className="ghost"
              onClick={() => {
                open('')
                filter('')
              }}
            >
              {t('Show all checks', 'Все проверки')}
            </button>
          )}
        </div>
      )}
      {search && !!items.length && !matching.length && !list?.failed && (
        <p role="status">
          {t(
            'No matching check in this workspace’s recent history.',
            'Среди последних проверок этого пространства такого ID нет.',
          )}
        </p>
      )}
      {!!pending.length && (
        <p>
          {t('Waiting for a second employee', 'Ожидают второго сотрудника')} · {pending.length}
        </p>
      )}
      {list?.failed ? (
        <p role="alert">
          {t('Check history unavailable. Retry.', 'История проверок недоступна. Повторите запрос.')}
        </p>
      ) : list && !items.length ? (
        <p>
          {t(
            'Run Check impact to keep the comparison here.',
            'Здесь появятся результаты сравнения после нажатия «Проверить изменения».',
          )}
        </p>
      ) : null}
      {state.source === 'service-journal' && (
        <SiteFilters state={state} revoke={revoke} refresh={revision} />
      )}
      <div className="impact-archive">
        {[...pending, ...matching.filter((item) => !awaiting(item))].map((row) => (
          <div key={row.id}>
            <button
              className="impact-row"
              data-status={row.status}
              data-recheck={row.needs_recheck}
              aria-expanded={row.id === selected}
              onClick={() => open(row.id === selected ? '' : row.id)}
            >
              <ChevronRight size={15} />
              <span>
                <strong>
                  {row.needs_recheck
                    ? t('New check required', 'Требуется новая проверка')
                    : row.stage === 'pending' && !awaiting(row)
                      ? t('Review expired', 'Согласование просрочено')
                      : row.stage !== 'checked'
                        ? stageName(row.stage, t)
                        : resultName(row.status, t)}
                </strong>
                <small>{utc(row.checked_at)}</small>
              </span>
              <span>
                {row.service || row.case_id.slice(0, 13)}
                <small>
                  {row.author} · {row.id.slice(0, 9)}
                </small>
              </span>
            </button>
            {row.id === selected &&
              (inspect ? (
                <ImpactReport
                  {...props}
                  archived
                  key={row.id + row.stage}
                  check={inspect}
                  refresh={() => refresh((n) => n + 1)}
                />
              ) : (
                <p role="status">
                  {record?.failed
                    ? t('Check unavailable.', 'Проверка недоступна.')
                    : t('Loading check…', 'Загружаем проверку…')}
                </p>
              ))}
          </div>
        ))}
      </div>
    </section>
  )
}
