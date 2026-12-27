import { useEffect, useState } from 'react'
import { Bell, ListChecks, Send } from 'lucide-react'
import { useRussian } from '../language'
import { failure, post, useAction } from './client'
import { deliveryLabels, receiptReason } from './delivery'
import { latest } from './delivery-query'
import { stamp, translate } from './model'
import {
  sameSelection,
  saveRoute,
  selection,
  validPlan,
  type NotificationPlan,
  type Selection,
} from './notification-plan'
import { PlanView } from './notification-plan-view'
import { instant } from './snapshot-time'
import type { DeliveryQuery, Route, Snapshot } from './types'

type Props = {
  path: string
  workspace: string
  service: string
  route: Route
  deliveries?: Snapshot['deliveries']
  manage: boolean
  lab: boolean
  query?: DeliveryQuery
  move: (query: DeliveryQuery) => void
  inspect: (id: string) => void
  onTestQueued: (id: string) => void
  retry: () => void
  revoke: () => void
}

type Draft = {
  base: Route
  desired: Selection
  needsReview: boolean
  plan?: NotificationPlan
}

function TestStatus({ id, route, deliveries }: Pick<Props, 'route' | 'deliveries'> & { id: string }) {
  const t = translate(useRussian())
  // The POST confirms queueing only. A filter or page change can hide this
  // receipt even while the service-wide counters report an acceptance.
  const matches = deliveries?.filter((item) => item.id === id)
  if (matches?.length !== 1 || !/^[a-f0-9]{64}$/.test(id)) return null
  const item = matches[0]
  if (item.kind !== 'test' || item.receiver !== route.receiver || item.case_id || item.retry_count)
    return null

  const { kinds, states } = deliveryLabels(t)
  const accepted = item.status === 'accepted'
  const failed = item.status === 'failed'
  const unavailable =
    (item.status === 'queued' || item.status === 'retrying') && item.reason === 'receiver_unavailable'
  const next = item.status === 'retrying' && instant(item.next_at) !== undefined
  const at = accepted ? item.accepted_at : next ? item.next_at : item.created_at
  if (
    !Object.hasOwn(states, item.status) ||
    instant(at) === undefined ||
    (accepted ? item.reason : item.accepted_at)
  )
    return null

  return (
    <p aria-live="polite" aria-atomic="true" data-test-delivery={item.status}>
      <strong data-tone={accepted ? 'ok' : failed ? 'high' : 'warn'}>
        {kinds.test} ·{' '}
        {unavailable ? t('Receiver unavailable', 'Получатель недоступен') : states[item.status]}
      </strong>{' '}
      · {!accepted && (next ? t('Next attempt', 'Следующая попытка') : t('Created', 'Создано'))}{' '}
      <time dateTime={at}>{stamp(at)}</time>
      {accepted ? (
        <small>
          {t(
            'Channel acceptance does not confirm that a person read the message.',
            'Приём каналом не подтверждает, что человек прочитал сообщение.',
          )}
        </small>
      ) : item.reason ? (
        <small>{receiptReason(item.reason, t)}</small>
      ) : null}
    </p>
  )
}

export function InboxLookup({ route, id }: { route?: Route; id: string }) {
  const t = translate(useRussian())
  if (route?.channel !== 'webhook' || typeof id !== 'string' || !/^[a-f0-9]{64}$/.test(id)) return null
  return (
    <details className="svc-inbox-lookup">
      <summary>
        {t(
          'If you installed Blue Inbox with one-site.sh',
          'Если вы установили Blue Inbox через one-site.sh',
        )}
      </summary>
      <p>
        {t(
          'Run these commands on the server from the verified console directory. For another webhook, check the delivery ID in its own log.',
          'На сервере выполните команды из проверенного каталога панели. Для другого webhook сверьте ID доставки в журнале его получателя.',
        )}
      </p>
      <p>{t('Find the receipt for this ID', 'Найти квитанцию по этому ID')}</p>
      <pre>sh one-site.sh receipt {id}</pre>
      <p>{t('List recent unread messages', 'Показать последние непрочитанные сообщения')}</p>
      <pre>sh one-site.sh inbox</pre>
      <small>
        {t(
          'Channel acceptance, read status in Blue Inbox and human acknowledgement in the console are separate. Neither command changes them.',
          'Приём каналом, прочтение в Blue Inbox и подтверждение человеком в панели учитываются отдельно. Обе команды оставляют эти отметки без изменений.',
        )}
      </small>
    </details>
  )
}

export function Receiver({
  path,
  workspace,
  service,
  route,
  deliveries,
  manage,
  lab,
  query = latest,
  onTestQueued,
  move,
  inspect,
  retry,
  revoke,
}: Props) {
  const t = translate(useRussian())
  const [draft, edit] = useState<Draft>()
  const [notice, tell] = useState<'saved' | 'changed' | 'unconfirmed'>()
  const [receipt, confirm] = useState('')
  const preview = useAction(revoke, () => {})
  const save = useAction(revoke, retry)
  const test = useAction(revoke, retry)
  const proposed = draft?.desired || selection(route)
  const changed = !!draft && !sameSelection(draft.base, route)
  const plan =
    draft?.plan && !changed && validPlan(draft.plan, workspace, service, route, proposed)
      ? draft.plan
      : undefined
  const selected = saveRoute(workspace, service, route, proposed, plan, changed || !!draft?.needsReview)
  const busy = preview.busy || save.busy || test.busy
  const conflict = changed || notice === 'changed' || save.status === 409 || preview.status === 409
  // Invalidate a reviewed draft as soon as polling observes a different
  // route. Switching away and back must not silently restore its revision.
  useEffect(() => {
    if (!changed || busy || !draft) return
    if (notice !== 'unconfirmed') tell('changed')
    edit({ base: route, desired: draft.desired, needsReview: true })
  }, [changed, busy, draft, route, notice])
  const levels = {
    low: t('Low and above', 'От низкой'),
    medium: t('Medium and above', 'От средней'),
    high: t('High only', 'Только высокая'),
  }

  function amend(change: Partial<Pick<Route, 'enabled' | 'min_severity'>>) {
    if (busy || !manage) return
    // Editing invalidates the old revision, even if the user later restores
    // the same values. A reviewed or stale draft can never silently bypass review.
    edit({
      base: draft?.base || route,
      desired: { ...proposed, ...change },
      needsReview: !!draft?.needsReview || conflict,
    })
    tell(undefined)
    preview.clear()
    save.clear()
  }

  function compare() {
    if (busy || !manage) return
    const next = { base: route, desired: proposed, needsReview: true }
    edit(next)
    tell(undefined)
    save.clear()
    void preview.run(
      (signal) => post<NotificationPlan>(path + '/preview', selection(proposed), signal),
      (result) => {
        if (!validPlan(result, workspace, service, route, proposed)) return tell('changed')
        edit({ ...next, plan: result })
      },
    )
  }

  function configure() {
    if (!manage || busy || !selected) return
    // A write that loses its response is reconciled by the normal GET.
    // Until then an explicit comparison is needed for another change.
    edit({ base: route, desired: proposed, needsReview: true })
    tell(undefined)
    preview.clear()
    confirm('')
    void save.run(
      (signal) => post<Snapshot>(path + '/configure', selected, signal),
      (result) => {
        const confirmed =
          Array.isArray(result?.routes) &&
          result.routes.some((r) => sameSelection(r, proposed) && r.channel === route.channel)
        if (!confirmed) return tell('unconfirmed')
        tell('saved')
        edit(undefined)
      },
    )
  }

  function channelTest() {
    if (!manage || busy) return
    confirm('')
    void test.run(
      (signal) => post<{ id: string }>(path + '/test', { receiver: route.receiver }, signal),
      (result) => {
        confirm(result.id)
        onTestQueued(result.id)
      },
    )
  }

  return (
    <article className="svc-stack svc-source">
      <h3>
        {route.receiver} · {route.channel}
      </h3>
      <p>
        {route.enabled
          ? t('Routing on', 'Маршрутизация включена')
          : t('New incident deliveries paused', 'Доставка новых инцидентов на паузе')}{' '}
        · {levels[route.min_severity]}
      </p>
      {manage && (
        <>
          <div className="svc-actions">
            <label>
              {t('Minimum severity', 'Минимальная важность')}
              <select
                value={proposed.min_severity}
                disabled={busy}
                onChange={(e) => amend({ min_severity: e.target.value as Route['min_severity'] })}
              >
                {Object.entries(levels).map(([key, value]) => (
                  <option key={key} value={key}>
                    {value}
                  </option>
                ))}
              </select>
            </label>
            <label className="svc-check">
              <input
                type="checkbox"
                checked={proposed.enabled}
                disabled={busy}
                onChange={(e) => amend({ enabled: e.target.checked })}
              />
              {t('Send incident updates', 'Отправлять изменения по инцидентам')}
            </label>
          </div>
          <p>
            {t(
              'New incidents must meet the selected severity. Recovery notifications follow an earlier alert for the same receiver. Updating a case alone sends nothing.',
              'Новое дело должно достигать выбранной важности. Восстановление отправляется вслед за тревогой тому же получателю. Простое обновление дела не создаёт уведомления.',
            )}
          </p>
          <div className="svc-actions">
            <button type="button" disabled={busy} onClick={compare}>
              <ListChecks size={15} />
              {t('Preview route', 'Проверить условия')}
            </button>
            <button type="button" className="primary" disabled={busy || !selected} onClick={configure}>
              <Bell size={15} />
              {t('Save route', 'Сохранить маршрут')}
            </button>
            <button type="button" disabled={busy} onClick={channelTest}>
              <Send size={15} />
              {t('Send test notification', 'Отправить тестовое уведомление')}
            </button>
          </div>
          {preview.busy ? (
            <p role="status">{t('Checking conditions…', 'Проверяем условия…')}</p>
          ) : save.busy ? (
            <p role="status">{t('Saving delivery settings…', 'Сохраняем условия доставки…')}</p>
          ) : notice === 'unconfirmed' || (save.error && save.status !== 409) ? (
            <p role="alert">{failure(t)}</p>
          ) : conflict ? (
            <p role="alert">
              {t(
                'Settings changed or could not be verified. Preview the route again before saving.',
                'Условия изменились или не подтверждены. Перед сохранением проверьте их снова.',
              )}
            </p>
          ) : preview.error ? (
            <p role="alert">
              {t(
                'Could not load the route preview. No settings were changed.',
                'Предпросмотр маршрута недоступен. Настройки не изменились.',
              )}
            </p>
          ) : !plan && draft?.needsReview && !sameSelection(route, proposed) ? (
            <p role="status">
              {t(
                'Preview the edited settings before saving.',
                'Перед сохранением проверьте новые условия.',
              )}
            </p>
          ) : notice === 'saved' ? (
            <p role="status">{t('Delivery settings saved.', 'Настройки доставки сохранены.')}</p>
          ) : null}
          {plan && <PlanView plan={plan} inspect={inspect} />}
          {draft && !busy && !sameSelection(route, proposed) && (
            <div className="svc-actions">
              <button
                type="button"
                onClick={() => {
                  edit({
                    base: route,
                    desired: selection(route),
                    needsReview: draft.needsReview || conflict,
                  })
                  tell(undefined)
                  preview.clear()
                  save.clear()
                }}
              >
                {t('Use current settings', 'Вернуть текущие условия')}
              </button>
            </div>
          )}
          {test.busy && (
            <p role="status">{t('Requesting channel test…', 'Запрашиваем проверку канала…')}</p>
          )}
          {test.error && <p role="alert">{failure(t)}</p>}
          {receipt && (
            <p role="status">
              {t(
                'Test queued. Check its current status in Delivery history.',
                'Тест поставлен в очередь. Текущий статус смотрите в истории доставки.',
              )}{' '}
              <code>{receipt}</code>
              {(query.state !== 'all' || query.before.length > 0) && (
                <button type="button" onClick={() => move(latest)}>
                  {t('Show latest deliveries', 'Показать последние доставки')}
                </button>
              )}
            </p>
          )}
          {receipt && <TestStatus route={route} id={receipt} deliveries={deliveries} />}
          {receipt && lab === false && <InboxLookup route={route} id={receipt} />}
        </>
      )}
    </article>
  )
}
