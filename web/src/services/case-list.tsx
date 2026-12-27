import { useRef } from 'react'
import { ChevronRight } from 'lucide-react'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { useRead } from './client'
import { allCases, anotherPage, casesPath, pageMatches } from './case-page'
import { incidentLabel, stamp, translate } from './model'
import type { Moves } from './overview'
import { countLabel, explain, signalName } from './signals'
import type { CasePage, CaseQuery, Incident } from './types'

type Props = Pick<Moves, 'detail' | 'refresh' | 'retry' | 'revoke' | 'inspect'> & {
  workspace: string
  query?: CaseQuery
  event?: string
  move: (value: CaseQuery) => void
}

function Row({ item, inspect }: { item: Incident; inspect: Moves['inspect'] }) {
  const ru = useRussian(),
    t = translate(ru)
  return (
    <li>
      <button type="button" data-case-entry={item.id} onClick={() => inspect(item.id)}>
        <span>
          <strong>
            {signalName(item, t)} {item.route && ' · ' + item.route}
          </strong>
          <small>
            {incidentLabel(item.status, t)} · {stamp(item.evidence_at || item.updated_at)} ·{' '}
            {countLabel(item.rule, t)} {item.count}
          </small>
          <span>{explain(item, ru).reason}</span>
          {!!item.case.owner && (
            <small>
              {t('Owner', 'Ответственный')} · {item.case.owner}
            </small>
          )}
        </span>
        <span className="svc-priority" data-tone={item.status === 'open' ? item.severity : 'inactive'}>
          {humanizeStatus(item.severity, ru)}
        </span>
        <ChevronRight size={16} />
      </button>
    </li>
  )
}

export function Incidents({
  workspace,
  detail,
  event,
  query = allCases,
  move,
  inspect,
  revoke,
  refresh,
  retry,
}: Props) {
  const t = translate(useRussian())
  const title = useRef<HTMLHeadingElement>(null)
  const service = detail.service.id
  const path = casesPath(service, query, event)
  const Heading = event ? 'h3' : 'h2'
  const result = useRead<CasePage>(path, revoke, refresh, 15000)
  const page = result?.data
  const conflict = result?.status === 409
  const previous = !!query.cursors.length
  const update = (next: CaseQuery) => {
    title.current?.focus({ preventScroll: true })
    title.current?.scrollIntoView({ block: 'start' })
    move(next)
  }
  return (
    <section
      className={event ? 'svc-stack svc-cited' : 'svc-panel svc-stack'}
      aria-label={event ? t('Cases citing this record', 'Дела со ссылкой на запись') : undefined}
    >
      <div className="svc-spread">
        <Heading ref={title} tabIndex={-1}>
          {event
            ? t('Cases citing this record', 'Дела со ссылкой на запись')
            : t('Incidents', 'Инциденты')}
        </Heading>
        <div className="svc-actions">
          <label>
            {t('Incident state', 'Состояние сигнала')}
            <select
              value={query.state}
              onChange={(e) =>
                move({ ...query, state: e.target.value === 'open' ? 'open' : 'all', cursors: [] })
              }
            >
              <option value="all">{t('All states', 'Все состояния')}</option>
              <option value="open">{t('Open only', 'Только открытые')}</option>
            </select>
          </label>
          <label>
            {t('Case scope', 'Тип данных')}
            <select
              value={query.scope}
              onChange={(e) => {
                const value = e.target.value
                move({
                  ...query,
                  scope: value === 'training' || value === 'service' ? value : 'all',
                  cursors: [],
                })
              }}
            >
              <option value="all">{t('All records', 'Все записи')}</option>
              <option value="service">{t('Service only', 'Только сервис')}</option>
              <option value="training">{t('Training only', 'Только учебные')}</option>
            </select>
          </label>
        </div>
      </div>
      <small>
        {event
          ? t(
              'Case references and status can change while the journal is paused.',
              'Состав выборки и статус дел могут меняться, пока журнал на паузе.',
            )
          : t(
              'All retained cases, regardless of the traffic period. Open service incidents appear first.',
              'Все сохранённые дела независимо от периода трафика. Сначала показаны открытые инциденты сервиса.',
            )}
      </small>
      {!result ? (
        <p role="status">{t('Loading incidents…', 'Загружаем инциденты…')}</p>
      ) : conflict ? (
        <p role="alert">
          {t(
            'The case list changed. Refresh from the first page.',
            'Список дел изменился. Обновите его с первой страницы.',
          )}{' '}
          <button type="button" onClick={() => (previous ? update({ ...query, cursors: [] }) : retry())}>
            {t('Refresh incidents', 'Обновить инциденты')}
          </button>
        </p>
      ) : result.failed || !page || !pageMatches(page, query, workspace, service, event) ? (
        <p role="alert">
          {t('Incidents unavailable for this selection.', 'Инциденты недоступны для этой выборки.')}{' '}
          <button type="button" onClick={retry}>
            {t('Retry', 'Повторить')}
          </button>
        </p>
      ) : page.cases.length ? (
        <>
          <p role="status">
            {t('Matching cases', 'Дел в выборке')} · {page.total} · {t('Page', 'Страница')}{' '}
            {query.cursors.length + 1}
          </p>
          <ol className="svc-list">
            {page.cases.map((item) => (
              <Row key={item.id} item={item} inspect={inspect} />
            ))}
          </ol>
          {(previous || page.next) && (
            <div className="svc-actions">
              <button type="button" disabled={!previous} onClick={() => update(anotherPage(query))}>
                {t('Previous incidents', 'Предыдущая страница')}
              </button>
              <button
                type="button"
                disabled={!page.next}
                onClick={() => update(anotherPage(query, page.next))}
              >
                {t('More incidents', 'Следующие инциденты')}
              </button>
            </div>
          )}
        </>
      ) : (
        <p>
          {t(
            'No incidents in this result. Check source visibility before drawing conclusions.',
            'В выборке нет инцидентов. Перед выводами проверьте поступление данных.',
          )}
        </p>
      )}
    </section>
  )
}
