import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, ExternalLink, X } from 'lucide-react'
import { request, type State } from '../api'
import { permissions } from '../investigate/permissions'
import { CaseAnalysis } from './analyst'
import { CaseEditor } from './case-editor'
import { CaseTimeline } from './case-timeline-view'
import { sameSession, matchesCase } from './case-edit'
import { restoreEvidence, type EvidencePosition } from './evidence-position'
import { Regression } from './regression'
import { DeliveryTrace } from './deliveryTrace'
import { humanizeStatus } from '../operations/model'
import { validCase } from './case-page'
import { useRussian } from '../language'
import { useAction, useRead } from './client'
import { caseLink, incidentLabel, servicePath, stamp, translate } from './model'
import { confidenceName, countLabel, explain, openQuestion, signalName } from './signals'
import type { Incident, Props, Service } from './types'

type IncidentProps = Props & {
  service: Service
  id: string
  linkedEvent?: string
  minutes: number
  close: () => void
  focusLog: (id: string, position?: EvidencePosition) => void
  returnPoint?: EvidencePosition
  protect: (id: string) => void
  report: (id: string) => void
  recall: (caseEntry?: string) => void
  refresh: number
  retry: () => void
}

export function IncidentDialog(props: IncidentProps) {
  const { service, id, state, onAccessRevoked, close, focusLog, refresh, retry } = props
  const ru = useRussian()
  const t = translate(ru)
  const dialog = useRef<HTMLDialogElement>(null)
  const result = useRead<Incident>(
    servicePath(service.id) + '/cases/' + encodeURIComponent(id),
    onAccessRevoked,
    refresh,
    4500,
  )
  const [changed, conflict] = useState(false)
  const work = useAction(onAccessRevoked, () => {})
  const editing = useAction(onAccessRevoked, retry)
  const busy = work.busy || editing.busy
  const incident = result?.data
  const file = incident?.case
  const explanation = incident && explain(incident, ru)
  const question = incident && openQuestion(incident.rule, t)
  const supporting = file?.event_ids || []
  const trigger = file?.alerts?.find((alert) => supporting.includes(alert.event_id))?.event_id
  const evidence = trigger || supporting[0]
  const traced = props.linkedEvent || evidence
  const canEdit = !!state.role && permissions(state.role).canEdit
  const records = useRef<HTMLDetailsElement>(null)
  const requested = props.returnPoint
  const point =
    requested &&
    file &&
    requested.incident === id &&
    requested.version === file.version &&
    supporting.includes(requested.event)
      ? requested
      : undefined
  function inspectRecord(event: string, category?: EvidencePosition['category']) {
    if (busy || !file || !supporting.includes(event)) return
    focusLog(event, {
      incident: id,
      version: file.version,
      event,
      category,
      offset: dialog.current?.scrollTop || 0,
    })
  }
  useLayoutEffect(() => {
    const element = dialog.current
    element?.showModal()
    return () => element?.close()
  }, [])
  useLayoutEffect(() => {
    if (point && !point.category) restoreEvidence(records.current, point)
  }, [point])
  function investigation(destination: 'Cases' | 'Rules') {
    void work.run(
      (signal) => request<State>('/state', undefined, 'GET', {}, signal),
      (fresh) => {
        const next = fresh.cases?.find((c) => c.id === id)
        if (!sameSession(state, fresh)) return onAccessRevoked()
        if (!file || !next || !matchesCase(file, next)) return conflict(true)
        const focus = props.linkedEvent
        if (focus && !next.event_ids?.includes(focus)) return conflict(true)
        props.recall(id)
        props.onRefresh(fresh)
        props.open(next, focus, destination)
      },
    )
  }
  const apiIssue = incident?.rule === 'api_errors'
  const analysis = incident && (
    <CaseAnalysis
      state={state}
      issue={incident}
      inspect={inspectRecord}
      returnPoint={point?.category ? point : undefined}
      revoke={onAccessRevoked}
      retry={retry}
    />
  )
  return (
    <dialog
      className="svc-dialog"
      aria-labelledby="svc-incident"
      aria-busy={busy}
      ref={dialog}
      onCancel={(event) => {
        if (event.target !== event.currentTarget) return
        event.preventDefault()
        if (!busy) close()
      }}
    >
      <div className="svc-stack">
        <header className="svc-spread">
          <h2 id="svc-incident">
            {t('Incident', 'Инцидент')} · {service.name}
          </h2>
          <button type="button" disabled={busy} onClick={close}>
            <X size={15} />
            {t('Close', 'Закрыть')}
          </button>
        </header>
        {!result ? (
          <p role="status">{t('Opening incident…', 'Открываем инцидент…')}</p>
        ) : result.failed ||
          !incident ||
          !file ||
          incident.id !== id ||
          !validCase(incident, state.workspace, service.id) ||
          (props.linkedEvent &&
            (!Array.isArray(file.event_ids) || !file.event_ids.includes(props.linkedEvent))) ? (
          <p role="alert">
            {t('The incident is unavailable in this service.', 'Инцидент недоступен в этом сервисе.')}{' '}
            <button onClick={retry}>{t('Retry', 'Повторить')}</button>
          </p>
        ) : (
          <>
            <section className="svc-notice svc-case-summary">
              <h3>
                {signalName(incident, t)} {incident.route && ' · ' + incident.route} ·{' '}
                {incidentLabel(incident.status, t)}
              </h3>
              <dl className="svc-daily-finding">
                <div>
                  <dt>{t('What is known', 'Что известно')}</dt>
                  <dd>
                    {service.environment} · {countLabel(incident.rule, t)} {incident.count} ·{' '}
                    {confidenceName(incident.confidence, t)} ·{' '}
                    {stamp(incident.evidence_at || incident.started_at)}
                  </dd>
                </div>
                <div>
                  <dt>{t('What is unknown', 'Что неизвестно')}</dt>
                  <dd>
                    {question || t('The cause has not been established.', 'Причина не установлена.')}
                    {apiIssue &&
                      t(
                        ' A rise in 5xx alone cannot establish an attack.',
                        ' Сам по себе рост 5xx не доказывает атаку.',
                      )}
                  </dd>
                </div>
                <div>
                  <dt>{t('What changed', 'Что изменилось')}</dt>
                  <dd>
                    {explanation?.reason ||
                      t('No comparison is available.', 'Нет данных для сравнения.')}
                  </dd>
                </div>
                <div>
                  <dt>{t('What to check next', 'Что проверить дальше')}</dt>
                  <dd>
                    {explanation?.next ||
                      t(
                        'Check the supporting records with the service owner.',
                        'Сверьте связанные записи с владельцем сервиса.',
                      )}
                  </dd>
                </div>
              </dl>
              {evidence && (
                <button
                  className={apiIssue ? 'ghost' : 'primary'}
                  type="button"
                  disabled={busy}
                  onClick={() => focusLog(evidence)}
                >
                  {trigger
                    ? t('Inspect trigger record', 'Проверить запись срабатывания')
                    : t('Inspect supporting record', 'Проверить связанную запись')}
                  <ArrowRight size={15} />
                </button>
              )}
              {apiIssue && trigger && (
                <small>
                  {t(
                    'The trigger marks an interval. It may be a fast request.',
                    'Сигнал относится к интервалу. Связанный запрос мог быть быстрым.',
                  )}
                </small>
              )}
              {incident.truncated && (
                <p className="svc-warn">
                  {t('Evidence is limited to a sample.', 'Доступна только часть доказательств.')}
                </p>
              )}
              {ru && (
                <details>
                  <summary>Исходное объяснение правила</summary>
                  <p lang="en">{incident.reason}</p>
                  <p lang="en">{incident.next}</p>
                </details>
              )}
            </section>
            {traced && (
              <DeliveryTrace
                key={traced}
                workspace={state.workspace}
                service={service.id}
                eventID={traced}
                revoke={onAccessRevoked}
              />
            )}
            {apiIssue && analysis}
            <dl className="svc-facts">
              <div>
                <dt>{t('Severity', 'Уровень')}</dt>
                <dd data-tone={incident.status === 'open' ? incident.severity : 'inactive'}>
                  {humanizeStatus(incident.severity, ru)}
                </dd>
              </div>
              <div>
                <dt>{t('Disposition', 'Статус дела')}</dt>
                <dd>{humanizeStatus(file.disposition || 'unknown', ru)}</dd>
              </div>
              <div>
                <dt>{t('Environment', 'Среда')}</dt>
                <dd>{service.environment}</dd>
              </div>
              <div>
                <dt>{countLabel(incident.rule, t)}</dt>
                <dd>{incident.count}</dd>
              </div>
              <div>
                <dt>{t('Confidence', 'Уверенность')}</dt>
                <dd>{confidenceName(incident.confidence, t)}</dd>
              </div>
              <div>
                <dt>{t('Owner', 'Ответственный')}</dt>
                <dd>{file.owner || t('Unassigned', 'Не назначен')}</dd>
              </div>
            </dl>
            <CaseEditor
              state={state}
              service={service.id}
              issue={incident}
              action={editing}
              disabled={work.busy}
              update={(fresh, selected) => {
                props.recall()
                if (props.onCaseSaved) props.onCaseSaved(fresh, selected)
                else props.onRefresh(fresh)
                conflict(false)
              }}
            />
            <div className="svc-actions">
              {!file.superseded && incident.status !== 'superseded' && (
                <>
                  <button
                    type="button"
                    className={evidence ? '' : 'primary'}
                    disabled={busy}
                    onClick={() => investigation('Cases')}
                  >
                    {t('Investigate', 'Расследовать')}
                    <ArrowRight size={16} />
                  </button>
                  {canEdit && (
                    <button type="button" disabled={busy} onClick={() => investigation('Rules')}>
                      {t('Compare rules and save a test', 'Сравнить правила и сохранить тест')}
                    </button>
                  )}
                </>
              )}
              {service.gateway === 'configured' && incident.route === '/api/login' && (
                <button type="button" disabled={busy} onClick={() => props.protect(id)}>
                  {t('Review protection', 'Оценить ограничение')}
                </button>
              )}
              <button type="button" disabled={busy} onClick={() => props.report(id)}>
                {t('Incident report', 'Отчёт по инциденту')}
              </button>
              <a href={caseLink(state.workspace, service.id, id)} target="_blank" rel="noreferrer">
                {t('Open in a new tab', 'Открыть в новой вкладке')} <ExternalLink size={13} />
              </a>
            </div>
            {(changed || work.error) && (
              <p role="alert">
                {t(
                  'The case changed or is no longer available. Refresh before continuing.',
                  'Дело изменено или недоступно. Обновите данные перед продолжением.',
                )}{' '}
                <button
                  onClick={() => {
                    work.clear()
                    conflict(false)
                    retry()
                  }}
                >
                  {t('Refresh', 'Обновить')}
                </button>
              </p>
            )}
            <CaseTimeline
              issue={incident}
              service={service}
              minutes={props.minutes}
              revoke={onAccessRevoked}
              workspace={state.workspace}
              retry={retry}
            />
            {!apiIssue && analysis}
            {(state.role === 'analyst' ||
              state.role === 'local' ||
              (state.role === 'admin' && state.profile === 'lite')) && (
              <Regression
                {...props}
                service={service.id}
                incident={id}
                apiIssue={apiIssue}
                evidence={supporting}
                compare={
                  !busy && !file.superseded && incident.status !== 'superseded'
                    ? () => investigation('Rules')
                    : undefined
                }
              />
            )}
            <section>
              <h3>{t('Signal details', 'Сведения о сигнале')}</h3>
              <dl className="svc-values">
                <div>
                  <dt>{t('First signal', 'Первый сигнал')}</dt>
                  <dd>{stamp(incident.started_at)}</dd>
                </div>
                {incident.evidence_at && (
                  <div>
                    <dt>{t('Latest evidence', 'Последнее свидетельство')}</dt>
                    <dd>{stamp(incident.evidence_at)}</dd>
                  </div>
                )}
                <div>
                  <dt>{t('Assessment updated', 'Оценка обновлена')}</dt>
                  <dd>{stamp(incident.updated_at)}</dd>
                </div>
              </dl>
              <p>
                {t('Rule', 'Правило')} · <code>{incident.rule}</code> ·{' '}
                {t('Case revision', 'Версия дела')} {file.version}
              </p>
              {!!incident.minimum && (
                <p>
                  {t('Minimum at detection', 'Минимум при срабатывании')} · {incident.minimum}
                </p>
              )}
              {incident.rule_profile && (
                <p>
                  {t('Rule profile', 'Профиль правил')} · <code>{incident.rule_profile}</code>
                </p>
              )}
              {!!file.notes?.length && (
                <section
                  className="svc-analyst-notes"
                  aria-label={t('Analyst notes', 'Заметки аналитика')}
                >
                  <h3>
                    {t('Analyst notes', 'Заметки аналитика')} · {file.notes.length}
                  </h3>
                  <ol>
                    {file.notes.map((note, i) => (
                      <li key={i}>{note}</li>
                    ))}
                  </ol>
                </section>
              )}
            </section>
            <details ref={records}>
              <summary>
                {t('Supporting events', 'Связанные события')} · {file.event_ids?.length || 0}
              </summary>
              <ul className="svc-list">
                {file.event_ids?.map((event) => (
                  <li key={event}>
                    <button
                      type="button"
                      data-evidence-ref={event}
                      disabled={busy}
                      onClick={() => inspectRecord(event)}
                    >
                      <code>{event}</code>
                      <ArrowRight size={15} />
                    </button>
                  </li>
                ))}
              </ul>
            </details>
          </>
        )}
      </div>
    </dialog>
  )
}
