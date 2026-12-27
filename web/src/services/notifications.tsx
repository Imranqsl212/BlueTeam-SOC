import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Check, RotateCcw } from 'lucide-react'
import { useRussian } from '../language'
import { failure, post, useAction, useRead } from './client'
import { servicePath, stamp, translate } from './model'
import {
  cycleLimit,
  deliveryLabels,
  receiptReason,
  retryPlan,
  sameRetry,
  type RetryPlan,
} from './delivery'
import { RetryDialog } from './retry-dialog'
import { deliveryPath, forState, hasQueue, latest } from './delivery-query'
import { DeliveryFilter, DeliveryHealth, DeliveryPages } from './delivery-status'
import { deliveryInterval, followDelivery, type DeliveryFollow } from './delivery-follow'
import { InboxLookup, Receiver } from './notification-route'
import type { DeliveryQuery, Snapshot } from './types'

type Props = {
  query?: DeliveryQuery
  landing?: { id?: string }
  move: (query: DeliveryQuery) => void
  workspace: string
  service: string
  manage: boolean
  lab: boolean
  acknowledge: boolean
  refresh: number
  retry: () => void
  revoke: () => void
  inspect: (id: string) => void
}

export function Notifications(props: Props) {
  const { service, acknowledge, revoke, inspect, refresh, retry, query = latest, move } = props
  const t = translate(useRussian())
  const path = servicePath(service) + '/notifications'
  const [review, choose] = useState<RetryPlan>()
  const [submitted, record] = useState<RetryPlan>()
  const [revision, bump] = useState(0)
  const [expired, showExpired] = useState(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const readPath = deliveryPath(path, query)
  const scope = JSON.stringify([props.workspace, readPath, props.manage, revision])
  const [follow, watch] = useState<DeliveryFollow>()
  const active = props.manage && follow?.scope === scope ? follow : undefined
  // Keep receiver drafts mounted while changing pages. Rows and actions
  // belong only to a successful GET for the currently selected page.
  const result = useRead<Snapshot>(
    readPath,
    revoke,
    JSON.stringify([refresh, readPath]),
    active?.interval ?? deliveryInterval,
    JSON.stringify([path, revision]),
  )
  useEffect(() => {
    if (!follow) return
    if (!active || result?.failed || document.hidden) return follow.stop()
    const hide = () => {
      if (document.hidden) follow.stop()
    }
    document.addEventListener('visibilitychange', hide)
    return () => document.removeEventListener('visibilitychange', hide)
  }, [active, follow, result?.failed])
  const data = result?.data
  const current = result?.path === readPath
  const gone = current && result?.status === 409 && query.before.length > 0
  const page = current && !result?.failed ? data : undefined
  const { landing } = props
  const target = useRef<HTMLElement>(null)
  const landed = useRef(false)
  useLayoutEffect(() => {
    if (!landing || !page || landed.current) return
    landed.current = true
    const focus = document.activeElement
    if (focus && focus !== document.body && focus.id !== 'main') return
    const details = target.current?.querySelector('details')
    if (details) details.open = true
    const node = target.current || heading.current
    node?.focus({ preventScroll: true })
    node?.scrollIntoView({ block: target.current ? 'center' : 'start' })
  }, [landing, page])
  const action = useAction(revoke, retry)
  const busy = action.busy || !!review
  const queue = data && hasQueue(data) ? data : undefined
  const controls = { query, busy, move: change }
  const unsupported = !queue && (query.before.length > 0 || query.state !== 'all')
  function change(selection: DeliveryQuery) {
    if (busy) return
    showExpired(false)
    if (selection.state === query.state) {
      heading.current?.focus({ preventScroll: true })
      heading.current?.scrollIntoView({ block: 'start' })
    }
    move(selection)
  }
  useEffect(() => {
    if (!gone) return
    showExpired(true)
    choose(undefined)
    move(forState(query.state))
  }, [gone, move, query.state])
  const confirmed =
    review &&
    !result?.failed &&
    !unsupported &&
    sameRetry(
      review,
      retryPlan(
        page?.deliveries?.find((d) => d.id === review.id),
        props.manage,
      ),
    )

  function submit() {
    if (!review || !confirmed || action.busy || action.error || sameRetry(review, submitted)) return
    void action
      .run(
        (signal) =>
          post<Snapshot>(path + '/retry', { id: review.id, attempts: review.attempts }, signal),
        () => {
          record(review)
          watch(followDelivery(scope, query, review))
        },
      )
      .finally(() => choose(undefined))
  }
  function reload() {
    action.clear()
    choose(undefined)
    bump((value) => value + 1)
  }
  const { kinds, states } = deliveryLabels(t)
  return (
    <section className="svc-panel svc-stack">
      <h2>{t('Notifications', 'Уведомления')}</h2>
      {!result || (!data && (!current || gone)) ? (
        <p role="status">{t('Checking delivery…', 'Проверяем доставку…')}</p>
      ) : (current && result.failed && !gone) || !data ? (
        <p role="alert">
          {t('Delivery state unavailable.', 'Статус доставки недоступен.')}{' '}
          <button onClick={retry}>{t('Retry', 'Повторить')}</button>
        </p>
      ) : (
        <>
          <p>
            {t(
              'The server handles delivery while this tab is closed. To detect failure of the server itself, use an independent monitor.',
              'Сервер отправляет уведомления даже после закрытия вкладки. Для обнаружения сбоя самого сервера нужен независимый мониторинг.',
            )}
          </p>
          <DeliveryHealth data={data} />
          {data.routes?.length ? (
            data.routes.map((route) => (
              <Receiver
                key={JSON.stringify([
                  props.workspace,
                  service,
                  route.receiver,
                  route.channel,
                  props.manage,
                ])}
                {...props}
                route={route}
                deliveries={unsupported ? undefined : page?.deliveries}
                path={path}
                onTestQueued={(id) =>
                  watch(followDelivery(scope, query, { id, kind: 'test', receiver: route.receiver }))
                }
              />
            ))
          ) : (
            <p>
              {t(
                'Ask the operator to configure a local webhook receiver for this service in the private service configuration. Credentials stay on the server.',
                'Попросите администратора добавить локальный получатель webhook для этого сервиса в закрытую конфигурацию сервера. Секреты остаются на сервере.',
              )}
            </p>
          )}
          <h3 ref={heading} tabIndex={-1}>
            {t('Delivery history', 'История доставки')}
          </h3>
          {landing?.id && page && !page.deliveries?.some((item) => item.id === landing.id) && (
            <p role="status">
              {t('This delivery is no longer on this page.', 'Этой доставки больше нет на странице.')}{' '}
              <code>{landing.id}</code>
            </p>
          )}
          {expired && (
            <p role="status">
              {t(
                'The saved page expired. Showing the latest deliveries for this filter.',
                'Страница устарела. Показаны последние доставки по выбранному фильтру.',
              )}
            </p>
          )}
          {queue && <DeliveryFilter queue={queue} {...controls} loading={!page} />}
          {unsupported && (
            <p role="alert">
              {t(
                'This server did not return a filtered history.',
                'Сервер не вернул историю по выбранному фильтру.',
              )}{' '}
              <button onClick={() => change(latest)}>
                {t('Show latest deliveries', 'Показать последние доставки')}
              </button>
            </p>
          )}
          <p>
            {t(
              'Channel acceptance confirms delivery to the receiver. A separate acknowledgement records who reviewed it.',
              'Приём каналом подтверждает доставку до получателя. Отдельная отметка фиксирует, кто ознакомился с сообщением.',
            )}
          </p>
          {action.error && (
            <p role="alert">
              {action.status === 409
                ? t(
                    'The delivery or incident changed. Check the updated history before confirming again.',
                    'Доставка или дело изменились. Перед новым подтверждением сверьте обновлённую историю.',
                  )
                : failure(t)}{' '}
              <button type="button" onClick={reload}>
                {t('Refresh deliveries', 'Обновить доставки')}
              </button>
            </p>
          )}
          {submitted && !action.error && (
            <p role="status">
              {t(
                'The retry request was recorded. Check the current status of this ID in Delivery history.',
                'Запрос на повтор зарегистрирован. Сверьте текущий статус этого ID в истории доставки.',
              )}{' '}
              <code>{submitted.id}</code>
            </p>
          )}
          {review && (
            <RetryDialog
              service={service}
              plan={review}
              busy={action.busy}
              valid={!!confirmed}
              close={() => choose(undefined)}
              submit={submit}
            />
          )}
          {!page ? (
            <p role="status">{t('Loading deliveries…', 'Загружаем доставки…')}</p>
          ) : unsupported ? null : page.deliveries?.length ? (
            page.deliveries.map((item) => {
              const plan = retryPlan(item, props.manage)
              return (
                <article
                  className="svc-source svc-stack"
                  data-delivery-id={item.id}
                  key={item.id}
                  ref={landing?.id === item.id ? target : undefined}
                  tabIndex={landing?.id === item.id ? -1 : undefined}
                >
                  <div className="svc-spread">
                    <div>
                      <h3>
                        {kinds[item.kind]} · {item.receiver} {item.route && '· ' + item.route}
                      </h3>
                      <p>{stamp(item.created_at)}</p>
                    </div>
                    <strong
                      data-tone={
                        item.status === 'failed' ? 'high' : item.status === 'accepted' ? 'ok' : 'warn'
                      }
                    >
                      {states[item.status]}
                    </strong>
                  </div>
                  <p>
                    {t('Attempts', 'Попытки')} {item.attempts}{' '}
                    {item.next_at && '· ' + t('Next', 'Далее') + ' ' + stamp(item.next_at)}
                    {item.accepted_at &&
                      ' · ' + t('Accepted', 'Принято') + ' ' + stamp(item.accepted_at)}
                    {(!!item.retry_count || plan) && (
                      <>
                        {' '}
                        · {t('Manual cycles', 'Ручные повторы')} {item.retry_count || 0} / {cycleLimit}
                      </>
                    )}
                  </p>
                  {item.reason && <p>{receiptReason(item.reason, t)}</p>}
                  {item.kind === 'test' && item.status === 'failed' && props.manage && (
                    <p>
                      {t(
                        'Check the route above and send a new test notification.',
                        'Проверьте маршрут выше и отправьте новое тестовое уведомление.',
                      )}
                    </p>
                  )}
                  <p>
                    {item.acknowledged_at
                      ? t('Acknowledged by ', 'Ознакомился пользователь ') +
                        item.acknowledged_by +
                        ' · ' +
                        stamp(item.acknowledged_at)
                      : t('No human acknowledgement', 'Нет подтверждения от человека')}
                  </p>
                  <div className="svc-actions">
                    {item.case_id && (
                      <button
                        type="button"
                        data-case-entry={item.case_id}
                        onClick={() => inspect(item.case_id)}
                      >
                        {t('Open incident', 'Открыть инцидент')}
                      </button>
                    )}
                    {plan && !sameRetry(plan, submitted) && (
                      <button
                        type="button"
                        disabled={action.busy || !!action.error}
                        onClick={() => {
                          record(undefined)
                          choose(plan)
                        }}
                      >
                        <RotateCcw size={15} />
                        {t('Review retry', 'Проверить перед повтором')}
                      </button>
                    )}
                    {acknowledge && item.status === 'accepted' && !item.acknowledged_at && (
                      <button
                        type="button"
                        disabled={action.busy || !!action.error}
                        onClick={() => {
                          record(undefined)
                          void action.run((signal) =>
                            post<Snapshot>(path + '/acknowledge', { id: item.id }, signal),
                          )
                        }}
                      >
                        <Check size={15} />
                        {t('Acknowledge', 'Отметить прочитанным')}
                      </button>
                    )}
                  </div>
                  <details>
                    <summary>{t('Delivery ID', 'ID доставки')}</summary>
                    <code>{item.id}</code>
                    {item.reason && (
                      <p>
                        {t('Reason', 'Причина')} · <code>{item.reason}</code>
                      </p>
                    )}
                    {props.manage && props.lab === false && (
                      <InboxLookup
                        route={page.routes?.find((route) => route.receiver === item.receiver)}
                        id={item.id}
                      />
                    )}
                  </details>
                </article>
              )
            })
          ) : (
            <p>
              {query.state !== 'all' || query.before.length
                ? t(
                    'No deliveries on this page match the filter.',
                    'Нет доставок по выбранному фильтру на этой странице.',
                  )
                : t('No deliveries recorded.', 'Доставок ещё нет.')}
            </p>
          )}
          {page && queue && queue.visible > 8 && <DeliveryPages queue={queue} {...controls} />}
        </>
      )}
    </section>
  )
}
