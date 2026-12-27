import { Download } from 'lucide-react'
import { ReportCheck } from './availability-panel'
import { missingHTTP } from './traffic'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { NotificationSnapshot, OperationSnapshot } from './report-view'
import { EdgeSummary, type OpenEdge } from './edge-view'
import { reportNotes, reportScope } from './report-model'
import { useRead } from './client'
import { incidentLabel, servicePath, stamp, statusName, translate } from './model'
import type { Report } from './protection'
import { handoffScope, type Shift } from './shift'
import { Handoff } from './shift-view'
import type { HandoffRead } from './shift-read'
import { Effects, History } from './protection-view'
import type { ReadProps } from './protection-panel'
import { confidenceName, explain, signalName } from './signals'

function download(report: Report | Shift, filename: string) {
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(report, null, 2) + '\n'], { type: 'application/json' }),
  )
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

type Props = ReadProps & {
  workspace: string
  minutes: number
  selected: string
  openEdge: OpenEdge
  handoff: HandoffRead
  handoffJump: (service: string, id?: string) => void
  choose: (id: string) => void
  inspect: (id: string) => void
  evidence: (id: string) => void
  deliveryHistory: () => void
}

export function Reports({
  workspace,
  detail,
  minutes,
  selected,
  handoff,
  openEdge,
  handoffJump,
  choose,
  inspect,
  evidence,
  deliveryHistory,
  revoke,
  refresh,
  retry,
}: Props) {
  const ru = useRussian()
  const t = translate(ru)
  const service = detail.service
  const query = new URLSearchParams({ minutes: String(minutes) })
  const shift = selected === handoffScope
  if (selected && !shift) query.set('case', selected)
  const path = shift ? '' : servicePath(service.id) + '/report?' + query
  // Reports freeze their generation time. Live refresh of the rest of the
  // service must not change a report between review and local download.
  const result = useRead<Report>(path, revoke, refresh, 0, path + '@' + refresh)
  const report = result?.data
  const missing = report && missingHTTP(report.sources, report.traffic.requests)
  const issue = report?.incident
  const notes = report ? reportNotes(report, ru) : []
  const explanation = issue && explain(issue, ru)
  return (
    <div className="svc-stack">
      <section className="svc-panel svc-stack">
        <div className="svc-spread">
          <h2 data-section-title tabIndex={-1}>
            {shift
              ? t('Workspace handoff', 'Передача смены')
              : selected
                ? t('Incident report', 'Отчёт по инциденту')
                : t('Owner summary', 'Сводка для владельца')}
          </h2>
          <label>
            {t('Report scope', 'Область отчёта')}
            <select value={selected} onChange={(e) => choose(e.target.value)}>
              <option value="">{t('Whole service', 'Весь сервис')}</option>
              <option value={handoffScope}>{t('Workspace handoff', 'Передача смены')}</option>
              {detail.cases?.map((i) => (
                <option key={i.id} value={i.id}>
                  {signalName(i, t)} · {stamp(i.started_at)}
                </option>
              ))}
              {selected && !shift && !detail.cases?.some((i) => i.id === selected) && (
                <option value={selected}>{selected}</option>
              )}
            </select>
          </label>
        </div>
        {shift ? (
          <Handoff
            read={handoff}
            jump={handoffJump}
            download={(snapshot) =>
              download(snapshot, 'blue-soc-' + snapshot.workspace + '-handoff.json')
            }
          />
        ) : !result ? (
          <p role="status">{t('Preparing report…', 'Подготовка отчёта…')}</p>
        ) : result.failed ||
          !report ||
          !reportScope(report, workspace, service.id, service.environment, selected) ? (
          <p role="alert">
            {t(
              'This report is unavailable in the selected service.',
              'Отчёт недоступен в выбранном сервисе.',
            )}{' '}
            <button onClick={retry}>{t('Retry', 'Повторить')}</button>
          </p>
        ) : (
          <>
            <div>
              <h3>
                {service.name} · {report.environment}
              </h3>
              <p>
                {stamp(report.from)} – {stamp(report.to)}
              </p>
              <p>
                {t('Generated', 'Сформирован')} · {stamp(report.generated_at)}
              </p>
            </div>
            <dl className="svc-facts">
              <div>
                <dt>{t('Requests', 'Запросы')}</dt>
                <dd>{missing ? '—' : report.traffic.requests}</dd>
              </div>
              <div>
                <dt>2xx</dt>
                <dd>{missing ? '—' : report.traffic.success}</dd>
              </div>
              <div>
                <dt>5xx</dt>
                <dd>{missing ? '—' : report.traffic.errors}</dd>
              </div>
              <div>
                <dt>{t('Latency p95', 'Задержка p95')}</dt>
                <dd>{report.traffic.requests ? report.traffic.p95_ms + t(' ms', ' мс') : '—'}</dd>
              </div>
              <div>
                <dt>{t('Open incidents', 'Открытые инциденты')}</dt>
                <dd>{report.open_cases}</dd>
              </div>
            </dl>
            {missing && (
              <p>
                {t(
                  'No HTTP source or traffic in this interval. Request counts are unavailable.',
                  'Нет источника и записей HTTP за выбранный период. Число запросов неизвестно.',
                )}
              </p>
            )}
            {!!report.traffic.training_requests && (
              <p className="svc-warn">
                {t(
                  'Training requests included in these totals',
                  'В том числе запросов из учебных журналов',
                )}{' '}
                · {report.traffic.training_requests}
              </p>
            )}
            <EdgeSummary
              open={openEdge}
              from={report.from}
              to={report.to}
              sources={report.sources}
              edge={report.edge}
            />
            {issue && explanation && (
              <div className="svc-stack svc-source">
                <div className="svc-spread">
                  <h3>
                    {signalName(issue, t)}{' '}
                    {issue.route && (
                      <>
                        · <code>{issue.route}</code>{' '}
                      </>
                    )}
                    · {incidentLabel(issue.status, t)}
                  </h3>
                  <button data-case-entry={issue.id} onClick={() => inspect(issue.id)}>
                    {t('Open incident', 'Открыть инцидент')}
                  </button>
                </div>
                <p>{explanation.reason}</p>
                <p>
                  <strong>{t('Next check', 'Что проверить')}</strong> · {explanation.next}
                </p>
                <dl className="svc-facts">
                  {issue.severity && (
                    <div>
                      <dt>{t('Severity', 'Уровень')}</dt>
                      <dd>{humanizeStatus(issue.severity, ru)}</dd>
                    </div>
                  )}
                  <div>
                    <dt>{t('Confidence', 'Уверенность')}</dt>
                    <dd>{confidenceName(issue.confidence, t)}</dd>
                  </div>
                  <div>
                    <dt>{t('Ownership', 'Ответственный')}</dt>
                    <dd>{issue.owner ? t('Assigned', 'Назначен') : t('Unassigned', 'Не назначен')}</dd>
                  </div>
                  {issue.disposition && (
                    <div>
                      <dt>{t('Disposition', 'Статус дела')}</dt>
                      <dd>{humanizeStatus(issue.disposition, ru)}</dd>
                    </div>
                  )}
                </dl>
                {issue.started_at && issue.updated_at && (
                  <p>
                    {t('First signal', 'Первый сигнал')} · {stamp(issue.started_at)} <br />
                    {t('Assessment updated', 'Оценка обновлена')} · {stamp(issue.updated_at)}
                  </p>
                )}
                {ru && (issue.reason !== explanation.reason || issue.next !== explanation.next) && (
                  <details>
                    <summary>Исходное объяснение правила</summary>
                    <p lang="en">{issue.reason}</p>
                    <p lang="en">{issue.next}</p>
                  </details>
                )}
                <details>
                  <summary>
                    {t('Evidence references', 'Ссылки на записи')} · {issue.evidence_ids?.length || 0}
                  </summary>
                  <ul className="svc-list">
                    {issue.evidence_ids?.map((id) => (
                      <li key={id}>
                        <button data-report-entry={id} onClick={() => evidence(id)}>
                          <code>{id}</code>
                        </button>
                      </li>
                    ))}
                  </ul>
                </details>
              </div>
            )}
            <div className="svc-stack svc-source">
              <h3>{t('Observation limits', 'Границы наблюдения')}</h3>
              <ReportCheck report={report} />
              <ul>
                {report.sources?.map((s) => (
                  <li key={s.id}>
                    <strong>{s.id}</strong> · {statusName(s.status, t, s.format)}{' '}
                    {s.reason && (
                      <>
                        · <code>{s.reason}</code>
                      </>
                    )}
                    <small>
                      {t('Last receipt', 'Последняя запись')} · {stamp(s.last_at)}
                      {s.last_at && Number.isFinite(s.lag_ms) && (
                        <>
                          {' '}
                          · {t('Lag', 'Задержка')} · {s.lag_ms}
                          {t(' ms', ' мс')}
                        </>
                      )}
                      {s.mode === 'live' && (
                        <>
                          {' '}
                          · {t('Checked', 'Проверка')} · {stamp(s.checked_at)}
                        </>
                      )}
                      {s.mode === 'import' && <> · {t('Import', 'Импорт')}</>}
                    </small>
                  </li>
                ))}
              </ul>
              {!report.sources?.length && (
                <p className="svc-warn">
                  {t(
                    'No registered sources in this report.',
                    'В отчёте нет зарегистрированных источников.',
                  )}
                </p>
              )}
              <ul className="svc-report-notes">
                {notes.map((note, i) => (
                  <li key={i}>
                    <p className={note.warning ? 'svc-warn' : undefined}>{note.text}</p>
                  </li>
                ))}
              </ul>
              {notes.some((note) => note.localized) && (
                <details>
                  <summary>Ограничения в оригинале</summary>
                  <ul lang="en" className="svc-report-notes">
                    {report.limitations.map((note, i) => (
                      <li key={i}>
                        <p>{note}</p>
                      </li>
                    ))}
                  </ul>
                </details>
              )}
            </div>
            <p>
              {t(
                'Service and case reports can contain operational IDs, actor names and acknowledgements. Review the file locally. For a summary without names, select Workspace handoff.',
                'В отчётах по сервису и делу могут быть рабочие ID, имена участников и подтверждения. Проверьте файл перед передачей. Для сводки без имён выберите «Передача смены».',
              )}
            </p>
            <div className="svc-actions">
              <button
                className="primary"
                onClick={() =>
                  download(
                    report,
                    'blue-soc-' + report.service + '-' + (report.incident?.id || 'summary') + '.json',
                  )
                }
              >
                <Download size={15} />
                {t('Download report JSON', 'Скачать отчёт JSON')}
              </button>
              <button onClick={retry}>{t('Regenerate', 'Сформировать заново')}</button>
            </div>
          </>
        )}
      </section>
      {report &&
        !result?.failed &&
        reportScope(report, workspace, service.id, service.environment, selected) && (
          <>
            {report.operation && <OperationSnapshot operation={report.operation} />}
            {report.effect && (report.effect.before?.from || report.effect.after?.from) && (
              <Effects effect={report.effect} />
            )}
            {report.deliveries && (
              <NotificationSnapshot
                items={report.deliveries}
                matching={report.delivery_total}
                openHistory={deliveryHistory}
              />
            )}
            <History items={report.history} />
          </>
        )}
    </div>
  )
}
