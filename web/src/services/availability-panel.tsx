import { Activity, ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import { checkState, type Check } from './availability'
import { useExpired, type Receipt } from './client'
import { stamp, translate, type Text } from './model'
import type { Report } from './protection'
import type { Filters, Service, ServiceInput } from './types'

type Scope = {
  workspace: string
  service: Pick<ServiceInput, 'id' | 'environment'>
  source: string
}

export function CheckScope({ workspace, service, source }: Scope) {
  const t = translate(useRussian())
  return (
    <div className="svc-check-scope svc-stack">
      <h3>
        {t('Local application check', 'Локальная проверка приложения')} · <code>{source}</code>
      </h3>
      <p>
        {t(
          'Blue SOC sends GET /healthz to the local application selected by the operator, then waits 30 seconds before the next check. Checks continue with the browser closed. Each request stops after 2 seconds. Redirects are never followed.',
          'Blue SOC отправляет GET /healthz локальному приложению, выбранному администратором. После каждой попытки до следующей проверки проходит 30 секунд. Проверки идут и при закрытом браузере. На ответ даётся 2 секунды. Переходов по перенаправлениям нет.',
        )}
      </p>
      <p>
        {t(
          'The application must return HTTP 200 or 204 with this response header.',
          'Для подтверждения приложение должно вернуть HTTP 200 или 204 и этот заголовок ответа.',
        )}
      </p>
      <code>
        X-Blue-SOC-Service: {workspace}/{service.id}/{service.environment}
      </code>
      <small>
        {t(
          'Records contain the check time, source, result, response code when available and latency. The response body and headers are not stored. Use Infrastructure to pause or revoke checks.',
          'В журнал поступают время проверки, источник, результат, доступный код ответа и задержка. Тело и заголовки ответа не сохраняются. Пауза и отзыв доступны в разделе «Инфраструктура».',
        )}
      </small>
    </div>
  )
}

function guidance(value: Check, t: Text) {
  if (value.status === 'paused')
    return t(
      'Resume the monitor to request another check.',
      'Для новой проверки возобновите наблюдение.',
    )
  if (value.status === 'revoked')
    return t(
      'Checks have stopped. A new registration requires a different approved source ID.',
      'Проверки остановлены. Для новой регистрации нужен другой разрешённый ID источника.',
    )
  switch (value.reason) {
    case 'http':
      return t(
        'Expected HTTP 200 or 204. Check the application response.',
        'Ожидался HTTP 200 или 204. Проверьте ответ приложения.',
      )
    case 'timeout':
      return t(
        'No response within 2 seconds. Check local application latency.',
        'Ответ не получен за 2 секунды. Проверьте время ответа приложения на сервере.',
      )
    case 'connection':
      return t(
        'Connection failed. Check the approved process and its local listener.',
        'Нет соединения. Проверьте разрешённый процесс и приём подключений на сервере.',
      )
    case 'identity':
      return t(
        'The service label did not match. Verify the X-Blue-SOC-Service response header.',
        'Метка приложения не подтверждена. Сверьте заголовок ответа X-Blue-SOC-Service.',
      )
    case 'stale':
      return t(
        'Check time is missing, inconsistent or over 75 seconds old. Verify the monitor and server clock.',
        'Нет согласованного времени или проверке больше 75 секунд. Сверьте состояние проверки и часы сервера.',
      )
    case 'reader':
      return t(
        'The monitor could not confirm a current record. Check the source and storage.',
        'Нет подтверждённого свежего результата. Проверьте источник и хранилище.',
      )
    case 'configuration':
      return t(
        'Ask the operator to verify the source binding for this service and environment.',
        'Попросите администратора сверить привязку источника к сервису и среде.',
      )
    default:
      return ''
  }
}

function CheckStatus({
  value,
  logs,
  snapshot,
}: {
  value: Check
  logs?: (filters: Filters) => void
  snapshot?: boolean
}) {
  const t = translate(useRussian())
  const { status, source, reading } = value
  const name = {
    up: t('Application ready', 'Приложение готово'),
    down: t('Readiness check failed', 'Проверка готовности не пройдена'),
    unknown: t('Readiness unknown', 'Готовность неизвестна'),
    waiting: value.lastOK
      ? t('Waiting for a new check', 'Ждём новую проверку')
      : t('Waiting for the first check', 'Ждём первую проверку'),
    paused: t('Checks paused', 'Проверки приостановлены'),
    revoked: t('Check revoked', 'Проверка отозвана'),
  }[status]
  const tone = status === 'up' ? 'ok' : status === 'down' || status === 'unknown' ? 'warn' : 'pending'
  const help = guidance(value, t)
  const heading = snapshot
    ? t('Local check at report time', 'Локальная проверка на момент отчёта')
    : t('Local availability', 'Локальная доступность')
  return (
    <section aria-label={heading} className="svc-fact svc-local-check">
      <Activity size={18} aria-hidden="true" />
      <div>
        <h3>
          {heading}
          {source && (
            <>
              {' '}
              · <code>{source.id}</code>
            </>
          )}
        </h3>
        <p>
          <strong data-tone={tone}>{name}</strong>
        </p>
        {reading && (
          <>
            <p>
              {t('Last check', 'Последняя проверка')} · {stamp(reading.checked_at)}
            </p>
            <small>
              {reading.http_status > 0 && <>HTTP {reading.http_status} · </>}
              {reading.latency_ms}
              {t(' ms', ' мс')}
              {reading.failures > 0 && (
                <>
                  {' '}
                  · {t('Consecutive failures', 'Неудачных подряд')} {reading.failures}
                </>
              )}
            </small>
          </>
        )}
        {status !== 'up' && (reading || value.lastOK) && (
          <p>
            {t('Last confirmed ready', 'Последняя успешная проверка')} · {stamp(value.lastOK)}
          </p>
        )}
        {help && <p>{help}</p>}
        <small>
          {t(
            'This checks the application on its own host. Public access and the host itself need separate monitoring.',
            'Проверка выполняется на самом сервере приложения. Доступ извне и работу сервера нужно проверять отдельно.',
          )}
        </small>
        {source && logs && (
          <button
            type="button"
            className="ghost"
            onClick={() => logs({ source_id: source.id, kind: 'availability' })}
          >
            {t('Check results', 'Результаты проверок')} <ArrowRight size={15} />
          </button>
        )}
      </div>
    </section>
  )
}

type Current = { service: Service; to: string; received?: Receipt; logs?: (filters: Filters) => void }

export function LiveCheck({ service, to, received, logs }: Current) {
  const value = checkState(service, to)
  const stale = useExpired(value?.expiresIn, received)
  if (!value) return null
  return (
    <CheckStatus value={stale ? { ...value, status: 'unknown', reason: 'stale' } : value} logs={logs} />
  )
}

export function ReportCheck({ report }: { report: Report }) {
  const value = checkState(report, report.generated_at)
  return value ? <CheckStatus value={value} snapshot /> : null
}
