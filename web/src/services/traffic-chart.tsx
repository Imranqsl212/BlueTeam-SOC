import { useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { useRussian } from '../language'
import { chartBuckets, stamp, translate } from './model'
import type { Moves } from './overview'
import { barLimit, trafficCoverage } from './traffic'
import { peakErrors } from './daily'

export function TrafficChart({ detail, logs }: Pick<Moves, 'detail' | 'logs'>) {
  const ru = useRussian()
  const t = translate(ru)
  const n = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US').format
  const chart = useRef<HTMLDivElement>(null)
  const [width, size] = useState(600)
  const previousWidth = useRef(width)
  const nearEnd = useRef<number | undefined>(undefined)
  const [cursor, move] = useState<number>()
  const [hover, point] = useState<number>()
  const [active, focus] = useState(false)
  const raw = detail.buckets || []
  const buckets = chartBuckets(raw, barLimit(width, raw.length))
  const maximum = Math.max(...buckets.map((row) => row.requests), 0)
  const visible = maximum > 0
  const coverage = trafficCoverage(detail)
  const status = {
    live: t('Live HTTP readers responding', 'HTTP-источники работают'),
    waiting: t('Awaiting first live HTTP record', 'Ждём первую запись HTTP из потока'),
    incomplete: t(
      'Some HTTP readers are unavailable. Counts may be incomplete.',
      'Часть HTTP-источников недоступна. Возможны пропуски.',
    ),
    stored: t(
      'No live HTTP reader. Only stored records are shown.',
      'Нет потока HTTP. Показаны только сохранённые записи.',
    ),
    sample: t(
      'Partial sample. Shorten the period for complete counts.',
      'Неполная выборка. Сократите период для проверки итогов.',
    ),
  }[coverage]
  const warning = coverage === 'sample' || coverage === 'incomplete'
  useLayoutEffect(() => {
    const host = chart.current
    if (!host) return
    const measure = () => {
      if (previousWidth.current === host.clientWidth) return
      previousWidth.current = host.clientWidth
      const items = Array.from(host.querySelectorAll('button'))
      const current = items.findIndex((el) => el === document.activeElement)
      if (current >= 0) nearEnd.current = (items.length - current - 0.5) / items.length
      size(host.clientWidth)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(host)
    return () => observer.disconnect()
  }, [visible])
  useLayoutEffect(() => {
    const marker = nearEnd.current
    nearEnd.current = undefined
    const host = chart.current
    if (
      marker === undefined ||
      !host ||
      (!host.contains(document.activeElement) && document.activeElement !== document.body)
    )
      return
    const items = host.querySelectorAll('button')
    items[items.length - 1 - Math.floor(marker * items.length)]?.focus({ preventScroll: true })
  }, [width])
  if (!visible)
    return (
      <p data-tone={warning ? 'warn' : ''}>
        {status}
        <br />
        {coverage === 'sample'
          ? t('No HTTP requests were found in this sample.', 'В этой выборке нет запросов HTTP.')
          : t(
              'No HTTP requests were recorded for this period. Check the sources or choose a longer interval.',
              'За этот период запросов HTTP нет. Проверьте источники или увеличьте интервал.',
            )}
      </p>
    )
  const last = buckets.length - 1
  const selected = Math.min(last, cursor ?? buckets.map((b) => !!b.requests).lastIndexOf(true))
  const peak = peakErrors(buckets)
  const short = buckets[0].from.slice(0, 10) === buckets[last].to.slice(0, 10)
  const clock = (stampValue: string) => stamp(stampValue, short).replace(/ UTC$/, '')
  const labels = buckets.map(
    (b) =>
      clock(b.from) +
      ' – ' +
      clock(b.to) +
      ' UTC · ' +
      t('Requests', 'Запросы') +
      ' ' +
      n(b.requests) +
      ' · 5xx ' +
      n(b.errors) +
      ' · ' +
      t('Limited', 'Ограничено') +
      ' ' +
      n(b.limited),
  )
  function navigate(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    if (event.altKey || event.ctrlKey || event.metaKey) return
    const keys: Record<string, number> = {
      Home: 0,
      End: last,
      ArrowRight: Math.min(last, index + 1),
      ArrowLeft: Math.max(0, index - 1),
    }
    if (!Object.hasOwn(keys, event.key)) return
    event.preventDefault()
    point(undefined)
    chart.current?.querySelectorAll('button')[keys[event.key]]?.focus()
  }
  const title = t('Requests per interval · UTC', 'Запросы за интервал · UTC')
  const inspect = hover ?? (active ? selected : undefined)
  return (
    <figure className="svc-figure">
      <figcaption className="svc-spread">
        <span>{title}</span>
        <span className="svc-danger">{t('Red · 5xx responses', 'Красный · ответы 5xx')}</span>
        <span data-tone={warning ? 'warn' : ''}>{status}</span>
      </figcaption>
      <div
        ref={chart}
        className="svc-chart"
        role="toolbar"
        aria-label={title}
        onMouseLeave={() => point(undefined)}
      >
        {buckets.map((b, index) => {
          // The same relative interval receives fresh bounds on every update.
          // A timestamp key would discard the user's keyboard focus on each tick.
          return (
            <button
              key={index}
              type="button"
              tabIndex={selected === index ? 0 : -1}
              aria-label={labels[index]}
              onMouseEnter={() => point(index)}
              onFocus={() => {
                move(index)
                focus(true)
              }}
              onBlur={() => focus(false)}
              onKeyDown={(event) => navigate(event, index)}
              onClick={() => logs({ from: b.from, to: b.to })}
              data-empty={!b.requests}
            >
              {!!b.requests && (
                <span style={{ height: (b.requests / maximum) * 100 + '%' }}>
                  {!!b.errors && <i style={{ height: (b.errors / b.requests) * 100 + '%' }} />}
                </span>
              )}
            </button>
          )
        })}
      </div>
      <div className="svc-spread svc-axis">
        <time dateTime={buckets[0].from}>{clock(buckets[0].from)}</time>
        <span>
          {t('Peak requests', 'Пик запросов')} · {n(maximum)}
        </span>
        <time dateTime={buckets[last].to}>{clock(buckets[last].to)}</time>
      </div>
      <small>
        {(inspect !== undefined && labels[inspect]) ||
          t(
            'Select a bar to open logs. Use the arrow keys to move. A dash means no requests in the available records.',
            'Выберите столбец для перехода в журнал. Для перемещения используйте стрелки. Черта означает, что в доступных записях нет запросов.',
          )}
      </small>
      {peak && (
        <div className="svc-spread svc-daily-peak">
          <p>
            {t('Most 5xx responses in a displayed interval', 'Больше всего 5xx за один интервал')} ·{' '}
            {n(peak.errors)} / {n(peak.requests)} · {clock(peak.from)} – {clock(peak.to)} UTC
          </p>
          <button type="button" onClick={() => logs({ from: peak.from, to: peak.to })}>
            {t('Inspect 5xx peak', 'Проверить пик 5xx')}
          </button>
        </div>
      )}
    </figure>
  )
}
