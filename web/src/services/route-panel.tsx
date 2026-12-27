import { ArrowRight, Plus } from 'lucide-react'
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { useRussian } from '../language'
import { post, useAction, useExpired } from './client'
import { servicePath, stamp, translate } from './model'
import {
  currentRoutes,
  mayExtend,
  reviewRoutes,
  routeIssue,
  routeRequest,
  routesSaved,
  splitRoutes,
  type RoutePreview,
  type RouteReview,
} from './routes'
import { browserTime } from './snapshot-time'
import type { Capabilities, Service } from './types'

type Props = {
  access: Capabilities
  service: Service
  refresh: () => void
  revoke: () => void
}
type Notice = 'changed' | 'expired' | 'unconfirmed' | 'saved'

function Comparison({ plan }: { plan: RoutePreview }) {
  const t = translate(useRussian())
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => {
    if (document.activeElement === document.body) title.current?.focus()
  }, [])
  return (
    <div className="svc-route-review svc-stack">
      <h3 ref={title} tabIndex={-1}>
        {t('Review route changes', 'Проверка маршрутов')}
      </h3>
      <p>
        <code>{plan.service}</code> · {plan.environment} · {t('Valid until', 'Действует до')}{' '}
        {stamp(plan.expires_at)}
      </p>
      <div className="svc-fields">
        <div>
          <strong>
            {t('Kept', 'Сохранятся')} · {plan.current.length}
          </strong>
          <ul>
            {plan.current.map((route) => (
              <li key={route}>
                <code>{route}</code>
              </li>
            ))}
          </ul>
        </div>
        <div>
          <strong>
            {t('To add', 'Добавятся')} · {plan.add.length}
          </strong>
          <ul>
            {plan.add.map((route) => (
              <li key={route}>
                <code>{route}</code>
              </li>
            ))}
          </ul>
        </div>
      </div>
      <div>
        <strong>
          {t('Affected HTTP readers', 'Источники HTTP')} · {plan.readers.length}
        </strong>
        {plan.readers.length ? (
          <ul>
            {plan.readers.map((r) => (
              <li key={r.id}>
                <code>{r.id}</code> · {r.format === 'nginx' ? 'Nginx' : t('Application', 'Приложение')} ·{' '}
                {r.mode === 'live' ? t('Live', 'Поток') : t('Import', 'Импорт')}
                {r.paused && t(' · paused', ' · на паузе')}
              </li>
            ))}
          </ul>
        ) : (
          <p>
            {t(
              'No HTTP reader is connected. The list will apply to future HTTP sources.',
              'Источники HTTP ещё не подключены. Список будет действовать для будущих источников HTTP.',
            )}
          </p>
        )}
      </div>
      <p>
        {t(
          'Reader permissions, file positions and pauses stay in place. Earlier records are unchanged. Previously rejected rows will not be replayed.',
          'Разрешения, позиции чтения и паузы сохранятся. Старые записи не изменятся. Ранее отклонённые строки не будут считаны повторно.',
        )}
      </p>
    </div>
  )
}

export function RoutePanel({ access, service, refresh, revoke }: Props) {
  const t = translate(useRussian())
  const id = useId()
  const button = useRef<HTMLButtonElement>(null)
  const saved = useRef<HTMLParagraphElement>(null)
  const action = useAction(revoke, refresh)
  const [open, expand] = useState(false)
  const [draft, edit] = useState('')
  const [review, setReview] = useState<RouteReview>()
  const [confirmed, confirm] = useState(false)
  const [notice, tell] = useState<Notice>()
  const [operation, setOperation] = useState<'preview' | 'apply'>('preview')
  const allowed = mayExtend(access, service)
  const add = splitRoutes(draft)
  const issue = routeIssue(service.routes, add, t)
  const expired = useExpired(review?.lifetime, review?.started)
  const changed = !!review && (!allowed || !currentRoutes(service, add, review.plan))
  const busy = action.busy
  const path = servicePath(service.id) + '/routes/'
  const invalid = changed || notice === 'changed' || action.status === 409
  const uncertain = notice === 'unconfirmed' || (!invalid && operation === 'apply' && !!action.error)
  const blocked = busy || invalid || uncertain || !!action.error
  function clearReview() {
    setReview(undefined)
    confirm(false)
  }
  useEffect(() => {
    if (changed || expired) {
      clearReview()
      tell(changed ? 'changed' : 'expired')
    }
  }, [changed, expired])

  useLayoutEffect(() => {
    if (notice === 'saved' && !busy && document.activeElement === document.body) saved.current?.focus()
  }, [notice, busy])
  function close() {
    if (busy) return
    clearReview()
    action.clear()
    edit('')
    tell(undefined)
    expand(false)
    button.current?.focus()
  }
  function preview() {
    if (!allowed || blocked || issue || review) return
    setOperation('preview')
    tell(undefined)
    // Account conservatively for time in transit. Never compare a user's
    // local wall clock to the server's approval expiry.
    const started = browserTime()
    void action.run(
      (signal) => post<RoutePreview>(path + 'preview', { add }, signal),
      (plan) => {
        const value = reviewRoutes(service, add, plan, started)
        if (!value) return tell('changed')
        setReview(value)
        confirm(false)
      },
    )
  }
  function apply() {
    if (blocked || !review || expired || !confirmed) return
    const body = routeRequest(access, service, add, review, confirmed, browserTime())
    clearReview()
    if (!body) return tell('expired')
    setOperation('apply')
    void action.run(
      (signal) => post<Service>(path + 'apply', body, signal),
      (reply) => {
        if (!routesSaved(reply, review.plan)) return tell('unconfirmed')
        tell('saved')
        edit('')
        expand(false)
      },
    )
  }
  if (!access.manage || access.lab) return null
  if (!allowed && !open && notice !== 'saved') return null
  const details = allowed && open
  return (
    <div className="svc-routes">
      {allowed && (
        <button
          type="button"
          ref={button}
          className="ghost"
          aria-expanded={open}
          disabled={busy}
          onClick={() => {
            if (open) close()
            else {
              tell(undefined)
              expand(true)
            }
          }}
        >
          <Plus size={15} />
          {t('Add route templates', 'Добавить шаблоны маршрутов')}
        </button>
      )}
      {notice === 'saved' && (
        <p ref={saved} tabIndex={-1} role="status" data-tone="ok">
          {t(
            'Route templates added for future HTTP records.',
            'Шаблоны добавлены для новых записей HTTP.',
          )}
        </p>
      )}
      {open && (
        <div
          className="svc-stack svc-notice"
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.preventDefault()
              close()
            }
          }}
        >
          {details && (
            <>
              <p id={id}>
                {t(
                  'Only exact templates in future HTTP records will be accepted. This does not change Nginx, application routes or traffic. Omit query strings, secrets and personal identifiers.',
                  'Из новых записей HTTP будут приниматься точные шаблоны. Настройки Nginx, маршруты приложения и трафик не изменятся. Не указывайте параметры запроса, секреты и личные идентификаторы.',
                )}
              </p>
              <label>
                {t('New templates, one per line', 'Новые шаблоны по одному в строке')}
                <textarea
                  autoFocus
                  rows={3}
                  maxLength={3104}
                  placeholder="/api/items/{id}"
                  autoComplete="off"
                  spellCheck={false}
                  aria-describedby={id}
                  value={draft}
                  disabled={blocked}
                  onChange={(e) => {
                    edit(e.target.value)
                    clearReview()
                    tell(undefined)
                  }}
                />
              </label>
              <small>
                {t('Available slots', 'Свободно мест')} · {32 - service.routes.length}
              </small>
              {!!draft && issue && <p role="alert">{issue}</p>}
            </>
          )}
          {busy && (
            <p role="status">
              {operation === 'preview'
                ? t('Preparing comparison…', 'Готовим сравнение…')
                : t('Saving route templates…', 'Сохраняем шаблоны…')}
            </p>
          )}
          {notice === 'expired' && (
            <p role="status" className="svc-warn">
              {t(
                'This comparison expired. Review a fresh one.',
                'Время подтверждения истекло. Повторите сравнение.',
              )}
            </p>
          )}
          {!busy && (!allowed || blocked) && (
            <div className="svc-stack">
              <p role="alert">
                {uncertain
                  ? t(
                      'The save was not confirmed. Check the refreshed template list before trying again. Blue SOC will not repeat the write.',
                      'Сохранение не подтверждено. Сверьте обновлённый список перед новой попыткой. Автоматического повтора записи не будет.',
                    )
                  : invalid || !allowed
                    ? t(
                        'The service, readers or approval changed. Refresh the service before another review.',
                        'Сервис, источники или подтверждение изменились. Обновите сервис перед новым сравнением.',
                      )
                    : t(
                        'A verified comparison is unavailable. Refresh the service and try again.',
                        'Нет проверенного сравнения. Обновите сервис и повторите попытку.',
                      )}
              </p>
              <button
                type="button"
                onClick={() => {
                  close()
                  refresh()
                }}
              >
                {t('Refresh route list', 'Обновить маршруты')}
              </button>
            </div>
          )}
          {details && !blocked && !expired && review && (
            <>
              <Comparison plan={review.plan} />
              <label className="svc-check">
                <input type="checkbox" checked={confirmed} onChange={(e) => confirm(e.target.checked)} />
                {t(
                  'I authorize these additional templates for this service.',
                  'Разрешаю добавить эти шаблоны для указанного сервиса.',
                )}
              </label>
            </>
          )}
          <div className="svc-actions">
            <button type="button" disabled={busy} onClick={close}>
              {t('Cancel', 'Отмена')}
            </button>
            {details &&
              !blocked &&
              (review ? (
                <button
                  type="button"
                  className="primary"
                  disabled={!confirmed || expired}
                  onClick={apply}
                >
                  {t('Confirm route additions', 'Подтвердить добавление')}
                </button>
              ) : (
                <button type="button" disabled={!!issue} onClick={preview}>
                  {t('Compare templates', 'Сравнить шаблоны')} <ArrowRight size={15} />
                </button>
              ))}
          </div>
        </div>
      )}
    </div>
  )
}
