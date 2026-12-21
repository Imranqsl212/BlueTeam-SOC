import { useEffect, useRef, useState } from 'react'
import { AccessError, request, type Case } from '../api'
import { verifyOriginal, type EvidenceLink, type OriginalRecord, type RecordDetail } from './evidence'
import { formatTimestamp } from './model'

type Props = {
  reference: EvidenceLink
  incident?: Case
  ru: boolean
  close: () => void
  revoke: () => void
  open: (incident: Case, focus: string) => void
}

export function RecordPanel({ reference, incident, ru, close, revoke, open }: Props) {
  const [result, show] = useState<OriginalRecord | 'changed' | 'error'>()
  const [attempt, retry] = useState(0)
  const panel = useRef<HTMLElement>(null)
  const t = (en: string, rus: string) => (ru ? rus : en)
  useEffect(() => {
    panel.current?.focus()
    const controller = new AbortController()
    const { signal } = controller
    void request<RecordDetail>(
      '/events/detail?id=' + encodeURIComponent(reference.event),
      undefined,
      'GET',
      {},
      signal,
    )
      .then(async (response) => {
        if (signal.aborted) return
        const record = await verifyOriginal(reference, response)
        if (!signal.aborted) show(record || 'changed')
      })
      .catch((error) => {
        if (signal.aborted) return
        if (error instanceof AccessError) revoke()
        else show('error')
      })
    return () => controller.abort()
  }, [reference.workspace, reference.event, reference.hash, attempt])

  return (
    <section
      className="sheet ops-event-detail"
      role="region"
      aria-label={t('Live event details', 'Сведения о событии')}
      lang={ru ? 'ru' : 'en'}
      tabIndex={-1}
      ref={panel}
      onKeyDown={(e) => {
        if (e.key === 'Escape') close()
      }}
    >
      <div className="spread">
        <h2>{t('Original record', 'Исходная запись')}</h2>
        <button type="button" onClick={close}>
          {t('Close details', 'Закрыть сведения')}
        </button>
      </div>
      {!result ? (
        <p role="status">{t('Checking the record checksum…', 'Проверяем контрольную сумму записи…')}</p>
      ) : result === 'changed' ? (
        <p role="alert">
          {t(
            'The record does not match the link. Reopen it from the current event list.',
            'Запись не соответствует ссылке. Откройте её заново в текущем списке событий.',
          )}
        </p>
      ) : result === 'error' ? (
        <p role="alert">
          {t('Could not load or verify the record.', 'Не удалось загрузить или проверить запись.')}{' '}
          <button
            type="button"
            onClick={() => {
              show(undefined)
              retry((n) => n + 1)
            }}
          >
            {t('Retry', 'Повторить')}
          </button>
        </p>
      ) : (
        <>
          <p>
            {result.event.kind} · {result.event.host} · {formatTimestamp(result.event.ts, ru)}
          </p>
          <dl className="ops-details">
            <div>
              <dt>{t('Event ID', 'Идентификатор события')}</dt>
              <dd>{result.event.id}</dd>
            </div>
            <div>
              <dt>{t('Source', 'Источник')}</dt>
              <dd>
                {result.event.source} · {result.event.locator}
              </dd>
            </div>
            <div>
              <dt>{t('Received', 'Время приёма')}</dt>
              <dd>{formatTimestamp(result.event.ingested, ru)}</dd>
            </div>
          </dl>
          <p role="status">
            {t('Original SHA-256 verified', 'SHA-256 исходной записи проверен')} ·{' '}
            <code>{result.hash}</code>
          </p>
          <pre data-testid="raw-evidence" tabIndex={0}>
            {result.text}
          </pre>
          {result.hash !== result.event.hash && (
            <p>
              {t('Stored record SHA-256', 'SHA-256 сохранённой записи')} ·{' '}
              <code>{result.event.hash}</code>
            </p>
          )}
          {incident && (
            <button
              type="button"
              onClick={() => {
                close()
                open(incident, reference.event)
              }}
            >
              {t('Open incident', 'Открыть инцидент')}
            </button>
          )}
        </>
      )}
    </section>
  )
}
