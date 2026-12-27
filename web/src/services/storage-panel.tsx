import { useLayoutEffect, useRef, useState } from 'react'
import { useRussian } from '../language'
import { useRead } from './client'
import { servicePath, stamp, translate, type Text } from './model'
import { RetentionEditor } from './retention'
import {
  canSetRetention,
  periodLabel,
  scopedUsage,
  storageSize,
  type Hours,
  type StorageScope,
  type Usage,
} from './storage'

type Props = {
  scope: StorageScope
  revoke: () => void
  retry: () => void
  refresh: number
}

function pauseReason(data: Usage, t: Text) {
  const state =
    data.hours === 0
      ? t('Automatic deletion is off. ', 'Автоудаление выключено. ')
      : t('Further automatic deletion is paused. ', 'Автоудаление приостановлено. ')
  switch (data.paused) {
    case 'receipts_full':
      return (
        state +
        t(
          'The workspace reached its limit for expiry receipts. Review the workspace with the operator.',
          'Достигнут предел квитанций об удалении в рабочем пространстве. Обратитесь к администратору.',
        )
      )
    case 'disk':
      return state + t('Check the server disk reserve.', 'Проверьте резерв диска сервера.')
    case 'storage':
      return (
        state +
        t(
          'Check database access and storage health.',
          'Проверьте доступ к базе данных и состояние хранилища.',
        )
      )
    case 'profile':
      if (data.profile === 'lite')
        return t(
          'The previous policy approval is no longer valid. Turn off automatic deletion first. To resume, review and approve a new period with current permissions.',
          'Предыдущее подтверждение утратило силу. Сначала выключите автоудаление. Чтобы возобновить его, проверьте и подтвердите срок заново с текущими правами.',
        )
      return t(
        'Team does not run automatic service retention. Team history cleanup applies to decision revisions only.',
        'В Team нет автоматического удаления записей сервиса. Очистка истории Team относится только к версиям решений.',
      )
    default:
      return ''
  }
}

function StorageSummary({ data }: { data: Usage }) {
  const ru = useRussian()
  const t = translate(ru)
  const number = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US').format
  const pause = pauseReason(data, t)
  const disk = {
    ok: t('Reserve met', 'Резерв соблюдён'),
    reserve: t('Below reserve', 'Ниже резерва'),
    unavailable: t('Check unavailable', 'Проверка недоступна'),
  }[data.disk]
  return (
    <>
      <div className="svc-spread">
        <h3>
          {t('Service', 'Сервис')} · <code>{data.service}</code>
        </h3>
        <strong>
          {t('Automatic deletion', 'Автоудаление')} ·{' '}
          {data.profile === 'team'
            ? t('Unavailable in Team', 'Недоступно в Team')
            : periodLabel(data.hours, ru)}
        </strong>
      </div>
      {pause && <p className={data.profile === 'team' ? undefined : 'svc-warn'}>{pause}</p>}
      <dl className="svc-facts">
        <div>
          <dt>{t('Retained records', 'Сохранено записей')}</dt>
          <dd>{number(data.records)}</dd>
        </div>
        <div>
          <dt>{t('Normalized size', 'Объём записей')}</dt>
          <dd>{storageSize(data.bytes, ru)}</dd>
        </div>
        <div>
          <dt>{t('Protected records', 'Защищено')}</dt>
          <dd>{number(data.protected)}</dd>
        </div>
        <div>
          <dt>{t('Eligible now', 'Подходят сейчас')}</dt>
          <dd>{number(data.eligible)}</dd>
        </div>
        <div>
          <dt>{t('Expired to date', 'Удалено за всё время')}</dt>
          <dd>{number(data.expired)}</dd>
        </div>
      </dl>
      <small>
        {t('Oldest retained receipt', 'Первая из сохранённых записей')} · {stamp(data.oldest_at)}
        <br />
        {t('Last retention check', 'Последняя проверка срока')} · {stamp(data.last_sweep_at)}
      </small>
      <p>
        {t(
          'Protected records include case evidence, supporting history, tests, exercises and the last record from each source. Sizes measure normalized records only. Actual disk usage differs.',
          'Защищены доказательства дел, связанные записи истории, тесты, учебные примеры и последняя запись каждого источника. Объём рассчитан по нормализованным записям. Размер на диске отличается.',
        )}
      </p>
      <h3>
        {t('Shared workspace limits', 'Общие лимиты рабочего пространства')} ·{' '}
        <code>{data.workspace}</code>
      </h3>
      <dl className="svc-facts">
        <div>
          <dt>{t('Records', 'Записи')}</dt>
          <dd data-tone={data.workspace_records >= data.max_records ? 'warn' : ''}>
            {number(data.workspace_records)} / {number(data.max_records)}
          </dd>
        </div>
        <div>
          <dt>{t('Volume', 'Объём')}</dt>
          <dd data-tone={data.workspace_bytes >= data.max_bytes ? 'warn' : ''}>
            {storageSize(data.workspace_bytes, ru)} / {storageSize(data.max_bytes, ru)}
          </dd>
        </div>
        <div>
          <dt>{t('Expiry receipts', 'Квитанции об удалении')}</dt>
          <dd data-tone={data.workspace_expired >= data.max_expired ? 'warn' : ''}>
            {number(data.workspace_expired)} / {number(data.max_expired)}
          </dd>
        </div>
        <div>
          <dt>{t('Server disk', 'Диск сервера')}</dt>
          <dd data-tone={data.disk === 'ok' ? '' : 'warn'}>{disk}</dd>
        </div>
      </dl>
      <small>
        {t(
          'Blue SOC keeps fingerprints for expired records. Automatic deletion pauses at the workspace receipt limit.',
          'После удаления Blue SOC хранит отпечатки записей. При достижении предела квитанций в рабочем пространстве автоудаление приостанавливается.',
        )}
      </small>
    </>
  )
}

export function StoragePanel({ scope, revoke, retry, refresh }: Props) {
  const ru = useRussian()
  const t = translate(ru)
  const [open, toggle] = useState(false)
  const [generation, bump] = useState(0)
  const reading = useRef<HTMLDivElement>(null)
  const restore = useRef(false)
  const [confirmed, record] = useState<Hours>()
  const path = servicePath(scope.service) + '/storage'
  const result = useRead<Usage>(
    open ? path : '',
    revoke,
    refresh,
    0,
    JSON.stringify([scope.workspace, path, scope.profile, scope.role, refresh, generation]),
  )
  const data = result?.data
  useLayoutEffect(() => {
    if (!result || !restore.current) return
    restore.current = false
    // After confirmation the old button disappears. Put the verified
    // policy in view unless the operator has already moved elsewhere.
    if (document.activeElement !== document.body) return
    const target = reading.current?.querySelector<HTMLElement>('[role="alert"],[role="status"],h3')
    if (!target) return
    target.tabIndex = -1
    target.focus({ preventScroll: true })
    target.scrollIntoView({ block: 'start' })
  }, [result])
  function reload(applied?: Hours) {
    restore.current = open
    record(applied)
    bump((v) => v + 1)
    if (applied !== undefined) retry()
  }
  return (
    <details
      className="svc-storage"
      onToggle={(e) => {
        if (e.currentTarget !== e.target) return
        toggle(e.currentTarget.open)
        if (e.currentTarget.open) reload()
      }}
    >
      <summary>{t('Storage and retention', 'Хранилище и сроки хранения')}</summary>
      {open && (
        <div className="svc-stack" ref={reading}>
          {!result ? (
            <p role="status">{t('Reading service storage…', 'Проверяем хранилище сервиса…')}</p>
          ) : result.failed || !scopedUsage(data, scope) ? (
            <p role="alert">
              {t(
                'Storage information is unavailable. Check the active policy before making a change.',
                'Сведения о хранилище недоступны. Перед изменением проверьте текущую настройку.',
              )}{' '}
              <button type="button" onClick={() => reload()}>
                {t('Read active policy', 'Сверить настройку')}
              </button>
            </p>
          ) : (
            <>
              {confirmed !== undefined &&
                (confirmed === data.hours ? (
                  <p role="status" data-tone="ok">
                    {t('Retention setting verified', 'Срок хранения подтверждён')} ·{' '}
                    {periodLabel(confirmed, ru)}
                  </p>
                ) : (
                  <p role="alert">
                    {t(
                      'The active policy differs from the saved setting. Review it before making another change.',
                      'Текущая настройка отличается от сохранённой. Перед новым изменением проверьте её.',
                    )}
                  </p>
                ))}
              <StorageSummary data={data} />
              <button type="button" className="ghost" onClick={() => reload()}>
                {t('Refresh storage', 'Обновить сведения о хранилище')}
              </button>
              {canSetRetention(data, scope) ? (
                <RetentionEditor key={data.hours} {...{ scope, data, path, revoke, reload }} />
              ) : (
                data.profile === 'lite' && (
                  <p>
                    {t(
                      'A local operator or Lite administrator can manage this policy.',
                      'Менять срок хранения может локальный оператор или администратор Lite.',
                    )}
                  </p>
                )
              )}
            </>
          )}
        </div>
      )}
    </details>
  )
}
