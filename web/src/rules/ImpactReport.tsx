import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import {
  ArrowRight,
  CheckCircle2,
  CircleAlert,
  ExternalLink,
  FileSearch,
  ShieldCheck,
  X,
} from 'lucide-react'
import { AccessError, APIError, request, type EventRecord, type State } from '../api'
import { useRussian } from '../language'
import { conditionLabel } from './diagnostic'
import { serviceSelection } from '../serviceLink'
import { eventLink, translate, type Text } from '../services/model'
import { useRead } from '../services/client'
import {
  differences,
  inSelectedCase,
  permits,
  utc,
  type Change,
  type Check,
  type Summary,
  type TestVerdict,
} from './impact'

type Common = { state: State; revoke: () => void; done: (workspace: string) => void }
type ReportProps = Common & { check: Check; archived?: boolean; refresh?: () => void }
type OpenEvent = (id: string, source: HTMLButtonElement) => void

function focusInView(element: HTMLElement | null) {
  if (!element?.isConnected || !element.getClientRects().length) return
  element.focus({ preventScroll: true })
  element.scrollIntoView({ block: 'nearest' })
}

// One event can occur in the critical list, a saved test and the detailed
// changes. Restore the exact control only on explicit dismissal, once the
// evidence panel has been removed and the list has settled.
export function useEvidence<T>() {
  const [selected, set] = useState<T>()
  const source = useRef<HTMLButtonElement | null>(null)
  useLayoutEffect(() => {
    if (selected || !source.current) return
    focusInView(source.current)
    source.current = null
  }, [selected])
  function open(item: T, button: HTMLButtonElement) {
    source.current = button
    set(item)
  }
  return { selected, open, close: () => set(undefined) }
}

export function resultName(status: Summary['status'], t: Text) {
  return {
    pass: t('Checks passed', 'Проверка пройдена'),
    regression: t('Regression found', 'Обнаружена регрессия'),
    insufficient_data: t('Insufficient data', 'Недостаточно данных'),
  }[status]
}

export function stageName(stage: Summary['stage'], t: Text) {
  return {
    active: t('Applied', 'Применено'),
    pending: t('Awaiting review', 'Ожидает согласования'),
    rejected: t('Declined', 'Отклонено'),
    checked: t('Compared', 'Сравнение'),
    superseded: t('Replaced by a newer check', 'Есть более новая проверка'),
  }[stage]
}

function limitation(reason: string, t: Text) {
  const known: Record<string, string> = {
    expectations_outside_range: t(
      'The range excludes marked events. Widen the time window.',
      'Отмеченные события вне интервала. Расширьте диапазон.',
    ),
    source_gap: t(
      'The source reported rejected rows or a gap.',
      'Источник сообщил о пропусках или отклонённых записях.',
    ),
    source_missing: t(
      'One of the paired sources has no records.',
      'Нет записей одного из двух источников.',
    ),
    source_unavailable: t(
      'A required reader is inactive or delayed.',
      'Необходимый источник отключён или отстаёт.',
    ),
    history_expired: t(
      'Earlier records have expired. Check a saved test instead.',
      'Часть истории удалена по сроку хранения. Выберите сохранённый тест.',
    ),
    scope_changed: t(
      'Evidence or labels changed during analysis. Run it again.',
      'Данные или разметка изменились во время проверки. Повторите её.',
    ),
    base_source_missing: t(
      'No events match the original log source.',
      'Нет данных источника исходного правила.',
    ),
    candidate_source_missing: t(
      'No events match the proposed log source.',
      'Нет данных источника черновика.',
    ),
    base_reader_missing: t(
      'No HTTP records from the reader selected by the original rule. Check the range and source.',
      'Нет HTTP-записей от источника, заданного в исходном правиле. Проверьте интервал и источник.',
    ),
    candidate_reader_missing: t(
      'No HTTP records from the reader selected by the draft. Check the reader condition and range.',
      'Нет HTTP-записей от источника, заданного в черновике. Проверьте условие reader и интервал.',
    ),
    base_source_id_missing: t(
      'No HTTP records match the source selected by the original rule. Check source_id, reader and the time range.',
      'Нет HTTP-записей для источника исходного правила. Сверьте source_id, reader и интервал.',
    ),
    candidate_source_id_missing: t(
      'No HTTP records match the source selected by the draft. Check source_id, reader and the time range.',
      'Нет HTTP-записей для источника черновика. Сверьте source_id, reader и интервал.',
    ),
    base_field_missing: t(
      'The original rule needs an absent field.',
      'Для исходного правила не хватает поля.',
    ),
    candidate_field_missing: t('The draft needs an absent field.', 'Для черновика не хватает поля.'),
    no_events: t('No records in this range.', 'За этот интервал записей нет.'),
    partial_case: t(
      'The case contains only part of the evidence.',
      'В деле сохранилась только часть данных.',
    ),
    superseded_case: t('This case was superseded.', 'Это дело заменено новой версией.'),
    unsupported_live_source: t(
      'Live device journals are outside this comparison profile.',
      'Журналы устройств не поддерживаются в этом режиме сравнения.',
    ),
    saved_test_incomplete: t(
      'A saved test has insufficient coverage.',
      'Для сохранённого теста не хватает данных.',
    ),
    test_detail_limit: t(
      'Insufficient data. Saved test explanations reached the shared 4 MiB limit. Some failures are missing from the lists.',
      'Недостаточно данных. Пояснения к сохранённым тестам достигли общего лимита 4 МиБ. В списках показаны не все ошибки.',
    ),
  }
  if (reason.endsWith('field_not_string'))
    return t(
      'A field used in the rule contains a non-string value.',
      'Условие проверяет строку, а поле содержит другой тип данных.',
    )
  if (!known[reason] && reason.endsWith('_limit'))
    return t(
      'Comparison limit reached. Reduce the time window or the evidence set.',
      'Достигнут лимит проверки. Сократите интервал или выборку.',
    )
  return known[reason] ?? reason
}

function Reason({ change, t, saved }: { change: Change; t: Text; saved?: boolean }) {
  const conditions = differences(change)
  const side =
    change.kind !== 'added'
      ? t('Draft', 'Черновик')
      : saved
        ? t('Saved rule', 'Правило теста')
        : t('Baseline', 'Исходное правило')
  if (!conditions.length)
    return (
      <span>
        {side} ·{' '}
        {change.kind === 'unexpected'
          ? t('All conditions matched', 'Все условия совпали')
          : change.reason.startsWith('Source mismatch')
            ? t('Different log source', 'Другой источник данных')
            : change.reason}
      </span>
    )
  return (
    <span className="impact-reasons">
      {conditions.map((p, i) => (
        <span key={i}>
          {side} ·{' '}
          {p.state === 'missing' ? (
            <>
              <code>{p.field}</code> {t('is missing', 'отсутствует')}
            </>
          ) : (
            <>
              {t('Condition failed', 'Не выполнено условие')}{' '}
              <code>
                {p.field} {t(p.op, conditionLabel(p.op, true))} {p.expected}
              </code>
            </>
          )}
        </span>
      ))}
    </span>
  )
}

function journalLink(event: EventRecord, service?: string, environment?: string) {
  if (
    !service ||
    event.source !== 'service-journal' ||
    event.product !== 'bluesoc-service' ||
    event.attrs?.service !== service ||
    typeof event.attrs.environment !== 'string' ||
    !event.attrs.environment ||
    typeof event.attrs.source_id !== 'string' ||
    !event.attrs.source_id ||
    (environment && event.attrs.environment !== environment)
  )
    return
  const href = eventLink(event.workspace, service, event.id)
  if (href && serviceSelection(href)?.event === event.id) return href
}

export function Evidence({
  workspace,
  id,
  revoke,
  close,
  service,
  environment,
  role,
  journal,
  change,
  test,
}: {
  workspace: string
  id: string
  revoke: () => void
  close: () => void
  service?: string
  environment?: string
  role: State['role']
  journal: boolean
  change?: Change
  test?: TestVerdict
}) {
  const t = translate(useRussian())
  const item = useRead<{ event: EventRecord }>(
    '/events/detail?id=' + encodeURIComponent(id),
    revoke,
    0,
    0,
    workspace + '/' + id,
  )
  const event = item?.data?.event
  const href = journal && event && journalLink(event, service, environment)
  const region = useRef<HTMLDivElement>(null)
  useEffect(() => {
    region.current?.focus()
  }, [id])
  useLayoutEffect(() => {
    // The loading message can fit below the test verdict while the actual
    // fields do not. Align once on receipt only if focus is still here.
    const panel = region.current
    if (item && panel && document.activeElement === panel) panel.scrollIntoView({ block: 'nearest' })
  }, [item])
  const fields = new Set([...(change?.before ?? []), ...(change?.after ?? [])].map((v) => v.field))
  if (fields.has('http_status_class')) fields.add('status')
  return (
    <div
      tabIndex={-1}
      ref={region}
      className="impact-evidence"
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          close()
        }
      }}
    >
      <div className="impact-line">
        <strong>{t('Event evidence', 'Доказательство')}</strong>
        <button
          className="ghost"
          aria-label={t('Close evidence', 'Закрыть доказательство')}
          onClick={close}
        >
          <X size={16} />
        </button>
      </div>
      {test && (
        <p>
          {t('Saved test', 'Сохранённый тест')} · {test.route && <>{test.route} · </>}
          <code>{test.id}</code>
        </p>
      )}
      <code>{id}</code>
      {!item ? (
        <p role="status">{t('Loading…', 'Загрузка…')}</p>
      ) : item.failed ||
        !event ||
        event.workspace !== workspace ||
        event.id !== id ||
        (service && service !== event.host) ? (
        <p role="alert">
          {t('The record is no longer available here.', 'Запись больше недоступна в этом пространстве.')}
        </p>
      ) : (
        <>
          <p>
            {utc(event.ts)} · {event.host} · {event.kind} · {event.source}
          </p>
          {change && <Reason change={change} t={t} saved={!!test} />}
          <dl>
            {Object.entries(event.attrs)
              .filter(([name]) => !fields.size || fields.has(name))
              .map(([name, value]) => (
                <div key={name}>
                  <dt>{name}</dt>
                  <dd>
                    <code>{String(value)}</code>
                  </dd>
                </div>
              ))}
          </dl>
          {change && (
            <details>
              <summary>{t('All conditions', 'Все условия')}</summary>
              {(
                [
                  [
                    test ? t('Saved rule', 'Правило теста') : t('Baseline', 'Исходное правило'),
                    change.before,
                  ],
                  [t('Draft', 'Черновик'), change.after],
                ] as const
              ).map(([name, conditions]) => (
                <div key={name}>
                  {conditions.map((p, i) => (
                    <p key={i}>
                      <b>{name}</b> ·{' '}
                      <code>
                        {p.field} {t(p.op, conditionLabel(p.op, true))} {p.expected}
                      </code>{' '}
                      ·{' '}
                      {p.state === 'pass'
                        ? t('matched', 'совпало')
                        : p.state === 'missing'
                          ? t('missing', 'нет поля')
                          : t('failed', 'не совпало')}
                    </p>
                  ))}
                </div>
              ))}
            </details>
          )}
          {href && (
            <p className="impact-log-link">
              <a href={href} target="_blank" rel="noopener noreferrer">
                {t('Open service log in a new tab', 'Открыть журнал сервиса в новой вкладке')}{' '}
                <ExternalLink size={13} aria-hidden="true" />
              </a>
              {role !== 'local' &&
                t('You may need to sign in again.', 'Может потребоваться повторный вход.')}
            </p>
          )}
        </>
      )}
    </div>
  )
}

function CheckID({ id, t }: { id: string; t: Text }) {
  return (
    <p className="impact-check-id">
      {t('Check ID', 'ID проверки')} · <code>{id}</code>
    </p>
  )
}

function ScopeDetails({ check, t }: { check: Check; t: Text }) {
  const scope =
    check.scope === 'test'
      ? t('Saved test', 'Сохранённый тест')
      : check.scope === 'case'
        ? t('Case events', 'События дела')
        : check.service
          ? t('Service history', 'История сервиса')
          : t('Workspace history', 'История пространства')
  const routes = [
    ...new Set(
      check.tests.filter((test) => inSelectedCase(check, test) && test.route).map((test) => test.route),
    ),
  ].sort()
  return (
    <div className="impact-selection">
      <p>
        {t('Evidence scope', 'Набор событий')} · {scope}
        {check.scope === 'history' && (
          <>
            <br />
            {utc(check.report.from)} → {utc(check.report.to)}
          </>
        )}
      </p>
      <p>
        {t('Case', 'Дело')} · <code>{check.case_id}</code>
        {!!routes.length && (
          <>
            {' '}
            · <code>{routes.join(', ')}</code>
          </>
        )}
        {check.input.test_id && (
          <>
            <br />
            {t('Test', 'Тест')} · <code>{check.input.test_id}</code>
          </>
        )}
      </p>
      <p>
        {t('Labels for this comparison', 'Разметка для этого сравнения')}
        <br />
        {t('Required', 'Обязательные')} · {check.positive.length} · {t('Excluded', 'Исключённые')} ·{' '}
        {check.negative.length}
      </p>
    </div>
  )
}

function Disclosure({ check, t }: { check: Check; t: Text }) {
  const { report: r } = check
  return (
    <details className="impact-details">
      <summary>{t('Evidence, versions and limits', 'Выборка, версии и ограничения')}</summary>
      <p>
        {check.workspace} ·{' '}
        {check.service && (
          <>
            {check.service} · {check.environment} ·{' '}
          </>
        )}
        {check.author} · {check.role}
      </p>
      <CheckID id={check.id} t={t} />
      <ScopeDetails check={check} t={t} />
      <p>
        {check.scope !== 'history' && (
          <>
            {utc(r.from)} → {utc(r.to)}
            <br />
          </>
        )}
        {t('Checked', 'Проверено')} {utc(check.checked_at)}
      </p>
      <dl>
        <div>
          <dt>{t('Snapshot', 'Снимок')}</dt>
          <dd>
            <code>{r.snapshot}</code>
          </dd>
        </div>
        <div>
          <dt>{t('Expectations', 'Ожидания')}</dt>
          <dd>
            <code>{check.expectations_digest}</code>
          </dd>
        </div>
        <div>
          <dt>{t('Revision', 'Редакция')}</dt>
          <dd>
            <code>{check.active_version}</code>
          </dd>
        </div>
        <div>
          <dt>{t('Position', 'Позиция')}</dt>
          <dd>{check.high_water}</dd>
        </div>
        <div>
          <dt>{t('Engine', 'Движок')}</dt>
          <dd>
            {r.engine} · {r.mapping}
            {check.coverage && ' · ' + check.coverage}
          </dd>
        </div>
      </dl>
      {(
        [
          [t('Baseline', 'Исходное правило'), check.active_rule, r.base_digest],
          [t('Draft', 'Черновик'), check.input.rule, r.candidate_digest],
        ] as const
      ).map(([side, text, digest]) => (
        <details key={side}>
          <summary>
            {side} · SHA-256 · {digest.slice(0, 12)}
          </summary>
          <code>{digest}</code>
          <pre>{text}</pre>
        </details>
      ))}
      <p>
        {t(
          'These counts describe individual matches. Grouping, incident totals and notification volume were not simulated.',
          'Здесь подсчитаны совпадения по отдельным событиям. Группировка, число инцидентов и уведомлений не моделировались.',
        )}
      </p>
    </details>
  )
}

function Decision({ check, state, revoke, done, archived, refresh }: ReportProps) {
  const t = translate(useRussian())
  const [confirm, ask] = useState<'activate' | 'submit' | 'reject'>()
  const [decision, set] = useState<Summary>()
  const [message, error] = useState('')
  const [busy, wait] = useState(false)
  const [expired, expire] = useState(false)
  const question = useRef<HTMLDivElement>(null)
  const questionID = useId()
  const accept = useRef<HTMLButtonElement>(null)
  const decline = useRef<HTMLButtonElement>(null)
  const previous = useRef<typeof confirm>(undefined)
  useLayoutEffect(() => {
    // Opening the review must not put a second Enter on the confirming action.
    if (confirm) focusInView(question.current)
    else if (previous.current)
      focusInView(previous.current === 'reject' ? decline.current : accept.current)
    previous.current = confirm
  }, [confirm])
  const controller = useRef<AbortController | undefined>(undefined)
  useEffect(() => {
    const timer = setTimeout(() => expire(true), Math.max(0, Date.parse(check.expires_at) - Date.now()))
    return () => {
      clearTimeout(timer)
      controller.current?.abort()
    }
  }, [check.id])
  function openCopy(destination: string) {
    return (
      <button onClick={() => done(destination)}>
        {t('Open the copy', 'Открыть копию')} <ArrowRight size={14} />
      </button>
    )
  }
  if (decision)
    return (
      <div role="status" className="impact-confirmed">
        <strong>{stageName(decision.stage, t)}</strong>
        {decision.destination && openCopy(decision.destination)}
        {decision.through !== undefined && (
          <p>
            {t('Applies after position', 'Действует после позиции')} #{decision.through}
          </p>
        )}
        {decision.stage === 'pending' && (
          <>
            <CheckID id={decision.id} t={t} />
            <p>
              {t(
                'A different employee with the Approver role can find this ID in Tests → Checks and approvals.',
                'Другой сотрудник с ролью согласующего может найти этот ID в разделе «Тесты → Проверки и согласования».',
              )}
            </p>
            <p>
              {t('Review by', 'Согласовать до')} {utc(check.expires_at)}
            </p>
          </>
        )}
      </div>
    )
  if (message)
    return (
      <p role="alert" className="impact-fail">
        {message}
      </p>
    )
  if (check.needs_recheck) return null
  if (check.stage === 'superseded') return <p>{stageName(check.stage, t)}</p>
  if (check.stage === 'active' || check.stage === 'rejected')
    return (
      <p>
        {stageName(check.stage, t)} · {check.reviewer}{' '}
        {check.through !== undefined && <>· #{check.through}</>}
        {check.stage === 'active' &&
          check.action === 'copy' &&
          check.destination &&
          state.profile === 'lite' &&
          state.workspaces.includes(check.destination) && (
            <span className="impact-confirmed">{openCopy(check.destination)}</span>
          )}
      </p>
    )
  if (check.status !== 'pass')
    return (
      <p className="impact-blocked">
        <ShieldCheck size={16} />
        {t(
          'Activation blocked. The active rule is unchanged.',
          'Активация заблокирована. Действующее правило не изменено.',
        )}
      </p>
    )
  if (check.action === 'inspect' || check.required_here !== true)
    return (
      <p>
        {check.training
          ? t(
              'Training evidence. This check cannot enable a live filter.',
              'Учебные данные. Включить рабочий фильтр по этой проверке нельзя.',
            )
          : check.required_here !== true
            ? t(
                'Inspection only. This report does not confirm a required event from this case. Save a test for this case and compare again.',
                'Только просмотр. В отчёте не подтверждено обязательное событие из этого дела. Сохраните тест по этому делу и повторите сравнение.',
              )
            : t(
                'Comparison only. No rule change is available in this scope.',
                'Доступно только сравнение. В этой области изменение правила недоступно.',
              )}
      </p>
    )
  if (expired || Date.now() >= Date.parse(check.expires_at))
    return (
      <p>{t('The review expired. Run a new comparison.', 'Проверка устарела. Повторите сравнение.')}</p>
    )
  if (archived && check.stage !== 'pending') return null
  if (!permits(check, state, Date.now()))
    return check.stage === 'pending' ? (
      <p>{t('Awaiting a second employee.', 'Ожидается решение второго сотрудника.')}</p>
    ) : null
  const review = check.stage === 'pending'
  const submit = check.action === 'submit' && !review
  const routes = [...new Set(check.tests.flatMap((test) => (test.route ? [test.route] : [])))].sort()
  const label = review
    ? t('Review and approve', 'Проверить и согласовать')
    : submit
      ? t('Send for review', 'На согласование')
      : check.action === 'copy'
        ? t('Create a replay copy', 'Создать копию для проверки')
        : check.action === 'stream'
          ? t('Apply to future batches', 'Применить к новым пакетам')
          : t('Monitor new events', 'Отслеживать новые события')
  async function decide() {
    if (!confirm || busy || !permits(check, state, Date.now())) return
    const ctrl = new AbortController()
    controller.current = ctrl
    wait(true)
    try {
      const reply = await request<Summary>(
        '/rule-impact/' + check.id + '/' + confirm,
        { confirm: true, input: check.input },
        'POST',
        { 'If-Match': check.confirmation },
        ctrl.signal,
      )
      if (ctrl.signal.aborted) return
      if (reply.id !== check.id || reply.workspace !== state.workspace)
        throw Error('Unexpected confirmation')
      set(reply)
      refresh?.()
    } catch (e) {
      if (ctrl.signal.aborted) return
      if (e instanceof AccessError) {
        revoke()
        return
      }
      error(
        e instanceof APIError && e.status === 409
          ? t(
              'This review is out of date. Check the latest decision in Tests. The author must run Check impact again before a new confirmation.',
              'Проверка устарела. Сверьте последнее решение в разделе «Тесты». Перед новым подтверждением автору нужно снова нажать «Проверить изменения».',
            )
          : t(
              'Confirmation could not be verified. Inspect the latest decision in Tests before retrying.',
              'Нет подтверждения. Перед повтором сверьте последнее решение в разделе «Тесты».',
            ),
      )
    } finally {
      if (!ctrl.signal.aborted) wait(false)
    }
  }
  return (
    <div className="impact-actions">
      {check.service && confirm !== 'reject' && (
        <div className="impact-scope">
          <strong>
            {t('One filter per service and rule ID', 'Один фильтр на сервис и ID правила')}
          </strong>
          <p>
            <code>{check.service}</code> · <code>{check.rule_id}</code>
          </p>
          <p>
            {t(
              'Activation replaces any filter with this ID across the service. Include all routes you want to keep in a single route list.',
              'Активация заменит фильтр с этим ID для всего сервиса. Укажите все нужные маршруты одним списком в поле route.',
            )}
          </p>
          {routes.length > 1 && (
            <p>
              {t('Routes in saved tests', 'Маршруты из сохранённых тестов')} ·{' '}
              <code>route: [{routes.map((route) => JSON.stringify(route)).join(', ')}]</code>
            </p>
          )}
        </div>
      )}
      {confirm ? (
        <div
          ref={question}
          role="group"
          aria-labelledby={questionID}
          className="impact-question"
          tabIndex={-1}
          onKeyDown={(e) => {
            if (!busy && e.key === 'Escape') {
              e.preventDefault()
              e.stopPropagation()
              ask(undefined)
            }
          }}
        >
          <p id={questionID}>
            {confirm === 'reject'
              ? t(
                  'Decline this draft and leave the current rule in place?',
                  'Отклонить этот черновик и сохранить действующее правило?',
                )
              : submit
                ? t(
                    'Submit the exact draft and snapshot to a second employee? This does not activate it.',
                    'Передать этот черновик и снимок второму сотруднику? Правило останется прежним.',
                  )
                : check.action === 'copy'
                  ? t(
                      'Replay the whole workspace in a new private copy? The source workspace stays unchanged.',
                      'Повторить анализ всего пространства в отдельной копии? Исходное пространство останется без изменений.',
                    )
                  : check.action === 'stream'
                    ? t(
                        'Start a new group of cases after committed line',
                        'Начать новую группу дел после зафиксированной строки',
                      ) +
                      ' #' +
                      check.high_water +
                      '?'
                    : t(
                        'Record future matches for this service after confirmation? This separate filter leaves past cases, incident thresholds, traffic and notifications unchanged.',
                        'Сохранять совпадения для этого сервиса с момента подтверждения? Отдельный фильтр сохранит прежние дела, пороги инцидентов, трафик и уведомления без изменений.',
                      )}
          </p>
          <p>
            <code>{check.report.candidate_digest.slice(0, 16)}</code> ·{' '}
            {check.service || check.workspace} · {check.author}
          </p>
          <button
            type="button"
            className="impact-confirm primary"
            disabled={busy}
            onClick={() => void decide()}
          >
            {busy ? t('Checking…', 'Проверяем…') : t('Confirm', 'Подтвердить')}
          </button>
          <button type="button" disabled={busy} onClick={() => ask(undefined)}>
            {t('Cancel', 'Отмена')}
          </button>
        </div>
      ) : (
        <>
          <button
            type="button"
            ref={accept}
            className="impact-decision"
            onClick={() => ask(submit ? 'submit' : 'activate')}
          >
            {label}
            <ArrowRight size={14} />
          </button>
          {review && (
            <button ref={decline} onClick={() => ask('reject')}>
              {t('Decline', 'Отклонить')}
            </button>
          )}
        </>
      )}
    </div>
  )
}

function PagedEvents({
  ids,
  open,
  changes,
  saved,
}: {
  ids: string[]
  open: OpenEvent
  changes: Map<string, Change>
  saved?: boolean
}) {
  const t = translate(useRussian())
  const [limit, set] = useState(12)
  return (
    <div className="impact-event-list">
      {ids.slice(0, limit).map((id) => {
        const change = changes.get(id)
        return (
          <div key={id}>
            <button
              type="button"
              className="impact-event"
              title={id}
              onClick={(e) => open(id, e.currentTarget)}
            >
              <FileSearch size={14} />
              <code>{id.length > 28 ? id.slice(0, 11) + '…' + id.slice(-8) : id}</code>
            </button>
            {change && <Reason change={change} t={t} saved={saved} />}
          </div>
        )
      })}
      {ids.length > limit && (
        <button type="button" onClick={() => set((v) => v + 24)}>
          {t('Show more', 'Показать ещё')} · {ids.length - limit}
        </button>
      )}
    </div>
  )
}

// A saved test uses its own frozen baseline. Open additional failures immediately,
// leaving conditions already covered in the selected evidence behind the summary.
function SavedResult({
  test,
  extra,
  open,
  origin,
}: {
  test: TestVerdict
  extra: boolean
  open: OpenEvent
  origin?: string
}) {
  const t = translate(useRussian())
  const [expanded, expand] = useState(extra || test.status === 'insufficient_data')
  const changes = expanded ? new Map(test.changes?.map((change) => [change.id, change])) : undefined
  const status =
    test.status === 'insufficient_data'
      ? t('Incomplete', 'Не хватает данных')
      : test.pass
        ? t('Passed', 'Пройден')
        : t('Failed', 'Не пройден')
  return (
    <details
      className="impact-saved-result"
      data-test-id={test.id}
      data-verdict={test.status}
      open={expanded}
      onToggle={(e) => expand(e.currentTarget.open)}
    >
      <summary>
        <span className="impact-test-name">
          <code>{test.route || test.id.slice(0, 12)}</code>
          {origin && <span className="impact-origin">{origin}</span>}
          <strong>{status}</strong>
        </span>
      </summary>
      {changes && (
        <>
          {test.status && (
            <p>
              {t('Required', 'Обязательные')} · {test.required} · {t('Excluded', 'Исключённые')} ·{' '}
              {test.excluded}
            </p>
          )}
          {test.limitations?.map((reason) => (
            <p className="impact-fail" key={reason}>
              {limitation(reason, t)}
            </p>
          ))}
          {!!test.missed.length && (
            <div className="impact-missed">
              <strong>
                {t('Required events missed', 'Пропущены обязательные события')} · {test.missed.length}
              </strong>
              <PagedEvents ids={test.missed} changes={changes} open={open} saved />
            </div>
          )}
          {!!test.unexpected.length && (
            <div className="impact-unexpected">
              <strong>
                {t('Excluded events matched', 'Сработало на исключённых событиях')} ·{' '}
                {test.unexpected.length}
              </strong>
              <PagedEvents ids={test.unexpected} changes={changes} open={open} saved />
            </div>
          )}
          <details className="impact-test-meta">
            <summary>{t('Test, case and versions', 'Тест, дело и версии')}</summary>
            <dl>
              <div>
                <dt>{t('Test', 'Тест')}</dt>
                <dd>
                  <code>{test.id}</code>
                </dd>
              </div>
              {test.case_id && (
                <div>
                  <dt>{t('Case', 'Дело')}</dt>
                  <dd>
                    <code>{test.case_id}</code>
                  </dd>
                </div>
              )}
              {test.snapshot && (
                <div>
                  <dt>{t('Snapshot', 'Снимок')}</dt>
                  <dd>
                    <code>{test.snapshot}</code>
                  </dd>
                </div>
              )}
              {test.base_digest && (
                <div>
                  <dt>{t('Saved rule', 'Правило теста')} · SHA-256</dt>
                  <dd>
                    <code>{test.base_digest}</code>
                  </dd>
                </div>
              )}
            </dl>
          </details>
          {!test.status && (
            <p>
              {t(
                'This earlier report has no saved test conditions. Compare again to see them.',
                'В старом отчёте нет условий теста. Повторите сравнение, чтобы их увидеть.',
              )}
            </p>
          )}
        </>
      )}
    </details>
  )
}

export function ImpactReport(props: ReportProps) {
  const { check, state, revoke, archived } = props
  const t = translate(useRussian())
  const r = check.report
  const { selected, open, close } = useEvidence<{ id: string; test?: TestVerdict }>()
  const [limit, more] = useState(12)
  const changes = new Map(r.changes.map((change) => [change.id, change]))
  const summary =
    check.status === 'pass' && !check.tests.length
      ? t('Comparison complete', 'Сравнение завершено')
      : resultName(check.status, t)
  const ok = check.status === 'pass' && !check.needs_recheck
  const missed = new Set(r.missed)
  const unexpected = new Set(r.unexpected)
  const selectEvent = (id: string, source: HTMLButtonElement, test?: TestVerdict) =>
    selected?.id === id && selected.test === test ? close() : open({ id, test }, source)
  const list = (ids: string[]) => <PagedEvents ids={ids} open={selectEvent} changes={changes} />
  return (
    <div className="impact-result" data-status={check.status} data-recheck={check.needs_recheck}>
      <div className="impact-title" role="status">
        {ok ? <CheckCircle2 size={19} /> : <CircleAlert size={19} />}
        <strong>
          {check.needs_recheck ? t('New check required', 'Требуется новая проверка') : summary}
        </strong>
        <span>
          {t('Events', 'Событий')} · {r.total.toLocaleString()}
        </span>
      </div>
      {check.needs_recheck && (
        <p>
          {t('Earlier result', 'Прежний результат')} · {summary}.{' '}
          {t(
            'The evidence requirements have changed. The author needs to compare the draft again before approval.',
            'Требования к данным изменились. Перед согласованием автору нужно заново проверить черновик.',
          )}
        </p>
      )}
      {check.training && <p>{t('Training only', 'Учебный набор')}</p>}
      {r.limitations.map((code) => (
        <p key={code} className="impact-fail">
          {limitation(code, t)}
        </p>
      ))}
      {check.status === 'insufficient_data' && (
        <p>
          {t(
            'Counts and lists cover the available evidence only.',
            'Количество и списки событий относятся только к доступным данным.',
          )}
        </p>
      )}
      <div className="impact-counts">
        <div>
          <b>
            {r.base_matches} <ArrowRight size={15} /> {r.candidate_matches}
          </b>
          <span>{t('Baseline → draft', 'Исходное правило → черновик')}</span>
        </div>
        <div>
          <b>{r.retained.length}</b>
          <span>{t('Kept', 'Осталось')}</span>
        </div>
        <div>
          <b>{r.removed.length ? '−' + r.removed.length : '0'}</b>
          <span>{t('Lost', 'Убрано')}</span>
        </div>
        <div>
          <b>{r.added.length ? '+' + r.added.length : '0'}</b>
          <span>{t('New', 'Добавлено')}</span>
        </div>
      </div>
      {!!r.missed.length && (
        <div className="impact-critical">
          <strong>
            {t('Required events missed', 'Пропущены обязательные события')} · {r.missed.length}
          </strong>
          {list(r.missed)}
        </div>
      )}
      {!!r.unexpected.length && (
        <div className="impact-critical">
          <strong>
            {t('Excluded events matched', 'Сработало на исключённых событиях')} · {r.unexpected.length}
          </strong>
          {list(r.unexpected)}
        </div>
      )}
      {!!check.tests.length && (
        <section className="impact-saved">
          <h3>
            {t('Saved tests passed', 'Пройдено сохранённых тестов')} ·{' '}
            {check.tests.filter((test) => test.pass).length}/{check.tests.length}
          </h3>
          <p>
            {t(
              'Each test uses its saved rule and snapshot. The counts above cover the selected events only.',
              'Каждый тест проверяется по своему правилу и снимку. В числах выше учтена только выбранная группа событий.',
            )}
          </p>
          {check.tests.map((test) => (
            <SavedResult
              key={test.id}
              test={test}
              origin={
                check.tests.length > 1 && inSelectedCase(check, test)
                  ? check.scope === 'test'
                    ? t('Selected test', 'Выбранный тест')
                    : t('From this case', 'Из этого дела')
                  : undefined
              }
              open={(id, source) => selectEvent(id, source, test)}
              extra={
                test.missed.some((id) => !missed.has(id)) ||
                test.unexpected.some((id) => !unexpected.has(id))
              }
            />
          ))}
        </section>
      )}
      {selected && (
        <Evidence
          key={JSON.stringify([selected.id, selected.test?.id])}
          workspace={state.workspace}
          service={check.service}
          environment={check.environment}
          role={state.role}
          journal={
            state.source === 'service-journal' && state.workspace === check.workspace && !check.training
          }
          id={selected.id}
          test={selected.test}
          change={
            selected.test
              ? selected.test.changes?.find((v) => v.id === selected.id)
              : changes.get(selected.id)
          }
          revoke={revoke}
          close={close}
        />
      )}
      {archived && check.stage === 'pending' && (
        <div className="impact-review">
          <h3>
            {check.needs_recheck
              ? t('Previous proposal', 'Предыдущая заявка')
              : t('Review the proposed rule', 'Проверьте предложенное правило')}
          </h3>
          <p>
            {check.author} · {check.service} · {check.environment}
          </p>
          <CheckID id={check.id} t={t} />
          <ScopeDetails check={check} t={t} />
          {!check.needs_recheck && (
            <p>
              {t('Review by', 'Согласовать до')} {utc(check.expires_at)}
            </p>
          )}
          <details>
            <summary>{t('Filter at check time', 'Фильтр на момент проверки')}</summary>
            <pre>{check.active_rule}</pre>
          </details>
          <pre>{check.input.rule}</pre>
        </div>
      )}
      <Decision {...props} />
      <details className="impact-details">
        <summary>{t('Review event changes', 'Изменения по событиям')}</summary>
        <p>
          {t(
            'New matches have no verdict unless labeled.',
            'Новые совпадения без разметки требуют оценки.',
          )}
        </p>
        {(
          [
            [t('Kept', 'Обе версии'), r.retained],
            [t('Baseline only', 'Только исходное правило'), r.removed],
            [t('Draft only', 'Только черновик'), r.added],
          ] as const
        ).map(([name, ids]) => (
          <div key={name}>
            <strong>
              {name} · {ids.length}
            </strong>
            {list(ids)}
          </div>
        ))}
      </details>
      <details className="impact-details">
        <summary>
          {t('Matches by service and hour', 'По сервисам и часам')} · {r.buckets.length}
        </summary>
        <p>
          {t(
            'Event matches only. Incident and notification totals depend on grouping.',
            'Считаются только совпадения. Число дел и уведомлений зависит от группировки.',
          )}
        </p>
        <table>
          <thead>
            <tr>
              <th>{t('Service', 'Сервис')}</th>
              <th>UTC</th>
              <th>{t('Baseline', 'Исходное правило')}</th>
              <th>{t('Draft', 'Черновик')}</th>
              <th>Δ</th>
            </tr>
          </thead>
          <tbody>
            {r.buckets.slice(0, limit).map((b) => (
              <tr key={b.service + ' ' + b.hour}>
                <td>{b.service || check.workspace}</td>
                <td>{b.hour.slice(0, 13).replace('T', ' ')}:00</td>
                <td>{b.base}</td>
                <td>{b.candidate}</td>
                <td>
                  {b.candidate > b.base ? '+' : ''}
                  {b.candidate - b.base}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {r.buckets.length > limit && (
          <button onClick={() => more((v) => v + 24)}>
            {t('Show more hours', 'Показать ещё часы')}
          </button>
        )}
      </details>
      <Disclosure check={check} t={t} />
    </div>
  )
}
