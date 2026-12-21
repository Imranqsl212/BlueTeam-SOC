import { useState } from 'react'
import type { EventRecord } from '../api'
import { useRussian } from '../language'
import { check, observed, SnapshotError } from './snapshot'
import './intel.css'

type Report = Awaited<ReturnType<typeof check>>
const statuses: Record<string, string> = {
  'No exact match': 'Нет точных совпадений',
  'All matches expired': 'Срок действия всех совпадений истёк',
  'Conflicting signals': 'Источники расходятся',
  'Exact match': 'Точное совпадение',
}

function age(seconds: number, ru: boolean) {
  if (seconds < 60) return seconds + (ru ? ' с' : ' s')
  if (seconds < 3600) return Math.floor(seconds / 60) + (ru ? ' мин' : ' min')
  if (seconds < 86400) return Math.floor(seconds / 3600) + (ru ? ' ч' : ' h')
  return Math.floor(seconds / 86400) + (ru ? ' дн.' : ' d')
}

export function SnapshotResults({
  indicators,
  report,
}: {
  indicators: ReturnType<typeof observed>
  report?: Report
}) {
  const ru = useRussian()
  return (
    <>
      {report && (
        <p>
          {ru ? 'Проверено на этом устройстве' : 'Checked on this device at'}{' '}
          <time dateTime={report.checked}>{report.checked}</time>
        </p>
      )}
      {report && report.trainingEntries > 0 && (
        <p>
          <strong>
            {ru ? 'Демонстрационные записи' : 'Demo entries'} · {report.trainingEntries} /{' '}
            {report.entryCount}
          </strong>{' '}
          {ru
            ? 'У этих записей вымышленные учебные источники.'
            : 'These entries use fictional training sources.'}
        </p>
      )}
      {report?.entryCount === 0 && (
        <p>
          {ru ? 'Снимок пуст. Сравнивать не с чем.' : 'The snapshot is empty. No entries to compare.'}
        </p>
      )}
      {indicators.map(({ field, value }, i) => {
        const result = report?.entryCount ? report.results[i] : undefined
        return (
          <section key={field}>
            <small>
              {ru ? 'В событии' : 'Observed'} · {field}
            </small>
            <code>{value}</code>
            {result && <strong>{ru ? statuses[result.status] : result.status}</strong>}
            {result?.matches.map((row) => (
              <div className="lib-intel-row" key={row.source}>
                <strong>
                  {row.source}
                  {row.training && (ru ? ' · учебный пример' : ' · training example')}
                </strong>
                <p>
                  {row.expired && (
                    <b>{ru ? 'Срок истёк · не учитывается · ' : 'Expired · excluded · '}</b>
                  )}
                  {ru ? (row.signal === 'expected' ? 'Ожидается' : 'Не ожидается') : row.signal}
                  {ru ? ' · уверенность источника ' : ' · source confidence '}
                  {row.confidence}/100
                  <br />
                  {ru ? 'В снимке' : 'Snapshot value'} · <code>{row.value}</code>
                  {ru ? 'Получено' : 'Retrieved'}{' '}
                  <time dateTime={row.retrieved_at}>{row.retrieved_at}</time>
                  {ru ? ' · давность ' : ' · age '}
                  {age(row.ageSeconds, ru)}
                  <br />
                  {ru ? 'Действует до' : 'Expires'}{' '}
                  <time dateTime={row.expires_at}>{row.expires_at}</time>
                </p>
              </div>
            ))}
          </section>
        )
      })}
    </>
  )
}

function Snapshot({ event }: { event: EventRecord }) {
  const ru = useRussian()
  const indicators = observed(event)
  const [report, setReport] = useState<Report>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<SnapshotError>()

  async function read(file: File) {
    setBusy(true)
    setReport(undefined)
    setError(undefined)
    try {
      setReport(await check(file, indicators))
    } catch (e) {
      setError(
        e instanceof SnapshotError
          ? e
          : new SnapshotError('Could not read the file.', 'Не удалось прочитать файл.'),
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    <details className="lib-intel">
      <summary>{ru ? 'Локальный снимок индикаторов' : 'Local intelligence snapshot'}</summary>
      <p>
        {ru
          ? 'Проверка идёт в браузере по выбранному файлу. Внешние источники не опрашиваются. Данные не отправляются и не сохраняются.'
          : 'Check a local file in this browser. No live feeds are queried. Nothing is uploaded or saved.'}
      </p>
      {event.workspace === 'demo-third-export' && (
        <p>
          <strong>{ru ? 'Учебное событие из демо' : 'Synthetic demo event'}</strong>
        </p>
      )}
      {!indicators.length ? (
        <p>
          {ru
            ? 'В событии нет подходящего домена или SHA-256 артефакта.'
            : 'Unavailable for this event. It has no supported domain or artifact SHA-256.'}
        </p>
      ) : (
        <>
          <label>
            {ru ? 'Снимок JSON v1 · до 64 КиБ' : 'JSON snapshot v1 · up to 64 KiB'}
            <input
              type="file"
              accept=".json,application/json"
              disabled={busy}
              onChange={(e) => {
                const file = e.currentTarget.files?.[0]
                e.currentTarget.value = ''
                if (file) read(file)
              }}
            />
          </label>
          {error && <p role="alert">{ru ? error.russian : error.message}</p>}
          <div aria-live="polite">
            {busy && <p>{ru ? 'Чтение снимка…' : 'Reading snapshot…'}</p>}
            {!busy && !report && !error && <p>{ru ? 'Снимок не загружен.' : 'No snapshot loaded.'}</p>}
            <SnapshotResults indicators={indicators} report={report} />
          </div>
          <p>
            {ru
              ? 'Учитываются только точные совпадения. Источники и их оценки не проверены. Записи могут быть новее события. По одному совпадению или его отсутствию нельзя судить о риске. Выберите файл заново, чтобы пересчитать сроки. При смене события результат сбрасывается.'
              : 'Exact matches only. Sources and confidence are unverified. Signals may postdate the event. A match or absence alone cannot establish risk. Reload the file to refresh age and expiry. Changing events clears the result.'}
          </p>
        </>
      )}
    </details>
  )
}

export function Intel({ event }: { event: EventRecord }) {
  return (
    <Snapshot
      key={JSON.stringify([event.workspace, event.source, event.id, event.hash])}
      event={event}
    />
  )
}
