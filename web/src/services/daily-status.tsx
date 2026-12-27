import { useState } from 'react'
import { ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import { useRead } from './client'
import { acceptedReceipt, lastSuccessfulCheck, siteRecord } from './daily'
import { servicePath, stamp, statusName, summary, trainingSource, translate } from './model'
import type { Moves } from './overview'
import type { Snapshot } from './types'

export function useReceipts({ detail, revoke, refresh }: Moves, enabled = true) {
  const path = enabled ? servicePath(detail.service.id) + '/notifications' : ''
  return useRead<Snapshot>(path, revoke, refresh, detail.capabilities.notify ? 7000 : 0)
}

type Checks = Moves & { receipts: ReturnType<typeof useReceipts> }

export function Verification(props: Moves) {
  const t = translate(useRussian())
  const [expanded, show] = useState(false)
  const receipts = useReceipts(props, expanded)
  return (
    <details className="svc-daily-verify" onToggle={(e) => show(e.currentTarget.open)}>
      <summary>
        {t('Check sources and notification delivery', 'Проверить источники и доставку уведомлений')}
      </summary>
      {expanded && <SourceChecks {...props} receipts={receipts} />}
    </details>
  )
}

function Confirmation({ detail, receipts: result, show }: Checks) {
  const t = translate(useRussian())
  const page = !result?.failed && result?.data
  return (
    <div className="svc-daily-receipts">
      <h3>{t('Channel confirmation', 'Подтверждение канала')}</h3>
      {!result ? (
        <p role="status">{t('Checking receipts…', 'Проверяем квитанции…')}</p>
      ) : !page ? (
        <p role="alert">{t('Receipts are unavailable.', 'Квитанции недоступны.')}</p>
      ) : (
        <>
          {[true, false].map((test) => {
            const row = acceptedReceipt(page.deliveries, test)
            return (
              <div key={String(test)}>
                <p>
                  {test
                    ? t('Test message', 'Тестовое сообщение')
                    : t('Incident or recovery', 'Инцидент или восстановление')}{' '}
                  ·{' '}
                  {row ? (
                    <>
                      <code>{row.receiver}</code> ·{' '}
                      <time dateTime={row.accepted_at}>{stamp(row.accepted_at)}</time>
                    </>
                  ) : (
                    t('No confirmation in recent history', 'В последних записях нет подтверждения')
                  )}
                </p>
                {row?.id && (
                  <details>
                    <summary>
                      {test
                        ? t('Test delivery ID', 'ID доставки теста')
                        : t(
                            'Incident or recovery delivery ID',
                            'ID доставки инцидента или восстановления',
                          )}
                    </summary>
                    <code>{row.id}</code>
                  </details>
                )}
              </div>
            )
          })}
          {!!(page.pending || page.failed) && (
            <p className="svc-warn">
              {t('Pending', 'В очереди')} · {page.pending} · {t('Failed', 'С ошибкой')} · {page.failed}
            </p>
          )}
        </>
      )}
      <small>
        {t(
          'Acceptance confirms the receiver got the message. It cannot confirm a person read it.',
          'Квитанция означает, что приёмник принял сообщение. Прочтение человеком она не подтверждает.',
        )}
      </small>
      <button type="button" className="ghost" onClick={() => show('notifications')}>
        {detail.capabilities.notify
          ? t('Review and test channel', 'К проверке канала')
          : t('View delivery history', 'Посмотреть историю доставки')}
        <ArrowRight size={15} />
      </button>
    </div>
  )
}

export function SourceChecks(props: Checks) {
  const t = translate(useRussian())
  const { detail, logs } = props
  const sources = (detail.service.sources || []).filter((s) => s.status !== 'revoked')
  return (
    <section className="svc-panel svc-stack svc-daily-checks">
      <div>
        <h2>{t('Independent checks', 'Раздельные проверки')}</h2>
        <p>
          {t(
            'Installation is unconfirmed here. Check the service on its host. Neither an agent heartbeat nor a successful file check proves that the site sent a request.',
            'Установка службы здесь не подтверждена. Проверьте её на сервере. Ни сигнал агента, ни успешное чтение файла не подтверждают поступление запросов сайта.',
          )}
        </p>
      </div>
      {sources.length > 0 && (
        <ul>
          {sources.map((s) => {
            const live = s.mode === 'live' && !trainingSource(s.id)
            const event = siteRecord(s, detail.events)
            const success = lastSuccessfulCheck(s, detail.service.availability)
            return (
              <li key={s.id} data-source-check={s.id}>
                <div>
                  <strong>{s.id}</strong> · {s.format}
                  <small>
                    {s.resource} · {statusName(s.status, t, s.format)}
                  </small>
                </div>
                {live ? (
                  <div>
                    <small>{t('Last successful check', 'Последняя успешная проверка')}</small>
                    <time dateTime={success}>{stamp(success)}</time>
                    {(s.format === 'linux' || s.heartbeat_at) && (
                      <small>
                        {t('Agent heartbeat', 'Сигнал агента')} · {stamp(s.heartbeat_at)}
                      </small>
                    )}
                  </div>
                ) : (
                  <small>
                    {trainingSource(s.id)
                      ? t('Training only', 'Только учебные записи')
                      : t('File import · no polling', 'Импорт файла · опроса нет')}
                  </small>
                )}
                <div>
                  <small>{t('Last record received', 'Последняя запись принята')}</small>
                  <time dateTime={s.last_at}>{stamp(s.last_at)}</time>
                  {event && (
                    <small>
                      <code>{summary(event, t)}</code> · {stamp(event.ts)}
                    </small>
                  )}
                </div>
                {s.accepted > 0 && (
                  <button
                    type="button"
                    onClick={() => (event ? logs({}, event.id) : logs({ source_id: s.id }))}
                  >
                    {event
                      ? t('Verify site request', 'Сверить запрос сайта')
                      : t('Review records', 'Сверить записи')}{' '}
                    · {s.id}
                  </button>
                )}
              </li>
            )
          })}
        </ul>
      )}
      <small>
        {t(
          'Check an ordinary request against the route, source and time you expect. A dash means there is no recorded confirmation. Imports and training records cannot verify live traffic.',
          'Сверьте обычный запрос с ожидаемым маршрутом, источником и временем. Прочерк означает отсутствие подтверждения. Импорт и учебные записи не подтверждают работу потока.',
        )}
      </small>
      <Confirmation {...props} />
    </section>
  )
}
