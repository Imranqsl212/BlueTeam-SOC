import { useMemo, useState, type ReactNode } from 'react'
import { ArrowUpRight, ChevronDown, ChevronLeft, ChevronRight, Filter, Network } from 'lucide-react'
import type { Case } from '../api'
import { bands, related, timeline, type Asset, type Band, type Period, type Row } from './model'
import { utc } from './sources'

const levels = {
  high: ['High', 'Высокий', '≥30'],
  medium: ['Medium', 'Средний', '20–29'],
  low: ['Low', 'Низкий', '1–19'],
  unweighted: ['Unweighted', 'Без веса', '—'],
}
export const label = (band: Band, ru: boolean) => levels[band][+ru]

export function Priority({
  counts,
  selected,
  toggle,
  ru,
}: {
  counts: Record<Band, number>
  selected: Band | ''
  toggle: (band: Band) => void
  ru: boolean
}) {
  const total = bands.reduce((sum, band) => sum + counts[band], 0)
  if (!total)
    return (
      <p role="status">
        {ru ? 'Нет оповещений для группировки по приоритету.' : 'No alerts to group by priority.'}
      </p>
    )
  const weighted = total - counts.unweighted
  let offset = 0
  return (
    <>
      <div className="ov-distribution">
        <div className="ov-ring" aria-hidden>
          <svg viewBox="0 0 100 100">
            <circle cx="50" cy="50" r="43" stroke="var(--raised)" />
            {bands.map((band) => {
              const share = (counts[band] / total) * 100
              const start = offset
              offset += share
              return share ? (
                <circle
                  key={band}
                  cx="50"
                  cy="50"
                  r="43"
                  pathLength="100"
                  data-band={band}
                  stroke="currentColor"
                  strokeDasharray={share + ' 100'}
                  strokeDashoffset={-start}
                />
              ) : null
            })}
          </svg>
          <strong>{total}</strong>
        </div>
        <div className="ov-legend">
          {bands.map((band) => (
            <button
              key={band}
              data-band={band}
              disabled={!counts[band] && selected !== band}
              aria-pressed={selected === band}
              onClick={() => toggle(band)}
            >
              <i aria-hidden />
              <span>{label(band, ru)}</span>
              <small>{levels[band][2]}</small>
              <b>{counts[band]}</b>
            </button>
          ))}
        </div>
      </div>
      <small role="status">
        {selected && (
          <>
            {label(selected, ru)} · {counts[selected]} / {total}.{' '}
          </>
        )}
        {weighted === 0
          ? ru
            ? 'У найденных оповещений нет веса.'
            : 'No matching alert has a review weight.'
          : (ru ? 'Оповещения с весом' : 'Alerts with a review weight') +
            ' · ' +
            weighted +
            ' / ' +
            total +
            '.'}{' '}
        {ru
          ? 'Приоритет зависит только от веса. Источник может указывать критичность отдельно.'
          : 'Priority uses only the review weight. The source may report severity separately.'}
      </small>
    </>
  )
}

export function Timeline({
  rows,
  minutes,
  period,
  toggle,
  ru,
}: {
  rows: Row[]
  minutes: number
  period?: Period
  toggle: (value?: Period) => void
  ru: boolean
}) {
  const bins = useMemo(() => timeline(rows, minutes), [rows, minutes])
  const [hover, over] = useState<number>()
  if (!bins.length)
    return <p>{ru ? 'Нет интервалов с оповещениями.' : 'No alert windows to display.'}</p>
  const max = Math.max(...bins.map((b) => b.total))
  const describe = (bin: (typeof bins)[number]) =>
    utc(bin.start).slice(0, 16) +
    ' – ' +
    utc(bin.end).slice(0, 16) +
    ' UTC · ' +
    bands
      .filter((b) => bin[b])
      .map((b) => label(b, ru) + ' ' + bin[b])
      .join(' · ')
  const current = bins.find((b) => b.start === hover)
  return (
    <>
      <small>{ru ? 'Все веса по началу окна дела, UTC' : 'All weights by case window start, UTC'}</small>
      <div className="ov-plot">
        <div className="ov-axis">
          <span>{max}</span>
          <span>0</span>
        </div>
        <div className="ov-bars">
          {bins.map((bin) => {
            const selected = period?.start === bin.start && period.end === bin.end
            return (
              <button
                key={bin.start}
                aria-pressed={selected}
                aria-label={describe(bin)}
                disabled={bin.total === 0}
                onClick={() => toggle(selected ? undefined : { start: bin.start, end: bin.end })}
                onFocus={() => over(bin.start)}
                onBlur={() => over(undefined)}
                onMouseEnter={() => over(bin.start)}
                onMouseLeave={() => over(undefined)}
              >
                {bands.map(
                  (band) =>
                    bin[band] > 0 && (
                      <span
                        key={band}
                        data-band={band}
                        style={{ height: (100 * bin[band]) / max + '%' }}
                      />
                    ),
                )}
              </button>
            )
          })}
        </div>
      </div>
      <div className="ov-dates">
        <span>{utc(bins[0].start).slice(0, 16)}</span>
        <span>{utc(bins.at(-1)!.end).slice(0, 16)}</span>
      </div>
      <small className="ov-description">
        {current
          ? describe(current)
          : ru
            ? 'Выберите столбец для фильтрации оповещений.'
            : 'Select a bar to filter alerts by window.'}
      </small>
    </>
  )
}

function Page<T>({ items, ru, render }: { items: T[]; ru: boolean; render: (item: T) => ReactNode }) {
  const [page, turn] = useState(0)
  const size = 6
  const last = Math.ceil(items.length / size) - 1
  const pos = Math.min(page, last)
  if (!items.length) return <p>{ru ? 'Нет совпадений.' : 'No matches.'}</p>
  return (
    <>
      {items.slice(pos * size, (pos + 1) * size).map(render)}
      {last > 0 && (
        <div className="ov-pager">
          <button
            disabled={!pos}
            onClick={() => turn(pos - 1)}
            aria-label={ru ? 'Назад' : 'Previous page'}
          >
            <ChevronLeft size={15} />
          </button>
          <small>
            {pos + 1} / {last + 1}
          </small>
          <button
            disabled={pos === last}
            onClick={() => turn(pos + 1)}
            aria-label={ru ? 'Вперёд' : 'Next page'}
          >
            <ChevronRight size={15} />
          </button>
        </div>
      )}
    </>
  )
}

export function Assets({
  assets,
  select,
  ru,
}: {
  assets: Asset[]
  select: (id: string) => void
  ru: boolean
}) {
  return (
    <>
      <small>
        {ru
          ? 'Риск — сумма весов активных оповещений в выборке, максимум 100. Без оценки — прочерк.'
          : 'Risk sums active weights in this selection, capped at 100. A dash means no active score.'}
      </small>
      <Page
        items={assets}
        ru={ru}
        render={(a) => (
          <button key={a.id} className="ov-asset" onClick={() => select(a.id)}>
            <span>
              <b>{a.host || '—'}</b>
              <small>
                {/^[a-f0-9]{32}$/.test(a.id) && a.id.slice(0, 8) + ' · '}
                {ru ? 'дел' : 'cases'} {a.cases.size} · {ru ? 'оповещений' : 'alerts'} {a.alerts}
              </small>
            </span>
            <span className="ov-risk">
              {ru ? 'Риск' : 'Risk'} {a.risk ?? '—'}
              {a.risk !== null && (
                <i aria-hidden>
                  <i style={{ width: a.risk + '%' }} />
                </i>
              )}
            </span>
            <Filter size={14} />
          </button>
        )}
      />
    </>
  )
}

type Open = (c: Case, id?: string) => void
type AlertProps = { cases: Case[]; open: Open; ru: boolean }

function Evidence({ row: { incident, alert }, cases, open, ru }: AlertProps & { row: Row }) {
  const connected = useMemo(() => related(incident, cases), [incident, cases])
  const ids = new Set(incident.event_ids)
  const references = [...new Set([alert.event_id, ...(alert.evidence_ids || [])])].filter((id) =>
    ids.has(id),
  )
  return (
    <div className="ov-evidence">
      <code>{incident.id}</code>
      <p>{alert.reason}</p>
      {alert.recommended && <p>{alert.recommended}</p>}
      <b>
        {ru ? 'События' : 'Evidence'} · {references.length}
      </b>
      <div className="ov-links">
        {references.map((id) => (
          <button key={id} onClick={() => open(incident, id)}>
            <code>{id}</code>
            <ArrowUpRight size={14} />
          </button>
        ))}
      </div>
      <b>
        <Network size={15} />{' '}
        {ru ? 'Связанные дела с общими событиями' : 'Related cases with shared events'} ·{' '}
        {connected.length}
      </b>
      <Page
        items={connected}
        ru={ru}
        render={(link) => (
          <button
            className="ov-related"
            key={link.incident.id}
            onClick={() => open(link.incident, link.shared[0])}
          >
            <span>
              {link.incident.host} · {link.incident.alerts[0]?.rule_id} · {link.shared.length}{' '}
              {ru ? 'общих' : 'shared'}
              <small>{link.incident.id}</small>
            </span>
            <ArrowUpRight size={15} />
          </button>
        )}
      />
    </div>
  )
}

export function Alerts({ alerts, cases, open, ru }: AlertProps & { alerts: Row[] }) {
  const [expanded, expand] = useState('')
  return (
    <Page
      items={alerts}
      ru={ru}
      render={(row) => {
        const { alert, incident, band } = row
        const visible = expanded === alert.id
        return (
          <div className="ov-alert" key={alert.id}>
            <div>
              <button className="ov-alert-link" onClick={() => open(incident, alert.event_id)}>
                <span data-band={band}>
                  {label(band, ru)}
                  <small>{band !== 'unweighted' ? '+' + alert.weight : '—'}</small>
                </span>
                <span>
                  <b>{alert.rule_id}</b>
                  <small>
                    {incident.host} · {utc(row.start).slice(0, 16)} UTC
                  </small>
                </span>
                <ArrowUpRight size={15} />
              </button>
              <button
                className="ghost"
                aria-expanded={visible}
                onClick={() => expand(visible ? '' : alert.id)}
                aria-label={
                  (ru ? 'Связи и события · ' : 'Relationships and evidence · ') +
                  alert.rule_id +
                  ' · ' +
                  alert.event_id
                }
              >
                <ChevronDown size={17} />
              </button>
            </div>
            {visible && <Evidence row={row} cases={cases} open={open} ru={ru} />}
          </div>
        )
      }}
    />
  )
}
