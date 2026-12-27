import { ArrowRight, ChevronRight, CircleAlert, Eye, TrafficCone } from 'lucide-react'
import type { State } from '../api'
import { SiteFilters } from '../rules/ImpactPanel'
import { humanizeStatus } from '../operations/model'
import { useRussian } from '../language'
import {
  coverageSources,
  fileCheck,
  intervalRate,
  observation,
  stamp,
  statusName,
  summary,
  translate,
  urgentCases,
} from './model'
import { storageProblem } from './storage-problems'
import { TrafficChart } from './traffic-chart'
import { SourceChecks, useReceipts } from './daily-status'
import { DeliverySummary, type OpenDelivery } from './delivery-summary'
import { EdgeSummary } from './edge-view'
import { LiveCheck } from './availability-panel'
import type { Receipt } from './client'
import { missingHTTP, recentLiveResponse, trafficCoverage } from './traffic'
import { ProtectionSummary, type ReadProps } from './protection-panel'
import { explain, ruleName, trainingPrefix } from './signals'
import type { Detail, Filters, Range, Section, Source } from './types'

export type Moves = ReadProps & {
  detail: Detail
  received?: Receipt
  addCheck?: () => void
  addHTTP?: () => void
  inspect: (id: string) => void
  logs: (filters: Filters, focused?: string) => void
  show: (section: Section) => void
}

export function HTTPGuide({
  addHTTP,
  importedEdge,
}: Pick<Moves, 'addHTTP'> & { importedEdge?: boolean }) {
  const t = translate(useRussian())
  return (
    <div className="svc-http-guide">
      <p>
        {importedEdge
          ? t(
              'No HTTP source. A dash means traffic is unmeasured. Cloudflare records can show several rule matches for a single request.',
              'Нет источника HTTP. Прочерк означает, что измерений трафика нет. В Cloudflare один запрос может соответствовать нескольким правилам.',
            )
          : t(
              'No HTTP reader. A dash means there is no traffic measurement. Local application checks do not count as visits.',
              'Нет источника HTTP. Прочерк означает, что измерений трафика нет. Локальные проверки приложения не считаются посещениями.',
            )}
      </p>
      <small>
        {t(
          'Use a configured Nginx or application reader for live traffic. A reviewed file provides a snapshot only.',
          'Для наблюдения за трафиком подключите настроенный источник Nginx или приложения. Проверенный файл даёт только снимок.',
        )}
      </small>
      {addHTTP && (
        <button type="button" onClick={addHTTP}>
          {t('Connect HTTP logs', 'Подключить журналы HTTP')}
          <ArrowRight size={15} />
        </button>
      )}
    </div>
  )
}

function Traffic({ detail, logs, addHTTP, chart }: Moves & { chart?: Range }) {
  const ru = useRussian()
  const t = translate(ru)
  const { traffic } = detail
  const number = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US', { maximumFractionDigits: 3 }).format
  const missing = missingHTTP(detail.service.sources, traffic.requests)
  const rate =
    detail.truncated || missing
      ? null
      : intervalRate(traffic, detail, trafficCoverage(detail) === 'live')
  const metrics: [string, string][] = [
    [t('Requests', 'Запросы'), number(traffic.requests)],
    [
      t('Requests / s', 'Запросов в секунду'),
      rate === null ? '—' : rate > 0 && rate < 0.001 ? t('<0.001', '<0,001') : number(rate),
    ],
    [
      t('Latency p95', 'Задержка p95'),
      traffic.requests ? number(traffic.p95_ms) + t(' ms', ' мс') : '—',
    ],
    ['5xx', number(traffic.errors)],
    [t('Limited', 'Ограничено'), number(traffic.limited)],
  ]
  const recorded = Object.values(traffic.by_decision || {}).reduce((sum, count) => sum + count, 0)
  const groups = [
    ['route', t('Routes', 'Маршруты'), traffic.by_route],
    ['status', t('HTTP status', 'Код HTTP'), traffic.by_status],
    ['method', t('Methods', 'Методы'), traffic.by_method],
    [
      'decision',
      t('Gateway decisions', 'Решения шлюза') +
        ' · ' +
        number(recorded) +
        ' / ' +
        number(traffic.requests),
      traffic.by_decision,
    ],
  ] as const
  return (
    <section className="svc-panel svc-stack">
      <div className="svc-spread">
        <h2>{t('Live traffic', 'Трафик')}</h2>
        <button type="button" className="ghost" onClick={() => logs({})}>
          {t('Open logs', 'Открыть журнал')}
          <ArrowRight size={16} />
        </button>
      </div>
      <dl className="svc-metrics">
        {metrics.map(([label, value]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>{missing ? '—' : value}</dd>
          </div>
        ))}
      </dl>
      {!!traffic.training_requests && (
        <p className="svc-warn">
          {t('Training requests included in these totals', 'В том числе запросов из учебных журналов')} ·{' '}
          {number(traffic.training_requests)}
        </p>
      )}
      {chart && (
        <div className="svc-daily-window svc-spread">
          <div>
            <small>
              {t(
                'Selected interval · the chart continues to update',
                'Выбранный интервал · график продолжает обновляться',
              )}
            </small>
            <time title={chart.from} dateTime={chart.from}>
              {stamp(chart.from)}
            </time>{' '}
            –{' '}
            <time title={chart.to} dateTime={chart.to}>
              {stamp(chart.to)}
            </time>
          </div>
          <button type="button" data-chart-return onClick={() => logs(chart)}>
            {t('Reopen interval', 'Снова открыть интервал')}
          </button>
        </div>
      )}
      {missing ? (
        <HTTPGuide addHTTP={addHTTP} importedEdge={!!detail.edge} />
      ) : (
        <TrafficChart detail={detail} logs={logs} />
      )}
      {traffic.requests > 0 && (
        <>
          <div className="svc-groups">
            {groups.map(([key, label, values]) => {
              const ordered = Object.entries(values || {}).sort((a, b) => b[1] - a[1])
              const row = ([name, count]: [string, number]) => (
                <li key={name}>
                  <button type="button" onClick={() => logs({ [key]: name })}>
                    <code>{name}</code>
                    <span>{number(count)}</span>
                  </button>
                </li>
              )
              return (
                <div key={key}>
                  <h3>{label}</h3>
                  {ordered.length ? (
                    <ul>{ordered.slice(0, 4).map(row)}</ul>
                  ) : (
                    <p>{t('No observations', 'Нет данных')}</p>
                  )}
                  {ordered.length > 4 && (
                    <details>
                      <summary>
                        {t('More', 'Ещё')} {ordered.length - 4}
                      </summary>
                      <ul>{ordered.slice(4).map(row)}</ul>
                    </details>
                  )}
                </div>
              )
            })}
          </div>
          <p>
            {t('Paired requests counted once', 'Связанные запросы учтены один раз')} ·{' '}
            {number(traffic.paired)}. {t('Ambiguous records', 'Неоднозначные записи')} ·{' '}
            {number(traffic.ambiguous)}.
          </p>
        </>
      )}
      <EdgeSummary
        from={detail.from}
        to={detail.to}
        sources={detail.service.sources}
        edge={detail.edge}
        open={(filters) => logs(filters)}
      />
    </section>
  )
}

function Visibility({ detail, show, logs, received, addCheck, sources }: Moves & { sources: Source[] }) {
  const t = translate(useRussian())
  const all = detail.service.sources || []
  const local = !!detail.service.availability || all.length !== sources.length
  const top = sources.slice(0, 3)
  return (
    <aside className="svc-panel svc-stack">
      <div className="svc-spread">
        <h2>{t('Coverage', 'Наблюдение и защита')}</h2>
        <button type="button" className="ghost" onClick={() => show('infrastructure')}>
          {t('Sources', 'Источники')}
          <ArrowRight size={16} />
        </button>
      </div>
      {!!sources.length && (
        <ul className="svc-links">
          {top.map((s) => (
            <li key={s.id}>
              <button
                type="button"
                onClick={() => (s.accepted ? logs({ source_id: s.id }) : show('infrastructure'))}
              >
                <span>
                  <strong>{s.id}</strong>
                  <small>{s.resource}</small>
                </span>
                <span className="svc-status" data-status={s.status}>
                  {statusName(s.status, t)}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {sources.length > top.length && (
        <button className="ghost" onClick={() => show('infrastructure')}>
          {t('View all sources', 'Все источники')} · {sources.length}
        </button>
      )}
      {local ? (
        <LiveCheck service={detail.service} to={detail.to} received={received} logs={logs} />
      ) : (
        <div className="svc-fact">
          <TrafficCone size={18} />
          <div>
            <h3>{t('Availability', 'Доступность')}</h3>
            <p>
              {recentLiveResponse(detail)
                ? t(
                    'A live reader recorded a 2xx response in this period. There is no independent uptime check.',
                    'За этот период потоковый источник зафиксировал ответ 2xx. Независимой проверки доступности нет.',
                  )
                : t(
                    'No independent check. The logs cannot confirm current availability.',
                    'Независимой проверки нет. По журналам нельзя подтвердить текущую доступность.',
                  )}
            </p>
          </div>
        </div>
      )}
      {addCheck && (
        <button className="ghost" type="button" onClick={addCheck}>
          {t('Add local check', 'Добавить локальную проверку')} <ArrowRight size={16} />
        </button>
      )}
      {!local && !addCheck && detail.capabilities.manage && !detail.capabilities.lab && (
        <details className="svc-connection-guide">
          <summary>{t('How to add a local check', 'Как добавить локальную проверку')}</summary>
          <p>
            {t(
              'Ask the operator to approve one application on the same host as Blue SOC using the private service configuration. The application needs a read-only GET /healthz response with the service label. After setup, refresh services and review the recurring check here.',
              'Попросите администратора разрешить одну локальную проверку в закрытой конфигурации сервиса. Приложение на том же сервере, что и Blue SOC, должно отвечать на GET /healthz без изменения данных и возвращать метку сервиса. После настройки обновите список и проверьте условия здесь.',
            )}
          </p>
        </details>
      )}
    </aside>
  )
}

export function Overview(
  props: Moves & {
    state: State
    brief: boolean
    changeView: (brief: boolean) => void
    chart?: Range
    openDelivery: OpenDelivery
  },
) {
  const { detail, show, inspect, logs, brief, changeView } = props
  const ru = useRussian()
  const t = translate(ru)
  const issue = urgentCases(detail.cases)[0]
  const sources = coverageSources(detail.service.sources || [])
  const monitoring = observation(sources, t)
  const { failed } = monitoring
  const source = failed.find((s) => storageProblem(s, t)) || failed[0]
  const storage = source && storageProblem(source, t)
  const notify = detail.capabilities.notify
  const receipts = useReceipts(props, notify || brief)
  return (
    <div className="svc-stack">
      <section
        className="svc-panel svc-daily-review"
        aria-label={t('Service status', 'Состояние сервиса')}
      >
        {notify && <DeliverySummary receipts={receipts} from={detail.from} open={props.openDelivery} />}
        <div className="svc-fact">
          <Eye size={18} />
          <div>
            <h3 data-tone={monitoring.tone}>{monitoring.label}</h3>
            <p>
              {t('Live readers responding', 'Активных источников')} · {monitoring.active}
            </p>
            {failed.length > 0 && (
              <p className="svc-warn">
                {t('Need attention', 'Проверить')} · {failed.length}
              </p>
            )}
            <button className="ghost" type="button" onClick={() => show('infrastructure')}>
              {t('Review sources', 'Сверить источники')} <ArrowRight size={15} />
            </button>
          </div>
        </div>
        <div className="svc-fact">
          <CircleAlert size={18} />
          <div>
            <h3 data-tone={detail.service.open_cases ? 'warn' : ''}>
              {t('Open cases', 'Открытые дела')} · {detail.service.open_cases}
            </h3>
            <p>
              {missingHTTP(detail.service.sources, detail.traffic.requests) ? (
                t('HTTP traffic unmeasured', 'Нет измерений HTTP')
              ) : (
                <>
                  {t('Requests', 'Запросы')} · {detail.traffic.requests} · 5xx · {detail.traffic.errors}
                </>
              )}
            </p>
            {!!detail.traffic.training_requests && (
              <small>
                {t('Training included', 'Учебных запросов')} · {detail.traffic.training_requests}
              </small>
            )}
            <button className="ghost" type="button" onClick={() => show('incidents')}>
              {t('Review cases', 'К делам')} <ArrowRight size={15} />
            </button>
          </div>
        </div>
        <ProtectionSummary {...props} open={() => show('protection')} />
        <div role="group" aria-label={t('Overview format', 'Формат обзора')} className="svc-daily-mode">
          <button type="button" aria-pressed={brief} onClick={() => changeView(true)}>
            {t('Brief summary', 'Краткая сводка')}
          </button>
          <button type="button" aria-pressed={!brief} onClick={() => changeView(false)}>
            {t('Technical details', 'Технические детали')}
          </button>
        </div>
        {props.state.role !== 'viewer' && (
          <SiteFilters
            key={detail.service.id}
            state={props.state}
            refresh={props.refresh}
            revoke={props.revoke}
            service={detail.service.id}
          />
        )}
      </section>
      {issue && (
        <section className="svc-notice svc-spread">
          <div className="svc-fact">
            <CircleAlert className="svc-warn" size={21} />
            <div>
              <h2>
                {trainingPrefix(issue, t)}
                {t('Review needed', 'Нужна проверка')} · {issue.route || ruleName(issue.rule, t)}
              </h2>
              <p>{explain(issue, ru).reason}</p>
              <small>
                {t('Severity', 'Уровень')} ·{' '}
                <strong data-tone={issue.severity}>{humanizeStatus(issue.severity, ru)}</strong> ·{' '}
                {stamp(issue.evidence_at || issue.updated_at)}
              </small>
            </div>
          </div>
          <button
            type="button"
            className="primary"
            data-case-entry={issue.id}
            onClick={() => inspect(issue.id)}
          >
            {t('Open incident', 'Открыть инцидент')}
            <ArrowRight size={16} />
          </button>
        </section>
      )}
      {source && (!issue || storage || brief) && (
        <section className="svc-notice svc-spread">
          <div>
            <h2>
              {source.id} · {statusName(source.status, t)}
            </h2>
            <p>
              {storage ||
                t(
                  'An incomplete source can hide activity. Check it before relying on these figures.',
                  'Часть активности может быть не видна. Проверьте источник, прежде чем опираться на цифры.',
                )}
            </p>
          </div>
          <button className={issue ? '' : 'primary'} onClick={() => show('infrastructure')}>
            {t('Check source', 'Проверить источник')}
            <ArrowRight size={16} />
          </button>
        </section>
      )}
      {brief ? (
        <SourceChecks {...props} receipts={receipts} />
      ) : (
        <>
          <div className="svc-layout">
            <Traffic {...props} />
            <Visibility {...props} sources={sources} />
          </div>
          <section className="svc-panel">
            <div className="svc-spread">
              <h2>{t('Recent evidence', 'Последние записи')}</h2>
              <button type="button" className="ghost" onClick={() => logs({})}>
                {t('Explore logs', 'Исследовать журнал')}
                <ArrowRight size={16} />
              </button>
            </div>
            {detail.events?.length ? (
              <ul className="svc-list">
                {detail.events.slice(0, 4).map((event) => (
                  <li key={event.id}>
                    <button onClick={() => logs({}, event.id)}>
                      <time>{stamp(event.ts)}</time>
                      <code>{summary(event, t)}</code>
                      <span>
                        {event.kind === 'file_check' && !fileCheck(event, t)
                          ? event.kind
                          : String(event.attrs?.source_id || event.kind)}
                      </span>
                      <ChevronRight size={15} />
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <p>
                {t(
                  'Waiting for the first event in this interval.',
                  'Ожидаем первое событие за этот интервал.',
                )}
              </p>
            )}
          </section>
        </>
      )}
    </div>
  )
}
