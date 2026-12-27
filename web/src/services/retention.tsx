import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useRussian } from '../language'
import { post, useAction } from './client'
import { stamp, translate } from './model'
import {
  canEnable,
  canSetRetention,
  mayApply,
  periodLabel,
  periods,
  retentionRequest,
  scopedUsage,
  selectedPeriod,
  storageSize,
  validPreview,
  type Hours,
  type RetentionPreview,
  type StorageScope,
  type Usage,
} from './storage'

type Props = {
  data: Usage
  scope: StorageScope
  path: string
  revoke: () => void
  reload: (confirmed?: Hours) => void
}

function Consequences({ plan, data }: { plan: RetentionPreview; data: Usage }) {
  const ru = useRussian()
  const t = translate(ru)
  const number = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US').format
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => {
    title.current?.focus({ preventScroll: true })
    title.current?.scrollIntoView({ block: 'start' })
  }, [])
  return (
    <>
      <h3 ref={title} tabIndex={-1}>
        {t('2. Review consequences', '2. Проверьте последствия')}
      </h3>
      <p>
        {t('Workspace', 'Рабочее пространство')} · <code>{plan.workspace}</code> {t('Service', 'Сервис')}{' '}
        · <strong>{plan.service}</strong>
      </p>
      {plan.hours === 0 ? (
        <p>
          {t(
            'Turn off future automatic expiry for this service. This cannot restore previously expired records.',
            'Отключение остановит дальнейшее автоудаление в этом сервисе. Уже удалённые записи не восстановятся.',
          )}
        </p>
      ) : (
        <>
          <p>
            {t('Keep records for', 'Срок хранения')} <strong>{periodLabel(plan.hours, ru)}</strong> ·{' '}
            {t('Received before', 'Поступили до')}{' '}
            <time dateTime={plan.cutoff}>{plan.cutoff.replace('T', ' ').replace(/Z$/, ' UTC')}</time>
          </p>
          <dl className="svc-facts">
            <div>
              <dt>{t('Eligible now', 'Подходят сейчас')}</dt>
              <dd>{number(plan.eligible)}</dd>
            </div>
            <div>
              <dt>{t('Normalized size', 'Объём записей')}</dt>
              <dd>{storageSize(plan.eligible_bytes, ru)}</dd>
            </div>
            <div>
              <dt>{t('Protected records', 'Защищено')}</dt>
              <dd>{number(plan.protected)}</dd>
            </div>
            <div>
              <dt>{t('Batch limit', 'Лимит партии')}</dt>
              <dd>{number(plan.batch_limit)}</dd>
            </div>
          </dl>
          <p className="svc-warn">
            {plan.eligible > 0 ? (
              <>
                {t(
                  'Deletion starts on confirmation. First batch',
                  'Удаление начнётся при подтверждении. В первой партии',
                )}{' '}
                · {t('up to', 'до')}{' '}
                <strong>
                  {number(
                    Math.min(plan.eligible, plan.batch_limit, data.max_expired - data.workspace_expired),
                  )}
                </strong>
                .{' '}
              </>
            ) : (
              t('No records are eligible right now. ', 'Сейчас подходящих записей нет. ')
            )}
            {plan.eligible > data.max_expired - data.workspace_expired &&
              t(
                'The workspace may run out of expiry receipts before that backlog clears. ',
                'Предел квитанций может остановить удаление раньше, чем будут обработаны все подходящие записи. ',
              )}
            {t(
              'Automatic deletion continues in the background as records age. Check your backup before confirming. Original input files stay in place.',
              'По мере истечения срока хранения автоудаление продолжится в фоне. Перед подтверждением проверьте резервную копию. Исходные файлы сохраняются.',
            )}
          </p>
        </>
      )}
      <small>
        {t('Preview expires', 'Подтвердить до')} ·{' '}
        <time dateTime={plan.expires_at}>{stamp(plan.expires_at)}</time>
      </small>
    </>
  )
}

export function RetentionEditor({ data, scope, path, revoke, reload }: Props) {
  const ru = useRussian()
  const t = translate(ru)
  const [hours, change] = useState<Hours>(data.hours)
  const [preview, setPreview] = useState<RetentionPreview>()
  const [consent, agree] = useState(false)
  const [expired, expire] = useState(false)
  const [applying, commit] = useState(false)
  const period = useRef<HTMLSelectElement>(null)
  const issue = useRef<HTMLParagraphElement>(null)
  // The confirmation request is never replayed. A fresh GET is required after
  // an uncertain response, and each following change requires a new preview.
  const action = useAction(revoke, () => {})
  const blocked = action.busy || !!action.error
  const enabled = canSetRetention(data, scope)

  useLayoutEffect(() => {
    if ((!action.error && !expired) || document.activeElement !== document.body) return
    issue.current?.focus({ preventScroll: true })
    issue.current?.scrollIntoView({ block: 'nearest' })
  }, [action.error, expired])

  useEffect(() => {
    if (!preview) return
    const until = Date.parse(preview.expires_at)
    function check() {
      if (Date.now() >= until) {
        agree(false)
        expire(true)
      }
    }
    check()
    const timer = window.setTimeout(check, Math.max(0, until - Date.now() + 1))
    document.addEventListener('visibilitychange', check)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', check)
    }
  }, [preview])
  function select(value: Hours) {
    setPreview(undefined)
    agree(false)
    expire(false)
    change(value)
  }
  function cancel() {
    if (action.busy) return
    select(data.hours)
    period.current?.focus()
  }
  function compare() {
    if (!enabled || blocked || !mayApply(data, hours)) return
    select(hours)
    commit(false)
    void action.run(async (signal) => {
      const result = await post<RetentionPreview>(path + '/preview', { hours }, signal)
      if (!validPreview(result, data, hours))
        throw new Error('Retention preview does not match the selected policy')
      return result
    }, setPreview)
  }
  function apply() {
    if (!enabled || blocked || expired) return
    const body = retentionRequest(scope, data, preview, hours, consent)
    if (!body) {
      if (preview && Date.parse(preview.expires_at) <= Date.now()) {
        agree(false)
        expire(true)
      }
      return
    }
    const requested = body.hours
    select(hours)
    commit(true)
    void action.run(
      async (signal) => {
        const result = await post<Usage>(path + '/apply', body, signal)
        if (!scopedUsage(result, scope) || result.hours !== requested)
          throw new Error('Storage policy receipt does not match the selection')
        return result
      },
      (result) => reload(result.hours),
    )
  }
  if (!enabled) return null
  return (
    <div className="svc-stack svc-source">
      <h3>{t('1. Choose a retention period', '1. Выберите срок хранения')}</h3>
      <p>
        {t(
          'The period starts when Blue SOC receives a record. Automatic deletion is off by default. A preview leaves the current policy in place.',
          'Срок отсчитывается с момента поступления записи в Blue SOC. По умолчанию автоудаление выключено. Предпросмотр не меняет текущую настройку.',
        )}
      </p>
      <div className="svc-actions">
        <label>
          {t('Retention period', 'Срок хранения')}
          <select
            ref={period}
            value={hours}
            disabled={blocked || (!canEnable(data) && !data.hours)}
            onChange={(e) => {
              const next = selectedPeriod(e.target.value)
              if (next !== undefined) select(next)
            }}
          >
            {periods.map((value) => (
              <option
                key={value}
                value={value}
                disabled={value !== data.hours && !mayApply(data, value)}
              >
                {periodLabel(value, ru)}
              </option>
            ))}
          </select>
        </label>
        <button type="button" disabled={blocked || !mayApply(data, hours)} onClick={compare}>
          {t('Preview retention', 'Проверить последствия')}
        </button>
      </div>
      {!canEnable(data) && (
        <p className="svc-warn">
          {data.hours === 0
            ? t(
                'Automatic deletion is unavailable until the issue above is resolved.',
                'Автоудаление недоступно до устранения проблемы выше.',
              )
            : t(
                'Only turning off automatic deletion is available now.',
                'Сейчас можно только выключить автоудаление.',
              )}
        </p>
      )}
      {action.busy && (
        <p role="status">
          {applying
            ? t('Applying the reviewed policy…', 'Применяем проверенную настройку…')
            : t('Checking eligible records…', 'Проверяем подходящие записи…')}
        </p>
      )}
      {action.error && (
        <p role="alert" tabIndex={-1} ref={issue}>
          {action.status === 409
            ? t(
                'The policy or preview changed. Read the active policy and preview again.',
                'Настройка или выборка изменились. Сверьте действующую настройку и повторите предпросмотр.',
              )
            : applying
              ? t(
                  'The result is uncertain. Check the active policy before making another change.',
                  'Результат не подтверждён. Перед новой попыткой сверьте действующую настройку.',
                )
              : t(
                  'No verified preview is available. Review storage and try again.',
                  'Не удалось проверить выборку. Проверьте хранилище и повторите предпросмотр.',
                )}{' '}
          <button type="button" onClick={() => reload()}>
            {t('Read active policy', 'Сверить настройку')}
          </button>
        </p>
      )}
      {preview && (
        <div
          className="svc-stack svc-notice"
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault()
              event.stopPropagation()
              cancel()
            }
          }}
        >
          <Consequences plan={preview} data={data} />
          {expired ? (
            <p role="alert" tabIndex={-1} ref={issue}>
              {t(
                'Preview expired. Request a new preview.',
                'Срок подтверждения истёк. Повторите предпросмотр.',
              )}
            </p>
          ) : !mayApply(data, hours) ? (
            <p role="alert">
              {t(
                'Automatic deletion cannot be enabled while storage is limited. You can still turn off an existing policy.',
                'Ограничения хранилища не позволяют включить автоудаление. Действующую настройку можно выключить.',
              )}
            </p>
          ) : (
            <>
              <label className="svc-check">
                <input
                  type="checkbox"
                  checked={consent}
                  disabled={blocked}
                  onChange={(event) => agree(event.target.checked)}
                />
                <span>
                  {hours === 0
                    ? t(
                        'I confirm turning off automatic deletion for',
                        'Подтверждаю отключение автоудаления для',
                      )
                    : t(
                        'I approve ongoing automatic deletion for',
                        'Подтверждаю регулярное автоудаление для сервиса',
                      )}{' '}
                  <code>{scope.service}</code>.{' '}
                  {hours !== 0 &&
                    t('I understand this cannot be undone.', 'Я понимаю, что удаление необратимо.')}
                </span>
              </label>
              <button
                type="button"
                className={hours ? 'svc-retention-confirm' : 'primary'}
                disabled={!consent || blocked}
                onClick={apply}
              >
                {hours === 0
                  ? t('Turn off automatic deletion', 'Выключить автоудаление')
                  : data.hours === 0
                    ? t('Enable automatic deletion', 'Включить автоудаление')
                    : t('Apply new retention period', 'Изменить срок хранения')}
              </button>
            </>
          )}
          <button type="button" className="ghost" disabled={action.busy} onClick={cancel}>
            {t('Cancel', 'Отмена')}
          </button>
        </div>
      )}
    </div>
  )
}
