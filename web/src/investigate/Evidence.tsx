import { Fragment, useEffect, useState } from 'react'
import { BellRing, ChevronDown, ChevronUp, FileSearch, Link2, ShieldCheck } from 'lucide-react'
import { request, type EventRecord, type InvestigationProps } from '../api'
import { useRussian } from '../language'
import { evidenceHref, verifyOriginal, type RecordDetail } from '../operations/evidence'
import { humanizeStatus } from '../operations/model'
import { label, kindName } from './presentation'

type Verified = { text: string; hash: string; stored: string }
function Raw({ event }: { event: EventRecord }) {
  const ru = useRussian()
  const [raw, setRaw] = useState<Verified>()
  const [failure, setFailure] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const control = new AbortController()
    const link = { workspace: event.workspace, event: event.id, hash: event.hash }
    request<RecordDetail>(
      '/events/detail?id=' + encodeURIComponent(event.id),
      undefined,
      'GET',
      {},
      control.signal,
    )
      .then(async (result) => {
        if (control.signal.aborted) return
        const original = result.event?.source === event.source && (await verifyOriginal(link, result))
        if (control.signal.aborted) return
        if (!original) {
          setFailure(true)
          return
        }
        setRaw({ text: original.text, hash: original.hash, stored: result.raw })
      })
      .catch(() => {
        if (!control.signal.aborted) setFailure(true)
      })
    return () => control.abort()
  }, [event.id, event.workspace, event.source, event.hash, attempt])
  if (failure)
    return (
      <div role="alert" className="inv-empty">
        {ru
          ? 'Не удалось подтвердить исходную запись. Проверьте права и целостность данных.'
          : 'Could not verify the original record. Check access and data integrity.'}{' '}
        <button
          type="button"
          onClick={() => {
            setFailure(false)
            setAttempt((n) => n + 1)
          }}
        >
          {ru ? 'Повторить' : 'Retry'}
        </button>
      </div>
    )
  if (raw === undefined)
    return (
      <p role="status" className="inv-empty">
        {ru ? 'Проверяем исходную запись…' : 'Verifying original record…'}
      </p>
    )
  return (
    <>
      <div role="status" className="inv-verified">
        <ShieldCheck size={15} aria-hidden />
        <span>{ru ? 'SHA-256 исходной записи совпадает' : 'Original SHA-256 verified'}</span>
        <code>{raw.hash}</code>
      </div>
      <pre data-testid="raw-evidence">{raw.text}</pre>
      {raw.stored !== raw.text && (
        <details className="inv-stored">
          <summary>
            {ru ? 'Сохранённая запись после преобразования' : 'Stored record after conversion'}
          </summary>
          <pre data-testid="stored-evidence">{raw.stored}</pre>
        </details>
      )}
    </>
  )
}

function Fields({ rows }: { rows: [string, unknown][] }) {
  return (
    <dl>
      {rows.map(([key, value]) => (
        <Fragment key={key}>
          <dt>{key}</dt>
          <dd>{typeof value === 'string' ? value || '—' : JSON.stringify(value)}</dd>
        </Fragment>
      ))}
    </dl>
  )
}
export function Evidence({
  event,
  view,
  select,
  state,
  rewound,
}: InvestigationProps & { event?: EventRecord }) {
  const ru = useRussian()
  const [raw, setRaw] = useState(false)
  const at = view.events.findIndex((e) => e.id === event?.id)
  const matches = view.alerts.filter((a) => a.event_id === event?.id)
  const edge = view.edges.find((e) => e.event_id === event?.id)
  const source = view.nodes.find((n) => n.id === edge?.from)
  // A reader envelope can include the complete original line. Show that
  // line exclusively in the verified raw tab, never as a regular attribute.
  const attrs = event
    ? Object.entries(event.attrs).filter(
        ([key]) =>
          key !== 'original' ||
          (event.source !== 'authenticated-endpoint' &&
            !event.attrs.original_sha256 &&
            !event.attrs.reader),
      )
    : []
  return (
    <aside
      className="inv-side inv-evidence"
      aria-label={ru ? 'Панель доказательств' : 'Evidence drawer'}
    >
      <h2>
        <FileSearch size={17} aria-hidden /> {ru ? 'Доказательства' : 'Evidence'}
        {event && (
          <span className="inv-switch">
            <button
              type="button"
              className="ghost"
              aria-label={ru ? 'Предыдущее событие' : 'Previous event'}
              disabled={at <= 0}
              onClick={() => select(view.events[at - 1].id)}
            >
              <ChevronUp size={16} />
            </button>
            <button
              type="button"
              className="ghost"
              aria-label={ru ? 'Следующее событие' : 'Next event'}
              disabled={at + 1 === view.events.length}
              onClick={() => select(view.events[at + 1].id)}
            >
              <ChevronDown size={16} />
            </button>
          </span>
        )}
      </h2>
      {!event ? (
        <p className="inv-empty">
          {ru
            ? 'Выберите событие, чтобы просмотреть поля и исходную запись.'
            : 'Select an event to inspect its fields and original record.'}
        </p>
      ) : (
        <div key={JSON.stringify([event.id, event.source, event.hash])}>
          <div className="inv-detail">
            <div className="inv-identity">
              <code>{event.id}</code>
              <span title={event.kind}>{kindName(event.kind, ru)}</span>
            </div>
            <strong>{label(event, ru)}</strong>
            <time dateTime={event.ts}>{event.ts.replace('T', ' ').replace('Z', ' UTC')}</time>
          </div>
          <div className="inv-tabs" role="group" aria-label={ru ? 'Формат записи' : 'Evidence format'}>
            <button type="button" aria-pressed={!raw} onClick={() => setRaw(false)}>
              {ru ? 'Поля' : 'Fields'}
            </button>
            <button type="button" aria-pressed={raw} onClick={() => setRaw(true)}>
              {ru ? 'Исходная запись' : 'Raw'}
            </button>
          </div>
          {raw ? (
            <Raw event={event} />
          ) : (
            <>
              {matches.map((match) => (
                <div key={match.id} className="inv-reason">
                  <strong>
                    <BellRing size={13} aria-hidden />
                    {ru ? 'Сработало правило' : 'Rule'} {match.revision}
                    {!ru && ' matched'}
                  </strong>
                  <p>
                    <code>{match.rule_id}</code>
                  </p>
                  <p>{match.reason}</p>
                  {match.weight && (
                    <p>
                      {ru ? 'Вес для проверки' : 'Review weight'} +{match.weight}
                      {match.confidence &&
                        ' · ' +
                          (ru
                            ? match.confidence === 'rule match'
                              ? 'совпадение с правилом'
                              : 'уровень уверенности — ' +
                                humanizeStatus(match.confidence, true).toLowerCase()
                            : match.confidence)}
                    </p>
                  )}
                  {match.recommended && (
                    <p>
                      {ru && (
                        <>
                          <b>Что проверить</b>
                          <br />
                        </>
                      )}
                      {match.recommended}
                    </p>
                  )}
                  {match.evidence_ids?.map((id) => (
                    <button
                      type="button"
                      key={id}
                      className="inv-link"
                      aria-pressed={event.id === id}
                      onClick={() => select(id)}
                    >
                      {id}
                    </button>
                  ))}
                  {state.active_digest && match.revision === 'A' && (
                    <details>
                      <summary>
                        {ru ? 'Версия правила' : 'Rule revision'} ·{' '}
                        {(match.rule_digest ?? state.file_initial_digest ?? state.active_digest).slice(
                          0,
                          12,
                        )}
                      </summary>
                      <Fields
                        rows={[
                          [ru ? 'Код правила' : 'Rule ID', match.rule_id],
                          [
                            'SHA-256',
                            match.rule_digest ?? state.file_initial_digest ?? state.active_digest,
                          ],
                          [ru ? 'Код срабатывания' : 'Alert ID', match.id],
                        ]}
                      />
                    </details>
                  )}
                </div>
              ))}
              {attrs.length > 0 && <Fields rows={attrs} />}
              {source && (
                <button
                  type="button"
                  className="inv-link"
                  onClick={() => select(source.event_id)}
                  title={ru ? 'Перейти к связанному процессу' : edge?.reason}
                >
                  <Link2 size={14} aria-hidden />
                  {source.event_id} · {source.label}
                </button>
              )}
              <Fields
                rows={[
                  [ru ? 'Узел' : 'Host', event.host],
                  [ru ? 'Пользователь' : 'User', event.user],
                  [ru ? 'Процесс' : 'Process', event.proc],
                  [ru ? 'Родитель' : 'Parent', event.parent],
                ]}
              />
            </>
          )}
          <h3>{ru ? 'Происхождение записи' : 'Provenance'}</h3>
          {!rewound && /^[0-9a-f]{64}$/.test(event.hash) && (
            <a
              className="inv-original"
              href={evidenceHref({ workspace: event.workspace, event: event.id, hash: event.hash })}
            >
              <Link2 size={14} aria-hidden />
              {ru ? 'Открыть оригинал в мониторинге' : 'Open original in Operations'}
            </a>
          )}
          <Fields
            rows={[
              [ru ? 'Источник' : 'Source', event.source],
              [ru ? 'Продукт' : 'Product', event.product],
              [ru ? 'Позиция' : 'Locator', event.locator],
              [ru ? 'Исходное время' : 'Original', event.original_ts],
              [ru ? 'Время наблюдения' : 'Observed', event.observed],
              [ru ? 'Время приёма' : 'Ingested', event.ingested],
              [ru ? 'SHA-256 записи' : 'Stored SHA-256', event.hash],
              [ru ? 'Схема' : 'Schema', event.schema],
            ]}
          />
        </div>
      )}
    </aside>
  )
}
