import { analystSummary } from './report-model'
import { useRussian } from '../language'
import { servicePath, stamp, translate, type Text } from './model'
import {
  equalSeconds,
  effectBounds,
  orderShare,
  probes,
  share,
  type ActionLog,
  type Effect,
  type Gateway,
  type Metrics,
  type Mode,
  type Proposal,
} from './protection'

export const protectionPath = (service: string, caseID = '') =>
  servicePath(service) + '/protection' + (caseID ? '?case=' + encodeURIComponent(caseID) : '')

export function modeLabel(mode: Mode, t: Text) {
  switch (mode) {
    case 'observe':
      return t('Observation only', 'Только наблюдение')
    case 'active':
      return t('Limit verified', 'Ограничение подтверждено')
    case 'restored':
      return t('Observation restored', 'Наблюдение восстановлено')
    case 'conflict':
      return t('Policy conflict', 'Конфликт политики')
    case 'unavailable':
      return t('No managed gateway', 'Нет управляемого шлюза')
    default:
      return t('Unconfirmed', 'Не подтверждено')
  }
}

export function statusLabel(status: Proposal['status'], t: Text) {
  const labels: Record<Proposal['status'], string> = {
    pending: t('Awaiting approval', 'Ожидает согласования'),
    applying: t('Applying', 'Применяется'),
    active: t('Recorded as applied', 'В журнале отмечено применение'),
    rolling_back: t('Restoring observation', 'Возврат к наблюдению'),
    rolled_back: t('Manual rollback', 'Ручная отмена'),
    expired: t('Expired', 'Срок истёк'),
    cancelled: t('Proposal cancelled', 'Предложение отменено'),
    stale: t('New approval required', 'Нужно новое согласование'),
    conflict: t('Conflict', 'Конфликт'),
    unconfirmed: t('Unconfirmed', 'Не подтверждено'),
  }
  return Object.hasOwn(labels, status) ? labels[status] : t('Unknown', 'Неизвестно')
}

export function actionLabel(action: string, t: Text) {
  const labels: Record<string, string> = {
    opened: t('Incident opened', 'Создано дело'),
    updated: t('New evidence', 'Дополнено дело'),
    corrected: t('Assessment corrected', 'Оценка уточнена'),
    recovered: t('Recovery recorded', 'Зафиксировано восстановление'),
    proposed: t('Limit proposed', 'Предложено ограничение'),
    approved: t('Limit approved', 'Ограничение согласовано'),
    observation_checked: t('Observation checked', 'Наблюдение проверено'),
    active: t('Limit verified', 'Ограничение подтверждено'),
    test_saved: t('Regression test saved', 'Регрессионный тест сохранён'),
    analyst_edit: t('Analyst decision', 'Решение аналитика'),
    effect_confirmed: t('Effect recorded', 'Эффект зафиксирован'),
    rules_changed: t('Detection thresholds changed', 'Пороги обнаружения изменены'),
    notification_route: t('Delivery settings changed', 'Условия доставки изменены'),
    routes_added: t('HTTP route templates added', 'Добавлены шаблоны маршрутов HTTP'),
    retention_changed: t('Retention setting changed', 'Срок хранения изменён'),
    records_expired: t('Records expired', 'Записи удалены по сроку хранения'),
    rollback_requested: t('Rollback requested', 'Запрошена отмена'),
    rolled_back: t('Limit rolled back', 'Ограничение отменено'),
    expired: t('Limit expired', 'Срок ограничения истёк'),
    cancelled: t('Proposal cancelled', 'Предложение отозвано'),
    stale: t('New approval required', 'Нужно новое согласование'),
    conflict: t('Policy conflict', 'Конфликт политики'),
    unconfirmed: t('Unconfirmed state', 'Состояние не подтверждено'),
    admission_changed: t('Command withheld after review', 'После проверки команда не отправлена'),
  }
  return Object.hasOwn(labels, action) ? labels[action] : action
}

export function duration(seconds: number, t: Text) {
  if (!Number.isFinite(seconds) || seconds <= 0) return '—'
  return seconds % 60 === 0 ? seconds / 60 + t(' min', ' мин') : seconds + t(' s', ' с')
}

export function previewExplanation(code: string, t: Text) {
  const labels: Record<string, string> = {
    gateway_unreachable: t(
      'The gateway did not respond. Check its local service.',
      'Шлюз не ответил. Проверьте его локальную службу.',
    ),
    insufficient_data: t(
      'Too few observations to compare these intervals.',
      'Недостаточно наблюдений для сравнения интервалов.',
    ),
    unavailable: t('No managed gateway is configured here.', 'Управляемый шлюз здесь не настроен.'),
    policy_changed: t(
      'The policy version has changed. Review it before starting again.',
      'Версия политики изменилась. Сверьте её перед повтором.',
    ),
  }
  return Object.hasOwn(labels, code) ? labels[code] : code
}

function metricValue(value: Metrics, key: keyof Metrics | 'share', ru: boolean) {
  if (!value || !value.from || !value.to) return '—'
  if (key === 'share' || key === 'order_success') {
    const orders = key === 'order_success'
    const n = orders ? orderShare(value) : share(value)
    if (n === null) return '—'
    const percent = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US', {
      style: 'percent',
      maximumFractionDigits: 1,
    }).format(n)
    return orders ? percent + ' (' + value.order_success + '/' + value.orders + ')' : percent
  }
  if (key === 'p95_ms' && !value.requests) return '—'
  const n = value[key]
  return typeof n === 'number' && Number.isFinite(n)
    ? new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US', { maximumFractionDigits: 2 }).format(n)
    : '—'
}

export function Effects({ effect }: { effect: Effect }) {
  const ru = useRussian()
  const t = translate(ru)
  const seconds = equalSeconds(effect, ru)
  const values: Array<[string, keyof Metrics | 'share']> = [
    [t('Requests', 'Запросы'), 'requests'],
    [t('Admitted', 'Пропущено шлюзом'), 'passed'],
    [t('Limited', 'Ограничено'), 'limited'],
    [t('Share of 2xx', 'Доля 2xx'), 'share'],
    ['5xx', 'errors'],
    [t('p95, ms', 'p95, мс'), 'p95_ms'],
    [t('Share of 2xx · /api/orders', 'Доля 2xx · /api/orders'), 'order_success'],
  ]
  const ranges = [effect?.before, effect?.after]
  const bounds = ranges.map(effectBounds)
  return (
    <section className="svc-panel svc-stack">
      <h2>
        {t('Measured effect', 'Измеренный эффект')} · <code>/api/login</code>
      </h2>
      {seconds !== undefined ? (
        <p>
          <strong>
            {t('Equal windows · ', 'Равные интервалы · по ')}
            {seconds}
            {t(' s each', ' с')}
          </strong>
        </p>
      ) : (
        <p className="svc-warn">
          {t(
            'There is not enough comparable evidence. Missing logs cannot establish recovery.',
            'Недостаточно сопоставимых данных. Пропажа журналов не подтверждает восстановление.',
          )}
          {effect?.reason && <> {previewExplanation(effect.reason, t)}</>}
        </p>
      )}
      {ranges.some((m) => m?.from && m?.to) && (
        <>
          <table className="svc-effect">
            <thead>
              <tr>
                <th scope="col">{t('Metric', 'Показатель')}</th>
                <th scope="col">{t('Before', 'До')}</th>
                <th scope="col">{t('After', 'После')}</th>
              </tr>
            </thead>
            <tbody>
              {values.map(([label, key]) => (
                <tr key={key}>
                  <th scope="row">{label}</th>
                  {ranges.map((m, i) => (
                    <td key={i}>{metricValue(m, key, ru)}</td>
                  ))}
                </tr>
              ))}
              <tr>
                <th scope="row">{t('Interval · UTC', 'Интервал · UTC')}</th>
                {bounds.map((range, i) => (
                  <td key={i} title={range?.exact}>
                    {range ? (
                      <>
                        {range.start}
                        {' – '}
                        <wbr />
                        {range.end}
                      </>
                    ) : (
                      '—'
                    )}
                  </td>
                ))}
              </tr>
            </tbody>
          </table>
          {bounds.some(Boolean) && (
            <details className="svc-effect-bounds">
              <summary>{t('Exact UTC boundaries', 'Точные границы в UTC')}</summary>
              <p>
                {t(
                  'Each interval includes its start and excludes its end.',
                  'Начало каждого интервала включено, конец исключён.',
                )}
              </p>
              <dl className="svc-values">
                {bounds.map(
                  (range, i) =>
                    range && (
                      <div key={i}>
                        <dt>{i === 0 ? t('Before', 'До') : t('After', 'После')}</dt>
                        <dd>
                          <code>{range.exact}</code>
                        </dd>
                      </div>
                    ),
                )}
              </dl>
            </details>
          )}
          <p>
            {t(
              'Gateway records may include lab checks. The orders row shows successful HTTP responses among requests to /api/orders in the same interval. A 2xx response alone cannot confirm a sign-in or purchase.',
              'Журнал шлюза может включать проверки стенда. В строке /api/orders показаны успешные HTTP-ответы и число запросов за тот же период. Код 2xx сам по себе не подтверждает вход или покупку.',
            )}
          </p>
        </>
      )}
    </section>
  )
}

export function Controls({ gateway, children }: { gateway: Gateway; children?: React.ReactNode }) {
  const t = translate(useRussian())
  const c = gateway.controls
  const status = probes(gateway)
  const verified = gateway.verified && !!gateway.version
  return (
    <section className="svc-panel svc-stack">
      <h2>{t('Gateway checks', 'Проверки шлюза')}</h2>
      {!verified && (
        <p className="svc-warn">
          {t(
            'The current version is unconfirmed. Previous checks describe only the previous transition.',
            'Текущая версия не подтверждена. Сохранённые проверки относятся только к прошлому переключению.',
          )}
        </p>
      )}
      {status === 'none' ? (
        <p>
          {t(
            'No transition checks yet. They run when the profile changes.',
            'Проверок при переключении ещё не было. Они выполняются при изменении профиля.',
          )}
        </p>
      ) : (
        <>
          <dl className="svc-values svc-controls">
            <div>
              <dt>{t('Second login check', 'Повторный запрос входа')}</dt>
              <dd>
                {c.login || '—'} <code>{c.decision || '—'}</code>
              </dd>
            </div>
            <div>
              <dt>
                {t('Orders', 'Заказы')} · <code>/api/orders</code>
              </dt>
              <dd>{c.orders || '—'}</dd>
            </div>
            <div>
              <dt>
                {t('Second service', 'Второй сервис')} · <code>/api/login</code>
              </dt>
              <dd>{c.second || '—'}</dd>
            </div>
          </dl>
          <p className={status === 'incomplete' ? 'svc-warn' : ''}>
            {status === 'limited'
              ? t(
                  'The gateway rejected the second login check. The orders route and the other service both responded successfully.',
                  'Шлюз отклонил второй запрос входа. Маршрут заказов и второй сервис ответили успешно.',
                )
              : status === 'observed'
                ? t(
                    'The gateway recorded a dry-run decision and passed the login check through.',
                    'Шлюз записал прогноз ограничения и пропустил запрос входа.',
                  )
                : t(
                    'The checks do not confirm a clean transition.',
                    'Проверки не подтверждают корректное переключение.',
                  )}
          </p>
          <small>
            {t(
              'Last transition checks. Their requests may also appear in the traffic log.',
              'Ответы последних контрольных запросов при переключении. Сами запросы могут попадать и в журнал трафика.',
            )}
          </small>
        </>
      )}
      {children}
      <details>
        <summary>{t('Versions and operation', 'Версии и операция')}</summary>
        <dl className="svc-values">
          <div>
            <dt>{t('Policy', 'Политика')}</dt>
            <dd>
              <code>{gateway.version || '—'}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Second service', 'Второй сервис')}</dt>
            <dd>
              <code>{c?.second_version || '—'}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Operation', 'Операция')}</dt>
            <dd>
              <code>{gateway.operation_id || '—'}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Last verification', 'Последняя проверка')}</dt>
            <dd>{stamp(gateway.last_verified_at)}</dd>
          </div>
        </dl>
      </details>
    </section>
  )
}

export function History({ items }: { items: ActionLog[] }) {
  const ru = useRussian()
  const t = translate(ru)
  return (
    <section className="svc-panel svc-stack">
      <h2>{t('Decision history', 'История решений')}</h2>
      {!items?.length ? (
        <p>{t('No decisions in this selection.', 'В выборке ещё нет решений.')}</p>
      ) : (
        <ol className="svc-history">
          {items.map((row, i) => (
            <li key={i}>
              <time dateTime={row.at}>{stamp(row.at)}</time>
              <span>
                <strong>{actionLabel(row.action, t)}</strong> · {row.actor}
                {ru &&
                row.reason &&
                ['retention_changed', 'records_expired', 'routes_added', 'notification_route'].includes(
                  row.action,
                ) ? (
                  <details>
                    <summary>{t('Details', 'Подробности')}</summary>
                    <small lang="en">{row.reason}</small>
                  </details>
                ) : row.action === 'analyst_edit' ? (
                  <small>{analystSummary(row.reason, ru)}</small>
                ) : (
                  row.reason && <small>{previewExplanation(row.reason, t)}</small>
                )}
              </span>
              {!!(row.operation_id || row.version || row.case_id) && (
                <details>
                  <summary>{t('References', 'Идентификаторы')}</summary>
                  <dl className="svc-values">
                    <div>
                      <dt>{t('Action', 'Действие')}</dt>
                      <dd>
                        <code>{row.action}</code>
                      </dd>
                    </div>
                    {row.case_id && (
                      <div>
                        <dt>{t('Case', 'Дело')}</dt>
                        <dd>
                          <code>{row.case_id}</code>
                        </dd>
                      </div>
                    )}
                    {row.operation_id && (
                      <div>
                        <dt>{t('Operation', 'Операция')}</dt>
                        <dd>
                          <code>{row.operation_id}</code>
                        </dd>
                      </div>
                    )}
                    {row.version && (
                      <div>
                        <dt>{t('Version', 'Версия')}</dt>
                        <dd>
                          <code>{row.version}</code>
                        </dd>
                      </div>
                    )}
                  </dl>
                </details>
              )}
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}
