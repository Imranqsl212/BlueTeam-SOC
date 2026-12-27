import { useRussian } from '../language'
import { deliveryLabels } from './delivery'
import { stamp, translate } from './model'
import type { ReportDelivery, ReportOperation } from './protection'
import { duration, statusLabel } from './protection-view'
import { deliverySummary } from './report-model'

export function OperationSnapshot({ operation }: { operation: ReportOperation }) {
  const t = translate(useRussian())
  const references = [
    [t('Case', 'Дело'), operation.case_id],
    [t('Operation', 'Операция'), operation.operation_id],
    [t('Profile', 'Профиль'), operation.profile],
    [t('Original policy', 'Исходная политика'), operation.original_version],
    [t('Applied policy', 'Применённая политика'), operation.active_version],
    [t('Last recorded policy', 'Последняя записанная политика'), operation.last_version],
    [t('Second site', 'Второй сайт'), operation.second_version],
  ]
  return (
    <section className="svc-panel svc-stack">
      <div className="svc-spread">
        <h2>{t('Latest recorded action', 'Последняя мера в журнале')}</h2>
        <strong>{statusLabel(operation.status, t)}</strong>
      </div>
      <p>
        <code>{operation.route}</code> · {t('Requested duration', 'Запрошенный срок')} ·{' '}
        {duration(operation.duration_seconds, t)}
      </p>
      <dl className="svc-facts">
        <div>
          <dt>{t('Proposed', 'Предложено')}</dt>
          <dd>
            {operation.proposer || '—'}
            <small>{stamp(operation.created_at)}</small>
          </dd>
        </div>
        <div>
          <dt>{t('Approved', 'Согласовано')}</dt>
          <dd>
            {operation.approver || '—'}
            {operation.approved_at && <small>{stamp(operation.approved_at)}</small>}
          </dd>
        </div>
        <div>
          <dt>{t('Started', 'Начало')}</dt>
          <dd>{stamp(operation.started_at)}</dd>
        </div>
        <div>
          <dt>{t('Ended', 'Завершение')}</dt>
          <dd>{stamp(operation.ended_at)}</dd>
        </div>
      </dl>
      <details>
        <summary>{t('Action and policy references', 'Идентификаторы меры и версий')}</summary>
        <dl className="svc-values">
          {references.map(
            ([label, value]) =>
              value && (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>
                    <code>{value}</code>
                  </dd>
                </div>
              ),
          )}
        </dl>
      </details>
    </section>
  )
}

export function NotificationSnapshot({
  items,
  matching,
  openHistory,
}: {
  items: ReportDelivery[]
  matching?: number
  openHistory: () => void
}) {
  const t = translate(useRussian())
  const { kinds, states } = deliveryLabels(t)
  const { total, accepted, acknowledged, failed } = deliverySummary(items)
  return (
    <section className="svc-panel svc-stack">
      <h2>{t('Notification receipts', 'Доставка уведомлений')}</h2>
      {!total ? (
        <p>{t('No case notifications in this selection.', 'В выборке нет уведомлений по делам.')}</p>
      ) : (
        <>
          <dl className="svc-facts">
            <div>
              <dt>{t('In report', 'В отчёте')}</dt>
              <dd>{total}</dd>
            </div>
            <div>
              <dt>{states.accepted}</dt>
              <dd>{accepted}</dd>
            </div>
            <div>
              <dt>{t('Acknowledged by a person', 'Подтверждено человеком')}</dt>
              <dd>{acknowledged}</dd>
            </div>
            <div>
              <dt>{t('Failed', 'Ошибки доставки')}</dt>
              <dd>{failed}</dd>
            </div>
          </dl>
          {matching !== undefined && matching > total && (
            <p className="svc-warn">
              {t('Matching receipts in retained history', 'Подходящих квитанций в сохранённой истории')}{' '}
              · {matching}.{' '}
              {t(
                'Counts above cover the latest receipts in this report.',
                'В показатели выше включены только последние квитанции отчёта.',
              )}{' '}
              <button type="button" onClick={openHistory}>
                {t('Open delivery history', 'Открыть журнал доставки')}
              </button>
            </p>
          )}
          <details>
            <summary>{t('Delivery timeline', 'Хронология доставки')}</summary>
            <ol className="svc-history">
              {items.map((d, i) => (
                <li key={i}>
                  <time dateTime={d.created_at}>{stamp(d.created_at)}</time>
                  <span>
                    <strong>{kinds[d.kind]}</strong> · {states[d.status]}
                    {d.accepted_at && (
                      <small>
                        {t('Received', 'Получено')} · {stamp(d.accepted_at)}
                      </small>
                    )}
                    {d.acknowledged_at && (
                      <small>
                        {t('Acknowledged', 'Подтверждено')} · {d.acknowledged_by || '—'} ·{' '}
                        {stamp(d.acknowledged_at)}
                      </small>
                    )}
                  </span>
                  <span>
                    {t('Attempts', 'Попыток')} · {d.attempts}
                    <small>
                      <code>{d.case_id}</code>
                    </small>
                  </span>
                </li>
              ))}
            </ol>
          </details>
        </>
      )}
    </section>
  )
}
