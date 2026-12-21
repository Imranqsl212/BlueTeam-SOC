import { useMemo, useState, type ReactNode } from 'react'
import { ArrowUp, ArrowDown, ArrowUpRight, LayoutDashboard, Radio, RefreshCw, X } from 'lucide-react'
import type { Case, State } from '../api'
import {
  clearFilters,
  defaultLayout,
  parseLayout,
  rowsFor,
  summarize,
  type Filters,
  type Layout,
  type Panel,
} from './model'
import { Alerts, Assets, Priority, Timeline, label } from './panels'
import { Availability, Telemetry, useSources, utc, type Sync } from './sources'
import './overview.css'

type Props = Sync & {
  state: State
  ru: boolean
  open: (c: Case, id?: string) => void
  go: (name: string) => void
}

const layoutKey = 'bluesoc.overview.v1'
function readLayout() {
  try {
    return parseLayout(localStorage.getItem(layoutKey))
  } catch {
    return defaultLayout
  }
}

export function Overview(props: Props) {
  return <Dashboard key={props.state.workspace} {...props} />
}

function Dashboard({ state, ru, open, go, ...sync }: Props) {
  const [attempt, refresh] = useState(0)
  const { health, fleet, active, denied, stale } = useSources(state, sync, attempt)
  const [filters, change] = useState<Filters>(clearFilters)
  const [layout, setLayout] = useState(readLayout)
  const [temporary, warn] = useState(false)
  const [customizing, customize] = useState(false)
  const rows = useMemo(() => rowsFor(state), [state])
  const { alerts, matches, counts, assets, incidents } = useMemo(
    () => summarize(rows, filters),
    [rows, filters],
  )
  const names = {
    timeline: ru ? 'Динамика оповещений' : 'Alert activity',
    priority: ru ? 'Приоритет по весу' : 'Priority by weight',
    assets: ru ? 'Активы под риском' : 'Affected assets',
    alerts: ru ? 'Оповещения и связи' : 'Alerts and relationships',
    endpoints: ru ? 'Доступность устройств' : 'Endpoint availability',
    telemetry: ru ? 'Состояние телеметрии' : 'Telemetry health',
  }
  function save(next: Layout) {
    setLayout(next)
    try {
      localStorage.setItem(layoutKey, JSON.stringify(next))
      warn(false)
    } catch {
      warn(true)
    }
  }
  function move(index: number, delta: number) {
    const order = [...layout.order]
    order.splice(index + delta, 0, ...order.splice(index, 1))
    save({ ...layout, order })
  }
  if (denied)
    return (
      <article className="ov">
        <p role="alert">{ru ? 'Доступ отозван. Войдите снова.' : 'Access revoked. Sign in again.'}</p>
        <button onClick={() => location.reload()}>{ru ? 'Войти' : 'Sign in'}</button>
      </article>
    )
  const visible = layout.order.filter((p) => !layout.hidden.includes(p))
  const { band, asset, period } = filters
  const selectedAsset =
    fleet?.devices.find((d) => d.id === asset)?.alias ||
    rows.find((r) => r.asset === asset)?.incident.host
  function narrow(patch: Partial<Filters>) {
    change({ ...filters, period: undefined, ...patch })
  }
  const version = JSON.stringify(filters)
  const content: Record<Panel, ReactNode> = {
    timeline: (
      <Timeline
        rows={matches}
        period={period}
        minutes={state.minutes}
        toggle={(period) => change({ ...filters, period })}
        ru={ru}
      />
    ),
    priority: (
      <Priority
        counts={counts}
        selected={band}
        toggle={(value) => change({ ...filters, band: value === band ? '' : value })}
        ru={ru}
      />
    ),
    assets: (
      <Assets
        key={version}
        assets={assets}
        select={(id) => narrow({ asset: asset === id ? '' : id })}
        ru={ru}
      />
    ),
    alerts: <Alerts key={version} alerts={alerts} cases={state.cases} open={open} ru={ru} />,
    telemetry: <Telemetry health={health} ru={ru} />,
    endpoints: (
      <Availability
        active={active}
        teamLive={state.team_live}
        fleet={fleet}
        ru={ru}
        focus={(id) => {
          change({ ...clearFilters, asset: id, status: 'active' })
          if (layout.hidden.includes('alerts'))
            save({ ...layout, hidden: layout.hidden.filter((p) => p !== 'alerts') })
          requestAnimationFrame(() => document.getElementById('ov-alerts')?.focus())
        }}
      />
    ),
  }
  return (
    <article className="ov" aria-labelledby="ov-heading">
      <header className="spread">
        <div>
          <h1 id="ov-heading">{ru ? 'Обзор' : 'Overview'}</h1>
          <small>
            {state.workspace} ·{' '}
            {state.workspace === 'demo-third-export'
              ? ru
                ? 'Демонстрационные данные'
                : 'Synthetic demo'
              : state.source}
          </small>
        </div>
        <div className="ov-links">
          <button onClick={() => refresh(attempt + 1)}>
            <RefreshCw size={15} />
            {sync.onRefresh
              ? ru
                ? 'Обновить'
                : 'Refresh'
              : ru
                ? 'Обновить телеметрию'
                : 'Refresh telemetry'}
          </button>
          <button
            aria-expanded={customizing}
            aria-controls="ov-layout"
            onClick={() => customize(!customizing)}
          >
            <LayoutDashboard size={15} />
            {ru ? 'Настроить' : 'Customize'}
          </button>
          <button className="primary" onClick={() => go('Operations')}>
            <Radio size={16} />
            {ru ? 'Мониторинг' : 'Live monitor'}
          </button>
        </div>
      </header>
      {customizing && (
        <section className="ov-layout" id="ov-layout">
          <div className="spread">
            <h2>{ru ? 'Панели и порядок' : 'Panels and order'}</h2>
            <button onClick={() => save(defaultLayout)}>
              {ru ? 'По умолчанию' : 'Restore default'}
            </button>
          </div>
          <div className="ov-choices">
            {layout.order.map((id, index) => {
              const shown = visible.includes(id)
              return (
                <div key={id}>
                  <label>
                    <input
                      type="checkbox"
                      checked={shown}
                      disabled={shown && visible.length === 1}
                      onChange={() =>
                        save({
                          ...layout,
                          hidden: shown ? [...layout.hidden, id] : layout.hidden.filter((p) => p !== id),
                        })
                      }
                    />
                    {index + 1}. {names[id]}
                  </label>
                  <button
                    disabled={index === 0}
                    aria-label={(ru ? 'Выше · ' : 'Move up · ') + names[id]}
                    onClick={() => move(index, -1)}
                  >
                    <ArrowUp size={15} />
                  </button>
                  <button
                    disabled={index === layout.order.length - 1}
                    aria-label={(ru ? 'Ниже · ' : 'Move down · ') + names[id]}
                    onClick={() => move(index, 1)}
                  >
                    <ArrowDown size={15} />
                  </button>
                </div>
              )
            })}
          </div>
          {temporary && (
            <p role="status">
              {ru ? 'Настройки действуют до закрытия обзора.' : 'Layout available for this view only.'}
            </p>
          )}
        </section>
      )}
      {(stale || (health && health.alert_count !== rows.length)) && (
        <p className="ov-warn" role="status">
          {ru
            ? 'Снимок дел может быть устаревшим. Откройте мониторинг для актуализации.'
            : 'The case snapshot may be stale. Open Live monitor to resync.'}
        </p>
      )}
      <div className="ov-controls" role="group" aria-label={ru ? 'Фильтры оповещений' : 'Alert filters'}>
        <input
          type="search"
          aria-label={ru ? 'Поиск оповещений' : 'Filter alerts'}
          value={filters.text}
          onChange={(e) => narrow({ text: e.target.value })}
          placeholder={ru ? 'Хост, правило, ID события или дела' : 'Host, rule, event or case ID'}
        />
        <select
          aria-label={ru ? 'Статус дела' : 'Case status'}
          value={filters.status}
          onChange={(e) => narrow({ status: e.target.value })}
        >
          <option value="">{ru ? 'Все статусы' : 'All case statuses'}</option>
          <option value="active">{ru ? 'Активные' : 'Active cases'}</option>
          <option value="open">{ru ? 'Открыто' : 'Open'}</option>
          <option value="investigating">{ru ? 'Расследуется' : 'Investigating'}</option>
          <option value="escalated">{ru ? 'Передано выше' : 'Escalated'}</option>
          <option value="benign">{ru ? 'Безопасно' : 'Benign'}</option>
          <option value="closed">{ru ? 'Закрыто' : 'Closed'}</option>
        </select>
        <button disabled={version === JSON.stringify(clearFilters)} onClick={() => change(clearFilters)}>
          {ru ? 'Сбросить' : 'Reset filters'}
        </button>
        {asset && (
          <button onClick={() => narrow({ asset: '' })}>
            {selectedAsset || asset}
            <X size={14} />
          </button>
        )}
        {band && (
          <button onClick={() => change({ ...filters, band: '' })}>
            {label(band, ru)}
            <X size={14} />
          </button>
        )}
        {period && (
          <button onClick={() => change({ ...filters, period: undefined })}>
            {utc(period.start).slice(0, 16)} – {utc(period.end).slice(0, 16)} UTC
            <X size={14} />
          </button>
        )}
      </div>
      <dl className="ov-totals" aria-live="polite">
        <div>
          <dt>{ru ? 'Оповещения' : 'Alerts'}</dt>
          <dd>
            {alerts.length} <small>/ {rows.length}</small>
          </dd>
        </div>
        <div>
          <dt>{ru ? 'Дела' : 'Cases'}</dt>
          <dd>{incidents}</dd>
        </div>
        <div>
          <dt>{ru ? 'Активы' : 'Assets'}</dt>
          <dd>{assets.length}</dd>
        </div>
        <div>
          <dt>{ru ? 'Пиковый риск актива' : 'Highest asset risk'}</dt>
          <dd>
            {assets[0]?.risk ?? '—'} <small>/ 100</small>
          </dd>
        </div>
      </dl>
      <div className="ov-grid">
        {visible.map((id) => (
          <section key={id} className="ov-panel" aria-labelledby={'ov-' + id} data-panel={id}>
            <header className="spread">
              <h2 id={'ov-' + id} tabIndex={-1}>
                {names[id]}
              </h2>
              {id === 'alerts' && (
                <button className="ghost" onClick={() => go('Search')}>
                  {ru ? 'Поиск' : 'Search'}
                  <ArrowUpRight size={14} />
                </button>
              )}
              {id === 'endpoints' && (
                <button className="ghost" onClick={() => go('Fleet')}>
                  {ru ? 'Устройства' : 'Fleet'}
                  <ArrowUpRight size={14} />
                </button>
              )}
              {id === 'telemetry' && (
                <button className="ghost" onClick={() => go('Data')}>
                  {ru ? 'Данные' : 'Data'}
                  <ArrowUpRight size={14} />
                </button>
              )}
            </header>
            {content[id]}
          </section>
        ))}
      </div>
    </article>
  )
}
