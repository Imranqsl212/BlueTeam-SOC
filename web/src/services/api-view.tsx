import './api-view.css'
import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import type { Analysis } from './analysis'
import {
  observations,
  preciseUTC,
  slices,
  type Comparison,
  type Observation,
  type Observations,
  type Slice,
} from './api-observations'
import { restoreEvidence, type EvidencePosition, type APICategory } from './evidence-position'
import { eventLink, stamp, translate, type Text } from './model'
import { instant } from './snapshot-time'

type Props = {
  review: Analysis
  route: string
  returnPoint?: EvidencePosition
  inspect: (id: string, category: APICategory) => void
}

function delay(value: number, t: Text) {
  return String(value).replace('.', t('.', ',')) + t(' ms', ' мс')
}

function Assessment({ value, t }: { value: Comparison; t: Text }) {
  const { end, previous, current, errors_met, latency_met } = value
  const finish = instant(end)
  const minute = 60000000000n
  return (
    <div>
      <h3>
        {t('Last rule match', 'Последнее срабатывание')} ·{' '}
        <time dateTime={end} title={end}>
          {stamp(end)}
        </time>
      </h3>
      <dl className="svc-facts">
        {(
          [
            ['previous', t('Previous minute', 'Предыдущая минута'), previous],
            ['current', t('Signal minute', 'Минута срабатывания'), current],
          ] as const
        ).map(([key, name, minute]) => (
          <div key={key}>
            <dt>{name}</dt>
            <dd>
              {minute ? (
                <>
                  <span data-tone={key === 'current' && errors_met ? 'medium' : undefined}>
                    5xx · {minute.errors} / {minute.requests}
                  </span>
                  <br />
                  <span data-tone={key === 'current' && latency_met ? 'medium' : undefined}>
                    p95 · {delay(minute.p95_ms, t)}
                  </span>
                </>
              ) : (
                t('Too few requests', 'Мало запросов')
              )}
            </dd>
          </div>
        ))}
      </dl>
      <p>
        {t('Threshold reached', 'Порог достигнут')} ·{' '}
        {[errors_met && '5xx', latency_met && t('p95 latency', 'задержка p95')]
          .filter(Boolean)
          .join(' + ')}
      </p>
      <small>
        {t(
          'These minutes describe the signal. Check case history for a later correction or recovery.',
          'Эти минуты относятся к срабатыванию. Последующие уточнения и восстановление смотрите в истории дела.',
        )}
      </small>
      <details>
        <summary>{t('How to read the intervals', 'Как читать интервалы')}</summary>
        <p>
          {t(
            '5xx counts server errors out of all requests to this route. At least 95% of requests completed within the stated p95 latency. Each interval excludes its start and includes its end.',
            '5xx — число ответов с ошибкой сервера среди всех запросов к этому маршруту. Не менее 95% запросов завершились за время не больше p95. Начало интервала исключено, конец включён.',
          )}
        </p>
        {finish !== undefined && (
          <dl>
            <dt>{t('Previous minute', 'Предыдущая минута')}</dt>
            <dd>
              <code>
                ({preciseUTC(finish - minute * 2n)}, {preciseUTC(finish - minute)}]
              </code>
            </dd>
            <dt>{t('Signal minute', 'Минута срабатывания')}</dt>
            <dd>
              <code>
                ({preciseUTC(finish - minute)}, {end}]
              </code>
            </dd>
          </dl>
        )}
      </details>
    </div>
  )
}

function interval(bin: Slice, t: Text) {
  const requests = bin.rows.length - bin.deployments
  const parts = [stamp(preciseUTC(bin.start), true) + ' – ' + stamp(preciseUTC(bin.end), true) + ' UTC']
  if (bin.peak !== undefined)
    parts.push(t('Peak ', 'Максимум ') + delay(bin.peak, t), '5xx ' + bin.errors + ' / ' + requests)
  else parts.push(t('No retained requests', 'Нет сохранённых запросов'))
  if (bin.deployments) parts.push(t('Deployments', 'Обновления') + ' ' + bin.deployments)
  return parts.join(' · ')
}

function Timeline({
  bins,
  active,
  choose,
  t,
}: {
  bins: Slice[]
  active?: number
  choose: (index: number) => void
  t: Text
}) {
  if (!bins.some((b) => b.peak !== undefined)) return null
  const maximum = Math.max(0, ...bins.map((b) => b.peak ?? 0))
  const title = t(
    'Slowest retained request per 20 seconds',
    'Самый медленный сохранённый запрос за каждые 20 секунд',
  )
  return (
    <figure className="svc-api-chart">
      <figcaption>
        <strong>{title}</strong>
        <small>
          {t(
            'Select an interval to inspect the records. A dash means no requests were retained.',
            'Выберите интервал для проверки записей. Прочерк означает, что нет сохранённых запросов.',
          )}
        </small>
      </figcaption>
      <div role="group" aria-label={title} className="svc-chart">
        {bins.map((b, i) => (
          <button
            type="button"
            key={i}
            aria-pressed={active === i}
            aria-label={interval(b, t)}
            title={interval(b, t) + ' · (' + preciseUTC(b.start) + ', ' + preciseUTC(b.end) + ']'}
            data-empty={b.peak === undefined}
            onClick={() => choose(i)}
          >
            <small aria-hidden="true">
              {b.errors > 0 ? '5xx' : ''}
              {b.deployments > 0 ? ' ◆' : ''}
            </small>
            {b.peak !== undefined && (
              <span style={{ height: (maximum ? (b.peak / maximum) * 100 : 0) + '%' }} />
            )}
          </button>
        ))}
      </div>
      <div className="svc-spread svc-axis">
        <span>{stamp(preciseUTC(bins[0].start), true)}</span>
        <span>
          {t('Peak', 'Пик')} · {delay(maximum, t)}
        </span>
        <span>{stamp(preciseUTC(bins[bins.length - 1].end), true)} UTC</span>
      </div>
      {bins.some((b) => b.deployments > 0) && (
        <small>
          {t(
            '◆ Deployment. Timing alone does not explain the signal.',
            '◆ Обновление. Совпадение по времени не объясняет причину сигнала.',
          )}
        </small>
      )}
    </figure>
  )
}

const pageSize = 4
type Choice = { category: APICategory; interval?: number }
const all: Choice = { category: 'api-all' }

function linked(row: Observation, event: string) {
  return 'event_id' in row ? row.event_id === event : row.app_id === event || row.proxy_id === event
}

function filter(rows: Observation[], bins: Slice[], choice: Choice) {
  if (choice.category === 'api-errors') return rows.filter((r) => 'status' in r && r.status >= 500)
  if (choice.category === 'api-deployments') return rows.filter((r) => 'event_id' in r)
  if (choice.interval !== undefined) return bins[choice.interval]?.rows ?? []
  return rows
}

function previous(point: EvidencePosition | undefined, bins: Slice[]): Choice {
  if (point?.category === 'api-errors' || point?.category === 'api-deployments')
    return { category: point.category }
  if (point?.category === 'api-interval') {
    const index = bins.findIndex((b) => b.rows.some((r) => linked(r, point.event)))
    if (index !== -1) return { category: point.category, interval: index }
  }
  return all
}

function Records({ review, data, inspect, returnPoint }: Props & { data: Observations }) {
  const t = translate(useRussian())
  const panel = useRef<HTMLElement>(null)
  const range = useRef<HTMLParagraphElement>(null)
  const { rows, comparison, partial } = data
  const bins = slices(data)
  const [choice, select] = useState(() => previous(returnPoint, bins))
  const visible = filter(rows, bins, choice)
  const [offset, paginate] = useState(() => {
    const index = returnPoint ? visible.findIndex((row) => linked(row, returnPoint.event)) : -1
    return index > 0 ? Math.floor(index / pageSize) * pageSize : 0
  })
  useLayoutEffect(() => {
    if (returnPoint) restoreEvidence(panel.current, returnPoint)
  }, [returnPoint])
  function choose(value: Choice) {
    select(value)
    paginate(0)
  }
  function page(start: number) {
    range.current?.focus({ preventScroll: true })
    range.current?.scrollIntoView({ block: 'nearest' })
    paginate(start)
  }
  function link(id: string, label: string) {
    return (
      <a
        data-evidence-ref={id}
        href={eventLink(review.workspace, review.service, id)}
        title={id}
        aria-label={label + ' · ' + id}
        onClick={(e) => {
          if (e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
          e.preventDefault()
          inspect(id, choice.category)
        }}
      >
        {label} <ArrowRight size={14} />
      </a>
    )
  }
  const active = choice.interval === undefined ? undefined : bins[choice.interval]
  const end = Math.min(visible.length, offset + pageSize)
  return (
    <section ref={panel} className="svc-stack svc-api" aria-label={t('API evidence', 'Данные API')}>
      {comparison ? (
        <Assessment value={comparison} t={t} />
      ) : (
        <p>
          {t(
            'The original minute comparison is unavailable. Review the retained observations below.',
            'Сравнение исходных минут недоступно. Ниже показаны сохранённые наблюдения.',
          )}
        </p>
      )}
      <div>
        <h3>
          {t('Retained observations', 'Сохранённые наблюдения')} · <code>{data.route}</code>
        </h3>
        {partial && (
          <p className="svc-warn">
            {t(
              'Coverage is limited. Some pairs, records or comparisons may be missing. Counts here can differ from the assessment.',
              'Наблюдение ограничено. Могут отсутствовать пары, записи или сравнение. Числа могут отличаться от исходной оценки.',
            )}
          </p>
        )}
      </div>
      {comparison && !bins.length && rows.some((r) => 'status' in r) && (
        <small>
          {t(
            'The retained times extend outside the comparison. Review the individual records below.',
            'Время сохранённых записей выходит за пределы сравнения. Сверьте отдельные записи ниже.',
          )}
        </small>
      )}
      <Timeline
        bins={bins}
        active={choice.interval}
        choose={(interval) => choose({ category: 'api-interval', interval })}
        t={t}
      />
      <div>
        <div className="svc-actions">
          {(
            [
              ['api-all', t('All observations', 'Все наблюдения')],
              ['api-errors', '5xx'],
              ['api-deployments', t('Deployments', 'Обновления')],
            ] as const
          ).map(([category, name]) => {
            const count = filter(rows, bins, { category }).length
            if (!count) return null
            return (
              <button
                key={category}
                type="button"
                aria-pressed={choice.category === category}
                onClick={() => choose({ category })}
              >
                {name} · {count}
              </button>
            )
          })}
        </div>
        {active && (
          <p title={'(' + preciseUTC(active.start) + ', ' + preciseUTC(active.end) + ']'}>
            {interval(active, t)}
          </p>
        )}
        <p ref={range} tabIndex={-1} role="status">
          {visible.length
            ? t('Observations', 'Наблюдения') + ' ' + (offset + 1) + '–' + end + ' / ' + visible.length
            : active
              ? t(
                  'No retained observations in this interval.',
                  'Нет сохранённых наблюдений за этот интервал.',
                )
              : t(
                  'No retained observations for this route.',
                  'Нет сохранённых наблюдений для этого маршрута.',
                )}
        </p>
        <ol>
          {visible.slice(offset, end).map((row) => (
            <li
              key={'event_id' in row ? row.event_id : row.proxy_id || row.app_id}
              className="svc-spread"
            >
              <div>
                {'status' in row ? (
                  <strong data-tone={row.status >= 500 ? 'high' : undefined}>
                    HTTP {row.status} · {delay(row.latency_ms, t)}
                  </strong>
                ) : (
                  <strong>{t('Service deployment', 'Обновление сервиса')}</strong>
                )}
                <small>
                  <time dateTime={row.ts} title={row.ts}>
                    {preciseUTC(row.at).replace('T', ' ').slice(0, 23)} UTC
                  </time>
                </small>
              </div>
              <div className="svc-analysis-links">
                {'event_id' in row ? (
                  link(row.event_id, t('Open deployment', 'Открыть обновление'))
                ) : (
                  <>
                    {row.proxy_id && link(row.proxy_id, t('Gateway record', 'Запись шлюза'))}
                    {row.app_id && link(row.app_id, t('Application record', 'Запись приложения'))}
                  </>
                )}
              </div>
            </li>
          ))}
        </ol>
        {visible.length > pageSize && (
          <div className="svc-actions">
            <button type="button" disabled={!offset} onClick={() => page(offset - pageSize)}>
              {t('Earlier observations', 'Предыдущие наблюдения')}
            </button>
            <button type="button" disabled={end >= visible.length} onClick={() => page(end)}>
              {t('Later observations', 'Следующие наблюдения')}
            </button>
          </div>
        )}
        {!bins.some((b) => b.peak !== undefined) && rows.some((r) => 'event_id' in r) && (
          <small>
            {t(
              'Timing alone does not explain the signal.',
              'Совпадение по времени не объясняет причину сигнала.',
            )}
          </small>
        )}
      </div>
    </section>
  )
}

export function APIEvidence(props: Props) {
  const t = translate(useRussian())
  if (props.review.api === undefined || props.review.rule !== 'api_errors') return null
  const data = observations(props.review, props.route)
  if (!data)
    return (
      <p role="alert">
        {t(
          'The API timeline could not be verified. Check the individual case records.',
          'Не удалось проверить хронологию API. Сверьте отдельные записи дела.',
        )}
      </p>
    )
  return <Records {...props} data={data} />
}
