import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { evidenceHref } from './evidence'
import {
  formatAge,
  formatCount,
  formatLatency,
  formatRate,
  formatTimestamp,
  formatWindow,
  humanizeStatus,
  safeCount,
  severityShare,
  statusTone,
  streamDescription,
  streamMessage,
  unavailable,
  summarizeOperations,
  type AlertSeverityBucket,
  type EndpointStatus,
  type OperationsIncident,
  type OperationsSnapshot,
  type TelemetrySourceStatus,
} from './model'
import './operations.css'

export * from './model'

export type OperationsConsoleProps = {
  ru?: boolean
  onOpenSearch?: () => void
  snapshot?: OperationsSnapshot
  loading?: boolean
  error?: string
  onRetry?: () => void
  onSelectEvent?: (eventID: string) => void
  onOpenIncident?: (incidentID: string) => void
  onOpenDetection?: (ruleID: string, revision: string) => void
  onResynchronize?: () => void
}

const Russian = createContext(false)

function useLabels() {
  const ru = useContext(Russian)
  const t = (en: string, rus: string) => (ru ? rus : en)
  const count = (n?: number | null) => formatCount(n, ru)
  const latency = (ms?: number | null) => formatLatency(ms, ru)
  const reported = (n: number) => (ru ? 'Всего ' + count(n) : count(n) + ' reported')
  return { ru, t, count, latency, reported, none: unavailable(ru) }
}

function Timestamp({ value }: { value?: string | null }) {
  const { ru, none } = useLabels()
  const label = formatTimestamp(value, ru)
  return label === none || !value ? <>{none}</> : <time dateTime={value}>{label}</time>
}

// Only an overflowing table needs an additional keyboard stop.
function DataTable({
  heading,
  columns,
  children,
}: {
  heading: string
  columns: string[]
  children: ReactNode
}) {
  const { t } = useLabels()
  const ref = useRef<HTMLDivElement>(null)
  const [scrollable, update] = useState(true)
  useEffect(() => {
    const wrap = ref.current
    if (!wrap || typeof ResizeObserver === 'undefined') return
    const watch = new ResizeObserver(() => update(wrap.scrollWidth > wrap.clientWidth + 1))
    watch.observe(wrap)
    if (wrap.firstElementChild) watch.observe(wrap.firstElementChild)
    return () => watch.disconnect()
  }, [])
  return (
    <>
      {scrollable && (
        <p className="ops-scroll-hint" id={heading + '-hint'}>
          {t(
            'Scroll horizontally or focus the table and use ← →.',
            'Прокрутите таблицу по горизонтали или выберите её клавишей Tab и нажимайте ← →.',
          )}
        </p>
      )}
      <div
        className="ops-table-wrap"
        ref={ref}
        role={scrollable ? 'region' : undefined}
        tabIndex={scrollable ? 0 : undefined}
        aria-labelledby={scrollable ? heading : undefined}
        aria-describedby={scrollable ? heading + '-hint' : undefined}
      >
        <table aria-labelledby={heading}>
          <thead>
            <tr>
              {columns.map((label) => (
                <th key={label} scope="col">
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>{children}</tbody>
        </table>
      </div>
    </>
  )
}

function Empty({ children }: { children: ReactNode }) {
  return <p className="ops-empty">{children}</p>
}

function Status({ value }: { value: string }) {
  const { ru } = useLabels()
  return (
    <span className="ops-status" data-tone={statusTone(value)}>
      {humanizeStatus(value, ru)}
    </span>
  )
}

function PanelHeading({ id, title, meta }: { id: string; title: string; meta?: ReactNode }) {
  return (
    <header className="ops-panel-heading">
      <h2 id={id}>{title}</h2>
      {meta !== undefined && <span>{meta}</span>}
    </header>
  )
}

function LoadingState() {
  const { ru, t } = useLabels()
  return (
    <article
      className="ops ops-state"
      lang={ru ? 'ru' : 'en'}
      aria-labelledby="operations-loading-heading"
      aria-busy="true"
    >
      <h1 id="operations-loading-heading">{t('Operations', 'Мониторинг')}</h1>
      <p role="status">
        {t('Loading the workspace operations snapshot…', 'Загружаем данные мониторинга…')}
      </p>
    </article>
  )
}

function ErrorState({ error, onRetry }: { error: string; onRetry?: () => void }) {
  const { ru, t } = useLabels()
  return (
    <article
      className="ops ops-state"
      lang={ru ? 'ru' : 'en'}
      aria-labelledby="operations-error-heading"
    >
      <h1 id="operations-error-heading">{t('Operations unavailable', 'Мониторинг недоступен')}</h1>
      <p role="alert">
        {error ||
          t(
            'The workspace operations snapshot could not be loaded.',
            'Не удалось загрузить данные пространства.',
          )}
      </p>
      {onRetry && (
        <button type="button" onClick={onRetry}>
          {t('Retry operations snapshot', 'Повторить загрузку')}
        </button>
      )}
    </article>
  )
}

function SummaryBand({ snapshot }: { snapshot: OperationsSnapshot }) {
  const { ru, t, count, latency } = useLabels()
  const summary = summarizeOperations(snapshot)
  const window = snapshot.throughput
  const transport = snapshot.health.transport_latency_ms
  return (
    <dl className="ops-summary" aria-label={t('Operations summary', 'Сводка мониторинга')}>
      <div>
        <dt>{t('Live throughput', 'Скорость потока')}</dt>
        <dd>{formatRate(window, ru)}</dd>
        <small>
          {window
            ? count(window.event_count) +
              t(' events / ', ' соб. за ') +
              formatWindow(window.window_seconds, ru)
            : t('No measured window', 'Нет интервала измерений')}
        </small>
      </div>
      <div>
        <dt>{t('Stored events', 'Сохранено событий')}</dt>
        <dd>{count(summary.storedEvents)}</dd>
        <small>{t('Workspace scope', 'В этом пространстве')}</small>
      </div>
      <div>
        <dt>{t('Stored alerts', 'Сохранено оповещений')}</dt>
        <dd>{count(summary.storedAlerts)}</dd>
        <small>{t('Supporting events retained', 'Связанные события сохранены')}</small>
      </div>
      <div>
        <dt>{t('Transport latency', 'Задержка доставки')}</dt>
        <dd>{latency(transport)}</dd>
        <small>
          {transport == null
            ? t('Waiting for observation and ingest times', 'Нужны отметки наблюдения и приёма')
            : transport < 0
              ? t('Check source clock alignment', 'Проверьте часы источника')
              : t('Observation to ingestion', 'От наблюдения до приёма')}
        </small>
      </div>
    </dl>
  )
}

function StreamNotice({
  snapshot,
  onResynchronize,
  onRetry,
}: {
  snapshot: OperationsSnapshot
  onResynchronize?: () => void
  onRetry?: () => void
}) {
  const { ru, t, count, none } = useLabels()
  const connection = snapshot.connection
  const description = streamDescription(connection, ru)
  const message = streamMessage(connection, ru)
  const denied = connection.status === 'unauthorized'
  return (
    <div className="ops-stream" data-tone={statusTone(connection.status)}>
      <span className="ops-stream-mark" aria-hidden="true" />
      <div
        role={denied ? 'alert' : 'status'}
        aria-live={denied ? 'assertive' : 'polite'}
        aria-atomic="true"
      >
        <strong>{description.title}</strong>
        <span>{description.detail}</span>
        {!denied && message && <span>{message}</span>}
      </div>
      {!denied && (
        <dl>
          <div>
            <dt>{t('Resume cursor', 'Позиция возобновления')}</dt>
            <dd>{connection.cursor || snapshot.health.cursor || none}</dd>
          </div>
          {connection.status === 'reconnecting' && (
            <div>
              <dt>{t('Attempt', 'Попытка')}</dt>
              <dd>{count(connection.reconnect_attempt)}</dd>
            </div>
          )}
          {connection.retry_at && (
            <div>
              <dt>{t('Next retry', 'Следующая попытка')}</dt>
              <dd>
                <Timestamp value={connection.retry_at} />
              </dd>
            </div>
          )}
        </dl>
      )}
      {!denied && connection.requires_resync && onResynchronize && (
        <button type="button" className="ops-stream-action" onClick={onResynchronize}>
          {t('Resynchronize future delivery', 'Возобновить поток с текущей позиции')}
        </button>
      )}
      {connection.status === 'offline' && !connection.requires_resync && onRetry && (
        <button type="button" className="ops-stream-action" onClick={onRetry}>
          {t('Reconnect', 'Подключиться снова')}
        </button>
      )}
    </div>
  )
}

function EventsPanel({
  snapshot,
  onSelectEvent,
  onOpenSearch,
}: {
  onOpenSearch?: () => void
  snapshot: OperationsSnapshot
  onSelectEvent?: (eventID: string) => void
}) {
  const { ru, t, count, none, latency } = useLabels()
  const events = snapshot.latest_events
  return (
    <section className="ops-panel ops-events" aria-labelledby="operations-events-heading">
      <PanelHeading
        id="operations-events-heading"
        title={t('Latest events', 'Последние события')}
        meta={ru ? 'Показано ' + count(events.length) : count(events.length) + ' shown'}
      />
      {!events.length ? (
        <Empty>
          {t('No events have reached this live session.', 'В текущем сеансе ещё нет новых событий.')}
        </Empty>
      ) : (
        <>
          <p className="ops-note">
            {t(
              'Newest receipts first. Delay measures event time to ingestion. Browser time measures ingestion to live receipt, before rendering.',
              'Сначала последние поступления. Задержка — от события до приёма сервером. До браузера — от приёма сервером до получения в потоке, до отрисовки.',
            )}
          </p>
          <DataTable
            heading="operations-events-heading"
            columns={[
              t('Event time', 'Время события'),
              t('Event', 'Событие'),
              t('Kind', 'Тип'),
              t('Host', 'Узел'),
              t('Source', 'Источник'),
            ]}
          >
            {events.map((event) => (
              <tr key={event.id} data-event-id={event.id} data-ingested={event.ingested}>
                <td>
                  <Timestamp value={event.ts} />
                  {event.delay_ms != null && (
                    <small>
                      {event.delay_ms < 0
                        ? t('Check source clock', 'Проверьте часы источника')
                        : t('Delay ', 'Задержка ') + latency(event.delay_ms)}
                    </small>
                  )}
                  {event.received_ms != null && (
                    <small>
                      {event.received_ms < 0
                        ? t('Check browser clock', 'Проверьте часы браузера')
                        : t('To browser ', 'До браузера ') + latency(event.received_ms)}
                    </small>
                  )}
                </td>
                <td>
                  {onSelectEvent ? (
                    <button
                      type="button"
                      className="ops-text-button"
                      onClick={() => onSelectEvent(event.id)}
                      aria-label={t('Open event ', 'Открыть событие ') + event.id}
                    >
                      {event.id}
                    </button>
                  ) : (
                    <code>{event.id}</code>
                  )}
                  {event.hash && (
                    <a
                      className="ops-original"
                      aria-label={t('Original ', 'Оригинал ') + event.id}
                      href={evidenceHref({
                        workspace: snapshot.health.workspace,
                        event: event.id,
                        hash: event.hash,
                      })}
                    >
                      {t('Original', 'Оригинал')}
                    </a>
                  )}
                </td>
                <td>
                  <span>{event.kind || none}</span>
                  {event.processName && <small>{event.processName}</small>}
                </td>
                <td>
                  {event.host || none}
                  {event.stored && <small>{t('On open', 'При открытии')}</small>}
                </td>
                <td>{event.source || none}</td>
              </tr>
            ))}
          </DataTable>
        </>
      )}
      {onOpenSearch && (
        <button type="button" className="ops-search" onClick={onOpenSearch}>
          {t('Search stored events', 'Поиск по сохранённым событиям')}
        </button>
      )}
    </section>
  )
}

function IncidentsPanel({
  incidents,
  onOpenIncident,
}: {
  incidents?: readonly OperationsIncident[] | null
  onOpenIncident?: (incidentID: string) => void
}) {
  const { ru, t, count, none, reported } = useLabels()
  return (
    <section className="ops-panel ops-incidents" aria-labelledby="operations-incidents-heading">
      <PanelHeading
        id="operations-incidents-heading"
        title={t('Incident queue', 'Очередь инцидентов')}
        meta={incidents ? reported(incidents.length) : none}
      />
      {incidents === undefined || incidents === null ? (
        <Empty>
          {t(
            'Incident queue data is unavailable for this snapshot.',
            'Данные очереди инцидентов недоступны.',
          )}
        </Empty>
      ) : !incidents.length ? (
        <Empty>
          {t(
            'No incidents are reported for this workspace.',
            'В этом пространстве пока нет инцидентов.',
          )}
        </Empty>
      ) : (
        <DataTable
          heading="operations-incidents-heading"
          columns={[
            t('Incident', 'Инцидент'),
            t('Host', 'Узел'),
            t('Alerts', 'Оповещения'),
            t('Disposition', 'Решение'),
            t('Owner', 'Ответственный'),
          ]}
        >
          {incidents.map((incident) => (
            <tr key={incident.id}>
              <td>
                {onOpenIncident ? (
                  <button
                    type="button"
                    className="ops-text-button"
                    onClick={() => onOpenIncident(incident.id)}
                    aria-label={t('Open incident ', 'Открыть инцидент ') + incident.id}
                  >
                    {incident.id}
                  </button>
                ) : (
                  <code>{incident.id}</code>
                )}
                <small>
                  <Timestamp value={incident.started_at} />
                </small>
              </td>
              <td>{incident.host || none}</td>
              <td>{count(incident.alert_count)}</td>
              <td>{humanizeStatus(incident.disposition, ru)}</td>
              <td>{incident.owner || t('Unassigned', 'Не назначен')}</td>
            </tr>
          ))}
        </DataTable>
      )}
    </section>
  )
}

function SourceRows({ sources }: { sources: readonly TelemetrySourceStatus[] }) {
  const { t, latency, count } = useLabels()
  return (
    <DataTable
      heading="operations-sources-heading"
      columns={[
        t('Source', 'Источник'),
        t('Status', 'Состояние'),
        t('Last event', 'Последнее событие'),
        t('Lag', 'Задержка'),
        t('Pending', 'В очереди'),
      ]}
    >
      {sources.map((source) => (
        <tr key={source.id}>
          <td>
            <strong>{source.name || source.id}</strong>
            {source.detail && <small>{source.detail}</small>}
          </td>
          <td>
            <Status value={source.status} />
          </td>
          <td>
            <Timestamp value={source.last_event_at} />
          </td>
          <td>{latency(source.lag_ms)}</td>
          <td>{count(source.pending)}</td>
        </tr>
      ))}
    </DataTable>
  )
}

function SourcePanel({ snapshot }: { snapshot: OperationsSnapshot }) {
  const { ru, t, count, latency, reported, none } = useLabels()
  const { health, source_health: sources } = snapshot
  return (
    <section className="ops-panel ops-sources" aria-labelledby="operations-sources-heading">
      <PanelHeading
        id="operations-sources-heading"
        title={t('Telemetry source health', 'Состояние источника телеметрии')}
        meta={sources ? reported(sources.length) : health.source || none}
      />
      {sources ? (
        sources.length ? (
          <SourceRows sources={sources} />
        ) : (
          <Empty>
            {t(
              'No telemetry sources are reported for this workspace.',
              'В этом пространстве нет источников телеметрии.',
            )}
          </Empty>
        )
      ) : (
        <>
          <div className="ops-source-lead">
            <div>
              <strong>{health.source || t('Source unavailable', 'Источник недоступен')}</strong>
              <span>{health.workspace}</span>
            </div>
            <Status value={health.state} />
          </div>
          <dl className="ops-details">
            <div>
              <dt>{t('Committed batches', 'Сохранено пакетов')}</dt>
              <dd>{count(health.commit_count)}</dd>
            </div>
            <div>
              <dt>{t('Source lines', 'Строк в источнике')}</dt>
              <dd>{count(health.source_lines)}</dd>
            </div>
            <div>
              <dt>{t('Last commit', 'Последнее сохранение')}</dt>
              <dd>
                <Timestamp value={health.last_commit} />
              </dd>
            </div>
            <div>
              <dt>{t('Latest event age', 'Давность события')}</dt>
              <dd>{formatAge(health.last_event, snapshot.observed_at, ru)}</dd>
            </div>
            <div>
              <dt>{t('Event delay', 'Задержка события')}</dt>
              <dd>{latency(health.event_delay_ms)}</dd>
            </div>
            <div>
              <dt>{t('Checkpoint cursor', 'Сохранённая позиция')}</dt>
              <dd>{health.cursor || none}</dd>
            </div>
          </dl>
          <p className="ops-note">
            {t(
              'Event delay runs from the source timestamp to ingestion. It includes buffering and any difference between clocks.',
              'Задержку события считаем от времени события на источнике до приёма. На неё влияют очередь отправки и расхождение часов.',
            )}
            {health.event_delay_ms != null &&
              health.event_delay_ms < 0 &&
              t(
                ' The source time is ahead of ingestion. Check the clocks.',
                ' Время события опережает приём. Проверьте часы.',
              )}
            {health.state === 'empty' &&
              t(' Waiting for the first stored event.', ' Ожидаем первое сохранённое событие.')}
            {health.source_lines == null &&
              !health.source_snapshot_stale &&
              t(' Line counts require a tracked file.', ' Число строк доступно при отслеживании файла.')}
          </p>
          {health.last_summary && (
            <p className="ops-note">
              {ru ? (
                <>
                  Последнее сохранение · принято {count(health.last_summary.accepted)} · повторов{' '}
                  {count(health.last_summary.duplicates)} · ошибок {count(health.last_summary.invalid)} ·
                  конфликтов {count(health.last_summary.conflicts)}
                </>
              ) : (
                <>
                  Latest commit · {count(health.last_summary.accepted)} accepted ·{' '}
                  {count(health.last_summary.duplicates)} duplicates ·{' '}
                  {count(health.last_summary.invalid)} invalid · {count(health.last_summary.conflicts)}{' '}
                  conflicts
                </>
              )}
            </p>
          )}
          {health.source_snapshot_stale && (
            <p className="ops-note">
              {t(
                'A newer live event arrived after this source-health snapshot. Batch and line counts remain unavailable until the persisted health refresh completes.',
                'Поступило новое событие. Количество пакетов и строк появится после обновления сведений об источнике.',
              )}
            </p>
          )}
        </>
      )}
    </section>
  )
}

function EndpointsPanel({
  endpoints,
  state,
}: {
  endpoints?: readonly EndpointStatus[] | null
  state?: OperationsSnapshot['endpoint_state']
}) {
  const { t, reported, none } = useLabels()
  return (
    <section className="ops-panel ops-endpoints" aria-labelledby="operations-endpoints-heading">
      <PanelHeading
        id="operations-endpoints-heading"
        title={t('Endpoint status', 'Состояние устройств')}
        meta={endpoints ? reported(endpoints.length) : none}
      />
      {endpoints === undefined || endpoints === null ? (
        <Empty>
          {state === 'outside-fleet'
            ? t(
                'Open the Fleet workspace to see enrolled endpoints. No endpoint count is inferred from events.',
                'Для списка зарегистрированных устройств откройте пространство Fleet. События не показывают число устройств.',
              )
            : state === 'loading'
              ? t('Loading enrolled endpoints…', 'Загружаем список устройств…')
              : state === 'unavailable'
                ? t(
                    'Inventory request failed. Retrying in five seconds.',
                    'Не удалось загрузить список устройств. Повторим через пять секунд.',
                  )
                : t(
                    'Endpoint inventory is not available from this backend. No endpoint count is inferred from events.',
                    'Список устройств недоступен. По событиям нельзя определить число зарегистрированных устройств.',
                  )}
        </Empty>
      ) : !endpoints.length ? (
        <Empty>
          {t(
            'No enrolled endpoints are reported for this workspace.',
            'В этом пространстве пока нет зарегистрированных устройств.',
          )}
        </Empty>
      ) : (
        <DataTable
          heading="operations-endpoints-heading"
          columns={[
            t('Endpoint', 'Устройство'),
            t('Status', 'Состояние'),
            t('Operating system', 'ОС'),
            t('Last seen', 'Последняя связь'),
            t('Source', 'Источник'),
          ]}
        >
          {endpoints.map((endpoint) => (
            <tr key={endpoint.id}>
              <td>
                <strong>{endpoint.name || endpoint.id}</strong>
                <small>{endpoint.id}</small>
              </td>
              <td>
                <Status value={endpoint.status} />
              </td>
              <td>{endpoint.os || none}</td>
              <td>
                <Timestamp value={endpoint.last_seen} />
              </td>
              <td>{endpoint.source || none}</td>
            </tr>
          ))}
        </DataTable>
      )}
    </section>
  )
}

function DetectionsPanel({
  snapshot,
  onOpenDetection,
}: {
  snapshot: OperationsSnapshot
  onOpenDetection?: (ruleID: string, revision: string) => void
}) {
  const { ru, t, count, latency, none } = useLabels()
  const detections = snapshot.detections
  return (
    <section className="ops-panel ops-detections" aria-labelledby="operations-detections-heading">
      <PanelHeading
        id="operations-detections-heading"
        title={t('Detection activity', 'Срабатывания правил')}
        meta={
          detections
            ? ru
              ? 'Правил ' + count(detections.length)
              : count(detections.length) + ' rules'
            : none
        }
      />
      {detections === undefined || detections === null ? (
        <Empty>
          {t(
            'Live detection activity is unavailable for this snapshot.',
            'Данные о срабатываниях правил недоступны.',
          )}
        </Empty>
      ) : !detections.length ? (
        <Empty>
          {t('No detection matches are reported in this snapshot.', 'Срабатываний правил пока нет.')}
        </Empty>
      ) : (
        <DataTable
          heading="operations-detections-heading"
          columns={[
            t('Rule', 'Правило'),
            t('Revision', 'Версия'),
            t('Alerts', 'Оповещения'),
            t('Last match', 'Последнее срабатывание'),
            t('Evaluation', 'Время проверки'),
          ]}
        >
          {detections.map((detection) => (
            <tr key={detection.rule_id + ':' + detection.revision}>
              <td>
                {onOpenDetection ? (
                  <button
                    type="button"
                    className="ops-text-button"
                    onClick={() => onOpenDetection(detection.rule_id, detection.revision)}
                    aria-label={t('Open detection rule ', 'Открыть правило ') + detection.rule_id}
                  >
                    {detection.rule_id}
                  </button>
                ) : (
                  <code>{detection.rule_id}</code>
                )}
              </td>
              <td title={detection.revision}>
                {/^[0-9a-f]{64}$/.test(detection.revision)
                  ? detection.revision.slice(0, 12)
                  : detection.revision || none}
              </td>
              <td>{count(detection.alert_count)}</td>
              <td>
                <Timestamp value={detection.last_match_at} />
              </td>
              <td>{latency(detection.evaluation_ms)}</td>
            </tr>
          ))}
        </DataTable>
      )}
      {detections?.some((d) => !d.last_match_at || d.evaluation_ms == null) && (
        <p className="ops-note">
          {t(
            'A missing time means the source supplied no measurement.',
            'Если время не указано, источник не передал это измерение.',
          )}
        </p>
      )}
    </section>
  )
}

function severityTotal(distribution: readonly AlertSeverityBucket[]): number {
  return distribution.reduce((sum, bucket) => sum + (safeCount(bucket.count) ?? 0), 0)
}

function AlertDistributionPanel({
  distribution,
}: {
  distribution?: readonly AlertSeverityBucket[] | null
}) {
  const { ru, t, count, none } = useLabels()
  const total = distribution ? severityTotal(distribution) : null
  return (
    <section className="ops-panel ops-alerts" aria-labelledby="operations-alerts-heading">
      <PanelHeading
        id="operations-alerts-heading"
        title={t('Alert severity', 'Приоритет оповещений')}
        meta={total === null ? none : ru ? 'Оповещений ' + count(total) : count(total) + ' alerts'}
      />
      {distribution === undefined || distribution === null ? (
        <Empty>
          {t(
            'Alert severity is unavailable because the current alert data does not assign severity.',
            'В данных оповещений нет оценок приоритета.',
          )}
        </Empty>
      ) : !distribution.length ? (
        <Empty>
          {t(
            'No alert severity buckets are reported for this snapshot.',
            'Пока нет оповещений для распределения по приоритету.',
          )}
        </Empty>
      ) : (
        <dl className="ops-distribution">
          {distribution.map((bucket, index) => (
            <div key={bucket.severity + ':' + index}>
              <dt>{humanizeStatus(bucket.severity, ru)}</dt>
              <dd>
                <span className="ops-bar-track" aria-hidden="true">
                  <span
                    className="ops-bar"
                    data-severity={bucket.severity}
                    style={{ width: severityShare(bucket.count, total ?? 0) }}
                  />
                </span>
                <span>{count(bucket.count)}</span>
              </dd>
            </div>
          ))}
        </dl>
      )}
    </section>
  )
}

export function OperationsConsole({ ru = false, ...props }: OperationsConsoleProps) {
  return (
    <Russian.Provider value={ru}>
      <ConsoleView {...props} />
    </Russian.Provider>
  )
}

function ConsoleView({
  onOpenSearch,
  snapshot,
  loading = false,
  error = '',
  onRetry,
  onSelectEvent,
  onOpenIncident,
  onOpenDetection,
  onResynchronize,
}: OperationsConsoleProps) {
  const { ru, t } = useLabels()
  if (error) return <ErrorState error={error} onRetry={onRetry} />
  if (loading) return <LoadingState />
  if (!snapshot)
    return (
      <ErrorState
        error={t(
          'No workspace operations snapshot was provided.',
          'Нет данных мониторинга для этого пространства.',
        )}
        onRetry={onRetry}
      />
    )

  if (snapshot.connection.status === 'unauthorized')
    return (
      <article className="ops ops-state" lang={ru ? 'ru' : 'en'}>
        <StreamNotice snapshot={snapshot} />
      </article>
    )
  return (
    <article className="ops" lang={ru ? 'ru' : 'en'} aria-labelledby="operations-heading">
      <header className="ops-heading">
        <div>
          <h1 id="operations-heading">{t('Operations', 'Мониторинг')}</h1>
          <p>
            {t('Workspace', 'Пространство')} <strong>{snapshot.health.workspace}</strong> ·{' '}
            {t('snapshot', 'данные на')} <Timestamp value={snapshot.observed_at} />
          </p>
        </div>
        <Status value={snapshot.connection.status} />
      </header>
      <StreamNotice snapshot={snapshot} onResynchronize={onResynchronize} onRetry={onRetry} />
      <SummaryBand snapshot={snapshot} />
      <div className="ops-grid">
        <EventsPanel snapshot={snapshot} onSelectEvent={onSelectEvent} onOpenSearch={onOpenSearch} />
        <IncidentsPanel incidents={snapshot.incidents} onOpenIncident={onOpenIncident} />
        <SourcePanel snapshot={snapshot} />
        <EndpointsPanel endpoints={snapshot.endpoints} state={snapshot.endpoint_state} />
        <DetectionsPanel snapshot={snapshot} onOpenDetection={onOpenDetection} />
        <AlertDistributionPanel distribution={snapshot.alert_distribution} />
      </div>
    </article>
  )
}

export default OperationsConsole
