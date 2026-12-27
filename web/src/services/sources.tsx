import { VPSDiagnosis } from './connection-guide'
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, CheckCircle2, CirclePause, FileUp, Play, Server, ShieldX } from 'lucide-react'
import { useRussian } from '../language'
import { PrepareExport } from './prepare-export'
import { failure, post, useAction, type Receipt } from './client'
import { CheckScope, LiveCheck } from './availability-panel'
import { lastSuccessfulCheck } from './daily'
import {
  canSample,
  fileSnapshot,
  formatName,
  httpFormat,
  servicePath,
  sourcePath,
  stamp,
  statusName,
  trainingSource,
  translate,
} from './model'
import { checkFile, fileLimit } from './import'
import { exportFormat } from './exports'
import { summarizeImport, type ImportReceipt } from './import-period'
import { preserveSource, storageProblem } from './storage-problems'
import { FormatExample } from './format-example'
import type { Catalog, Filters, Service, Source } from './types'

export type Controls = {
  catalog: Catalog
  service: Service
  refresh: () => void
  revoke: () => void
  logs: (filters: Filters, focusResult?: boolean) => void
}

export type SourceListProps = Controls & { workspace: string; to: string; received?: Receipt }
type SourceProps = SourceListProps & {
  source: Source
  followRevoke?: (id: string, button: HTMLButtonElement | null) => () => void
}

function ImportRecords({ service, source, revoke, refresh, logs }: SourceProps) {
  const t = translate(useRussian())
  const action = useAction(revoke, refresh)
  const serial = useRef(0)
  const [check, setCheck] = useState<ReturnType<typeof checkFile>>()
  const [receipt, setReceipt] = useState<ReturnType<typeof summarizeImport>>()
  const period = receipt?.period
  const [consent, agree] = useState(false)
  const picker = useRef<HTMLInputElement>(null)
  const jump = useRef<HTMLButtonElement>(null)
  const summary = useRef<HTMLParagraphElement>(null)
  const focusReceipt = useRef(false)
  useLayoutEffect(() => {
    if (!receipt || !focusReceipt.current) return
    focusReceipt.current = false
    // The submit button is disabled and removed. Keep any focus moved during the request.
    if (document.activeElement !== document.body) return
    const target = jump.current ?? summary.current
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'nearest' })
  }, [receipt])
  async function select(file?: File) {
    focusReceipt.current = false
    const k = ++serial.current
    setCheck(undefined)
    setReceipt(undefined)
    agree(false)
    action.clear()
    if (!file) return
    if (file.size > fileLimit)
      return setCheck({
        error: t('Select a file of 1 MiB or less.', 'Выберите файл размером до 1 МиБ.'),
      })
    try {
      const bytes = await file.arrayBuffer()
      if (k === serial.current)
        setCheck(
          checkFile(new TextDecoder('utf-8', { fatal: true }).decode(bytes), source, service.routes, t),
        )
    } catch {
      if (k === serial.current)
        setCheck({
          error: t(
            'Cannot read this file as UTF-8 JSONL.',
            'Не удалось прочитать JSONL в кодировке UTF-8.',
          ),
        })
    }
  }
  return (
    <div className="svc-stack">
      <p>
        {source.format === 'cloudflare'
          ? t(
              'Select the reviewed output of prepare-export for this service. Use 1–500 UTF-8 JSONL records up to 1 MiB in total. Keep the original Logpush file on the source machine.',
              'Выберите проверенный результат prepare-export для этого сервиса. Допустимо 1–500 строк JSONL в UTF-8 общим размером до 1 МиБ. Исходный файл Logpush оставьте на исходном компьютере.',
            )
          : t(
              'Choose a reviewed UTF-8 file with 1–500 records, up to 1 MiB. Only the selected format and service routes are accepted.',
              'Выберите проверенный файл UTF-8 до 1 МиБ с 1–500 записями. Допустимы только указанный формат и маршруты сервиса.',
            )}
      </p>
      {exportFormat(source.format) && <PrepareExport format={source.format} />}
      <label>
        {t('Sanitized JSONL', 'Очищенный JSONL')}
        <input
          type="file"
          ref={picker}
          accept=".jsonl,.ndjson"
          disabled={action.busy}
          onChange={(e) => void select(e.target.files?.[0])}
        />
      </label>
      {check?.error && <p role="alert">{check.error}</p>}
      {check?.data && (
        <>
          <p role="status">
            {t('Local checks passed', 'Локальная проверка пройдена')} · {check.count}{' '}
            {t('rows', 'строк')}
          </p>
          <label className="svc-check">
            <input
              type="checkbox"
              checked={consent}
              disabled={action.busy}
              onChange={(e) => agree(e.target.checked)}
            />
            {t(
              'I have permission and removed secrets and personal data from every record.',
              'У меня есть разрешение. Я удалил секреты и личные данные из каждой записи.',
            )}
          </label>
          <button
            type="button"
            className="primary"
            disabled={!consent || action.busy}
            onClick={(event) => {
              const data = check.data
              if (!data) return
              focusReceipt.current = event.detail === 0 && document.activeElement === event.currentTarget
              agree(false)
              void action.run(
                (signal) =>
                  post<ImportReceipt>(sourcePath(service.id, source.id) + '/import', { data }, signal),
                (result) => {
                  setReceipt(summarizeImport(source, data, result, service.routes))
                  setCheck(undefined)
                  if (picker.current) picker.current.value = ''
                },
              )
            }}
          >
            <FileUp size={16} />
            {action.busy
              ? t('Importing…', 'Импорт…')
              : t('Import reviewed records', 'Импортировать проверенные записи')}
          </button>
        </>
      )}
      {receipt && (
        <p
          ref={summary}
          tabIndex={-1}
          role="status"
          className={receipt.invalid || receipt.conflicts ? 'svc-warn' : ''}
        >
          {t('Accepted', 'Принято')} {receipt.accepted} · {t('duplicates', 'повторы')}{' '}
          {receipt.duplicates} · {t('invalid', 'ошибки')} {receipt.invalid} ·{' '}
          {t('conflicts', 'конфликты')} {receipt.conflicts}
        </p>
      )}
      {period && (
        <div className="svc-stack">
          <button
            type="button"
            ref={jump}
            onClick={(event) =>
              logs(period, event.detail === 0 && document.activeElement === event.currentTarget)
            }
          >
            {t('Open file interval', 'Открыть период файла')}
          </button>
          <small>
            <code>{period.from}</code>
            {period.to !== period.from && (
              <>
                {' '}
                – <code>{period.to}</code>
              </>
            )}
          </small>
          <small>
            {t(
              'The window covers accepted and duplicate records. Other records from this source can appear in the same interval. Expired records may be absent.',
              'Границы рассчитаны по принятым записям и повторам. В этом периоде могут быть другие записи того же источника. События с истёкшим сроком хранения могут отсутствовать.',
            )}
          </small>
        </div>
      )}
      {receipt && !period && receipt.accepted + receipt.duplicates > 0 && (
        <p className="svc-warn">
          {t(
            'The receipt could not establish the time range of accepted records. Choose an interval in Log Explorer.',
            'По квитанции нельзя точно определить период принятых записей. Выберите его в журнале событий.',
          )}
        </p>
      )}
      {action.error && (
        <p role="alert">
          {failure(t)} {preserveSource('import', t)}
        </p>
      )}
    </div>
  )
}

function Diagnosis({ source, fleet }: { source: Source; fleet: boolean }) {
  const t = translate(useRussian())
  if (source.status === 'revoked')
    return (
      <p>
        {t(
          'Further delivery is blocked. Retained evidence remains in this workspace.',
          'Приём остановлен. Сохранённые данные остаются в рабочем пространстве.',
        )}
      </p>
    )
  if (source.status === 'paused')
    return (
      <p>
        {t(
          'Resume the reader to check for new records.',
          'Возобновите чтение, чтобы проверить новые записи.',
        )}
      </p>
    )
  const storage = storageProblem(source, t)
  if (storage)
    return (
      <div>
        <p className="svc-warn">
          {storage} · <code>{source.reason}</code>
        </p>
        <p>{preserveSource(source.mode, t)}</p>
      </div>
    )
  if (source.format === 'availability') return null
  const diagnostics: Record<string, string> = {
    fleet_unavailable: t(
      'Check the Fleet receiver configured for this connection.',
      'Проверьте приёмник Fleet, настроенный для этого подключения.',
    ),
    fleet_access_denied: t(
      'Ask the Team operator to verify access to the service and Fleet workspaces.',
      'Попросите оператора Team проверить права на рабочие пространства сервиса и Fleet.',
    ),
    fleet_device_inactive: t(
      'Check the device enrollment, expiry and assigned Linux profile in Fleet.',
      'Проверьте регистрацию устройства, срок действия и профиль Linux в Fleet.',
    ),
    fleet_source_changed: t(
      'The device binding changed. Verify it with the operator and register a new source ID.',
      'Привязка к устройству изменилась. Сверьте её с оператором и зарегистрируйте новый ID источника.',
    ),
    fleet_source_degraded: t(
      'The device reports a gap. Check access to the approved log or process in Fleet.',
      'Устройство сообщает о пропуске. В Fleet проверьте доступ к разрешённому журналу или процессу.',
    ),
    heartbeat_overdue: t(
      'No recent heartbeat. Check the last receipt and the connection to the source.',
      'Нет свежего сигнала о состоянии. Проверьте время последнего приёма и подключение источника.',
    ),
    source_lag: t(
      'Check the delivery queue and the source clock. Recorded events arrived late.',
      'Записи пришли с опозданием. Проверьте очередь доставки и часы источника.',
    ),
  }
  if (Object.hasOwn(diagnostics, source.reason))
    return (
      <p className="svc-warn">
        {diagnostics[source.reason]} · <code>{source.reason}</code>
      </p>
    )
  if (source.reason === 'file_changed' && !fleet)
    return (
      <p className="svc-warn">
        {t(
          'The configured file changed. Verify the rotation and its contents before reading from the start.',
          'Настроенный файл изменился. Проверьте ротацию и содержимое перед чтением с начала.',
        )}
      </p>
    )
  if (source.status === 'offline' || source.status === 'error')
    return (
      <p className="svc-warn">
        {t(
          'Check the configured reader, file access and service logs on the authorized node.',
          'Проверьте настройки чтения, права на файл и журнал службы на разрешённом узле.',
        )}
        {source.reason && !source.file_label && (
          <>
            {' '}
            · <code>{source.reason}</code>
          </>
        )}
      </p>
    )
  if (source.status === 'delayed')
    return (
      <p className="svc-warn">
        {t(
          'Check the reader queue and the source clock. Older records may still arrive.',
          'Проверьте очередь и часы источника. Могут поступить запоздавшие записи.',
        )}
      </p>
    )
  if (source.conflicts)
    return (
      <p className="svc-warn">
        {t(
          'Some IDs were reused with different records. Blue SOC retained the first record for each ID.',
          'Для одного ID получены разные записи. Сохранена первая запись каждого ID.',
        )}
      </p>
    )
  if (source.invalid)
    return (
      <p className="svc-warn">
        {t(
          'Some records were rejected. Check timestamps, route templates and field types.',
          'Часть записей отклонена. Проверьте время, шаблоны маршрутов и типы полей.',
        )}
      </p>
    )
  if (fleet && !source.accepted)
    return (
      <p>
        {t(
          'Waiting for the next approved Fleet event. Device history before registration is excluded.',
          'Ожидаем следующее разрешённое событие Fleet. История устройства до регистрации не переносится.',
        )}
      </p>
    )
  if (source.mode === 'live' && !source.accepted)
    return (
      <p>
        {t(
          'Use the service normally and check for a new JSONL line in the configured log. A reader check alone does not confirm event delivery.',
          'Выполните обычную операцию в сервисе и проверьте, появилась ли строка JSONL в настроенном журнале. Для подтверждения нужна принятая запись.',
        )}
      </p>
    )
  return null
}

export function SourceRow(props: SourceProps) {
  const { catalog, service, source, revoke, refresh, logs } = props
  const t = translate(useRussian())
  const [confirm, ask] = useState(false)
  const [restart, verify] = useState(false)
  const [resumeCheck, askResume] = useState(false)
  const resumeButton = useRef<HTMLButtonElement>(null)
  const confirmButton = useRef<HTMLButtonElement>(null)
  const revokeButton = useRef<HTMLButtonElement>(null)
  const decline = useRef<HTMLButtonElement>(null)
  const returnFocus = useRef(false)
  const warningID = useId()
  const cancelRevoke = () => {
    returnFocus.current = true
    ask(false)
  }
  useLayoutEffect(() => {
    if (confirm) decline.current?.focus()
    else if (returnFocus.current) {
      returnFocus.current = false
      revokeButton.current?.focus()
    }
  }, [confirm])
  const scopeID = useId()
  const cancelResume = () => {
    askResume(false)
    resumeButton.current?.focus()
  }
  const action = useAction(revoke, refresh)
  const paused = source.status === 'paused'
  const revoked = source.status === 'revoked'
  const live = source.mode === 'live'
  const checking = source.format === 'availability'
  const exercise = trainingSource(source.id)
  const connector =
    live &&
    catalog.connectors?.find(
      (c) =>
        c.service === service.id &&
        c.source === source.id &&
        c.environment === service.environment &&
        c.resource === source.resource &&
        c.format === source.format,
    )
  const lab = connector && connector.lab
  const file = fileSnapshot(source, t)
  const reviewFile = file?.observed && !file.historical && source.file_integrity !== 'match'
  const fleet = !!file || !!(connector && connector.via === 'fleet')
  const canResume = !!(connector && connector.via === 'local-check')
  useEffect(() => {
    if (!paused || !checking || !canResume || !catalog.capabilities.manage) askResume(false)
  }, [paused, checking, canResume, catalog.capabilities.manage])
  const method = (name: 'pause' | 'resume' | 'revoke' | 'restart-file') =>
    void action.run(
      async (signal) => {
        const cancelMove =
          name === 'revoke' ? props.followRevoke?.(source.id, confirmButton.current) : undefined
        try {
          const result = await post<Source>(sourcePath(service.id, source.id) + '/' + name, {}, signal)
          if (name === 'revoke' && (result?.id !== source.id || result.status !== 'revoked'))
            throw new Error('Unconfirmed revocation')
        } catch (error) {
          cancelMove?.()
          throw error
        }
      },
      () => {
        ask(false)
        verify(false)
      },
    )
  return (
    <article className="svc-source svc-stack" aria-label={source.id}>
      <header className="svc-spread">
        <div>
          <h3>
            {formatName(source.format, t)} · <code>{source.id}</code>
          </h3>
          <p>
            {checking
              ? t('Local monitor', 'Локальная проверка')
              : fleet
                ? t('Fleet reader', 'Источник Fleet')
                : lab
                  ? t('Live lab reader', 'Чтение на стенде')
                  : live
                    ? t('Live reader', 'Поток')
                    : exercise
                      ? t('Synthetic exercise', 'Учебный пример')
                      : t('File import', 'Импорт файла')}{' '}
            · {source.resource} {source.version && <>· {source.version}</>}
          </p>
        </div>
        <strong
          className="svc-status"
          data-status={source.status}
          role={revoked ? 'status' : undefined}
          tabIndex={revoked ? -1 : undefined}
          aria-label={
            revoked ? source.id + ' · ' + statusName(source.status, t, source.format) : undefined
          }
        >
          {statusName(source.status, t, source.format)}
        </strong>
      </header>
      <dl className="svc-facts">
        <div>
          <dt>{t('Accepted', 'Принято')}</dt>
          <dd>{source.accepted}</dd>
        </div>
        <div>
          <dt>{t('Duplicates', 'Повторы')}</dt>
          <dd>{source.duplicates}</dd>
        </div>
        <div>
          <dt>{t('Invalid', 'Ошибки')}</dt>
          <dd>{source.invalid}</dd>
        </div>
        <div>
          <dt>{t('Conflicts', 'Конфликты')}</dt>
          <dd>{source.conflicts}</dd>
        </div>
        {live && (
          <>
            <div>
              <dt>{t('Last reader check', 'Проверка чтения')}</dt>
              <dd>{stamp(source.checked_at)}</dd>
            </div>
            <div>
              <dt>{t('Last successful check', 'Последняя успешная проверка')}</dt>
              <dd>{stamp(lastSuccessfulCheck(source, service.availability))}</dd>
            </div>
            {source.heartbeat_at && (
              <div>
                <dt>{t('Agent heartbeat', 'Сигнал агента')}</dt>
                <dd>{stamp(source.heartbeat_at)}</dd>
              </div>
            )}
            <div>
              <dt>{t('Delivery lag', 'Задержка приёма')}</dt>
              <dd>{source.last_at ? source.lag_ms + t(' ms', ' мс') : '—'}</dd>
            </div>
          </>
        )}
        <div>
          <dt>{t('Latest receipt', 'Последний приём')}</dt>
          <dd>{stamp(source.last_at)}</dd>
        </div>
      </dl>
      {(!checking || revoked || storageProblem(source, t)) && (
        <Diagnosis source={source} fleet={fleet} />
      )}
      {checking && !revoked && (
        <>
          <LiveCheck service={service} to={props.to} received={props.received} />
          {paused && catalog.capabilities.manage && !canResume && (
            <p className="svc-warn">
              {t(
                'The approved application is no longer bound to this monitor. Ask the operator to review the binding before resuming.',
                'Приложение больше не привязано к проверке. Перед возобновлением попросите администратора сверить привязку.',
              )}
            </p>
          )}
        </>
      )}
      {live &&
        !file &&
        !catalog.capabilities.lab &&
        catalog.capabilities.manage &&
        ['nginx', 'app', 'linux'].includes(source.format) &&
        ['waiting', 'delayed', 'offline', 'error'].includes(source.status) && <VPSDiagnosis />}
      {fleet && (
        <p>
          {t(
            'Use Fleet to review device enrollment. Pausing or revoking this source affects only the service reader.',
            'Проверьте регистрацию устройства в Fleet. Пауза и отзыв этого источника действуют только на чтение для сервиса.',
          )}
        </p>
      )}
      {file && (
        <div>
          <strong>
            {t('File label', 'Метка файла')} · <code>{file.label}</code>
          </strong>
          <p>
            {file.observed && (
              <>
                {file.historical
                  ? t('Historical file check', 'Прошлая проверка файла')
                  : t('Last file observation', 'Последняя проверка файла')}
                {' · '}
                <time dateTime={file.observed} title={file.observed}>
                  {stamp(file.observed)}
                </time>{' '}
                ·{' '}
              </>
            )}
            <strong data-tone={reviewFile ? 'warn' : undefined}>{file.result}</strong>
          </p>
          <small>
            {t(
              'A device heartbeat or a log rotation cannot confirm the file state.',
              'Сигнал связи с устройством и ротация журнала не подтверждают состояние файла.',
            )}
            {reviewFile &&
              ' ' +
                t(
                  'Check the release and file access with the service owner.',
                  'Сверьте версию и доступ к файлу с владельцем сервиса.',
                )}
          </small>
        </div>
      )}
      {checking && !revoked && !resumeCheck && (
        <details>
          <summary>{t('Check scope', 'Условия проверки')}</summary>
          <CheckScope workspace={props.workspace} service={service} source={source.id} />
        </details>
      )}
      {!checking && !revoked && !file && (
        <details>
          <summary>{t('Record format and scope', 'Формат и состав данных')}</summary>
          <p>
            {t(
              'Example only. The source keeps the original. Blue SOC stores a normalized record.',
              'Только пример. Исходник остаётся у источника. Blue SOC хранит нормализованную запись.',
            )}
          </p>
          <FormatExample format={source.format} route={service.routes[0]} />
          {httpFormat(source.format) && (
            <p>
              {source.trusted_request_id
                ? t(
                    'Request IDs from this trusted gateway must be 32 lowercase hexadecimal characters.',
                    'ID запроса от доверенного шлюза должен состоять из 32 строчных шестнадцатеричных символов.',
                  )
                : t(
                    'Request ID correlation is off for this source.',
                    'Связь по ID запроса для источника отключена.',
                  )}
            </p>
          )}
        </details>
      )}
      {!live && !checking && !exercise && !revoked && !paused && catalog.capabilities.manage && (
        <ImportRecords {...props} />
      )}
      <div className="svc-actions">
        {file && !revoked && (
          <button type="button" onClick={() => logs({ source_id: source.id, kind: 'file_check' })}>
            {t('File check results', 'Результаты проверки файла')}
            <ArrowRight size={15} />
          </button>
        )}
        {(source.accepted > 0 || revoked) && (
          <button
            type="button"
            onClick={() =>
              logs(checking ? { source_id: source.id, kind: 'availability' } : { source_id: source.id })
            }
          >
            {t('View logs', 'К записям')}
            <ArrowRight size={15} />
          </button>
        )}
        {catalog.capabilities.manage && !revoked && (
          <>
            {live && (
              <button
                ref={resumeButton}
                aria-expanded={checking && paused ? resumeCheck : undefined}
                type="button"
                disabled={action.busy || (checking && paused && !canResume)}
                onClick={() => {
                  if (checking && paused) {
                    ask(false)
                    askResume(!resumeCheck)
                  } else method(paused ? 'resume' : 'pause')
                }}
              >
                {paused ? <Play size={15} /> : <CirclePause size={15} />}
                {paused
                  ? t('Resume', 'Возобновить')
                  : checking
                    ? t('Pause checks', 'Приостановить проверки')
                    : t('Pause reader', 'Приостановить чтение')}
              </button>
            )}
            {live && !checking && !fleet && source.reason === 'file_changed' && !restart && (
              <button
                type="button"
                disabled={action.busy}
                onClick={() => {
                  verify(true)
                  ask(false)
                }}
              >
                {t('Review rotation', 'Проверить ротацию')}
              </button>
            )}
            {!confirm && (
              <button
                type="button"
                className="ghost"
                ref={revokeButton}
                disabled={action.busy}
                onClick={() => {
                  ask(true)
                  verify(false)
                  askResume(false)
                }}
              >
                <ShieldX size={15} />
                {t('Revoke source', 'Отозвать источник')}
              </button>
            )}
          </>
        )}
      </div>
      {checking && resumeCheck && paused && canResume && catalog.capabilities.manage && (
        <div
          className="svc-notice svc-stack"
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault()
              cancelResume()
            }
          }}
        >
          <div id={scopeID}>
            <CheckScope workspace={props.workspace} service={service} source={source.id} />
          </div>
          <div className="svc-actions">
            <button type="button" autoFocus disabled={action.busy} onClick={cancelResume}>
              {t('Cancel', 'Отмена')}
            </button>
            <button
              type="button"
              aria-describedby={scopeID}
              disabled={action.busy}
              onClick={() => {
                askResume(false)
                method('resume')
              }}
            >
              {t('Confirm recurring checks', 'Подтвердить регулярные проверки')}
            </button>
          </div>
        </div>
      )}
      {restart &&
        !checking &&
        !fleet &&
        source.reason === 'file_changed' &&
        !revoked &&
        catalog.capabilities.manage && (
          <div className="svc-notice">
            <p>
              {t(
                'Start at the beginning of the rotated file for',
                'Начать чтение нового файла с начала для',
              )}{' '}
              <strong>{source.id}</strong>?
            </p>
            <p>
              {t(
                'Confirm the file belongs to this service. Previously imported records will be checked for duplicates.',
                'Подтвердите, что файл относится к этому сервису. Система проверит повторы ранее принятых записей.',
              )}
            </p>
            <div className="svc-actions">
              <button type="button" disabled={action.busy} onClick={() => verify(false)}>
                {t('Cancel', 'Отмена')}
              </button>
              <button type="button" disabled={action.busy} onClick={() => method('restart-file')}>
                {t('Confirm and read from start', 'Подтвердить и читать с начала')}
              </button>
            </div>
          </div>
        )}
      {confirm && !revoked && catalog.capabilities.manage && (
        <div
          className="svc-notice svc-stack"
          onKeyDown={(event) => {
            if (event.key === 'Escape' && !action.busy) {
              event.preventDefault()
              cancelRevoke()
            }
          }}
        >
          <p>
            {t('Revoke access for', 'Отозвать доступ для')} <strong>{source.id}</strong> · {service.name}
            ?
          </p>
          <p id={warningID}>
            {t(
              'Blue SOC will stop accepting records and move the source to Revoked sources. Existing records follow the retention policy. The source ID stays reserved. Stop external exporters and Fleet devices separately.',
              'Blue SOC остановит приём и перенесёт источник в отозванные. Прежние записи доступны в пределах срока хранения. ID останется занят. Внешние программы экспорта и устройства Fleet останавливают отдельно.',
            )}
          </p>
          {checking && (
            <p>{t('Recurring local checks will stop.', 'Регулярные локальные проверки прекратятся.')}</p>
          )}
          {exercise && (
            <p className="svc-warn">
              {t(
                'Revoking this training source prevents rerunning the exercise in this lab.',
                'После отзыва учебного источника повторить сценарий в этом стенде не получится.',
              )}
            </p>
          )}
          <div className="svc-actions">
            <button
              type="button"
              ref={decline}
              aria-describedby={warningID}
              disabled={action.busy}
              onClick={cancelRevoke}
            >
              {t('Cancel', 'Отмена')}
            </button>
            <button
              type="button"
              className="svc-danger"
              disabled={action.busy}
              ref={confirmButton}
              aria-describedby={warningID}
              onClick={() => method('revoke')}
            >
              {t('Confirm revocation', 'Подтвердить отзыв')}
            </button>
          </div>
        </div>
      )}
      {action.error && <p role="alert">{failure(t)}</p>}
    </article>
  )
}

export function Sample({ catalog, service, revoke, refresh }: Controls) {
  const t = translate(useRussian())
  const action = useAction(revoke, refresh)
  const [sent, setSent] = useState(false)
  if (!canSample(catalog, service)) return null
  return (
    <div className="svc-notice">
      <div className="svc-spread">
        <div>
          <strong>{t('Private lab', 'Частный стенд')}</strong>
          <p>
            {t(
              'Send one ordinary request to the configured test service. Verify the receipt below.',
              'Отправьте один обычный запрос к подключённому тестовому сервису. Проверьте приём ниже.',
            )}
          </p>
        </div>
        <button
          type="button"
          disabled={action.busy}
          onClick={() => {
            setSent(false)
            void action.run(
              (signal) => post(servicePath(service.id) + '/sample', {}, signal),
              () => setSent(true),
            )
          }}
        >
          <Server size={15} />
          {action.busy
            ? t('Sending…', 'Отправка…')
            : t('Send test request', 'Отправить тестовый запрос')}
        </button>
      </div>
      {sent && (
        <p role="status">
          <CheckCircle2 size={14} />{' '}
          {t(
            'Test request sent. Stored records appear after the reader checks the log.',
            'Запрос отправлен. Сохранённые записи появятся после проверки журнала.',
          )}
        </p>
      )}
      {action.error && <p role="alert">{failure(t)}</p>}
    </div>
  )
}
