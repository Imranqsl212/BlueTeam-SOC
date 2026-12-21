import { useEffect, useState } from 'react'
import { ArrowUpRight } from 'lucide-react'
import { AccessError, request, type State } from '../api'
import type { IngestionHealth } from '../operations/model'

type Device = {
  id: string
  alias: string
  status: string
  last_seen: string
  alerts: number
  readings: { ts: string }[]
}
type Fleet = { workspace: string; at: string; devices: Device[] }
export type Sync = {
  onRefresh?: (fresh: State) => void
  onAccessRevoked?: () => void
}

export function useSources(state: State, sync: Sync, attempt: number) {
  const [health, setHealth] = useState<IngestionHealth | null>()
  const [fleet, setFleet] = useState<Fleet | null>()
  const [denied, deny] = useState(false)
  const [stale, setStale] = useState(false)
  const { workspace, fleet_workspace } = state
  const active = !!fleet_workspace && fleet_workspace === workspace
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    async function load<T extends { workspace: string }>(
      path: string,
      update: (value: T | null) => void,
    ) {
      try {
        const result = await request<T>(path, undefined, 'GET', {}, signal)
        if (!signal.aborted) update(result.workspace === workspace ? result : null)
      } catch (error) {
        if (signal.aborted) return
        if (error instanceof AccessError) {
          controller.abort()
          deny(true)
          sync.onAccessRevoked?.()
        } else update(null)
      }
    }
    setHealth(undefined)
    setFleet(undefined)
    setStale(false)
    void load<IngestionHealth>('/ingestion/health', setHealth)
    if (active) void load<Fleet>('/fleet', setFleet)
    if (sync.onRefresh)
      void load<State>('/state', (fresh) => {
        if (fresh) sync.onRefresh?.(fresh)
        else setStale(true)
      })
    return () => controller.abort()
  }, [workspace, active, attempt])
  return { health, fleet, active, denied, stale }
}

export function utc(stamp?: string | number | null) {
  if (stamp == null) return '—'
  const time = new Date(stamp)
  return Number.isFinite(time.getTime()) ? time.toISOString().slice(0, 19).replace('T', ' ') : '—'
}

function loading(ru: boolean, failed: boolean) {
  return failed ? (
    <p role="alert">
      {ru ? 'Данные недоступны. Повторите обновление.' : 'Data unavailable. Refresh to retry.'}
    </p>
  ) : (
    <p role="status">{ru ? 'Загрузка…' : 'Loading…'}</p>
  )
}

export function Telemetry({ health, ru }: { health?: IngestionHealth | null; ru: boolean }) {
  if (!health) return loading(ru, health === null)
  const fmt = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US').format
  const lag = health.transport_latency_ms
  const summary = health.last_summary
  return (
    <>
      <p>
        {health.source} · {ru ? 'Всё пространство' : 'Entire workspace'}
      </p>
      <dl className="ov-facts">
        <div>
          <dt>{ru ? 'Сохранено событий' : 'Stored events'}</dt>
          <dd>{fmt(health.event_count)}</dd>
        </div>
        <div>
          <dt>{ru ? 'Задержка доставки' : 'Delivery delay'}</dt>
          <dd>{lag == null ? '—' : fmt(lag) + (ru ? ' мс' : ' ms')}</dd>
        </div>
        <div>
          <dt>{ru ? 'Последний приём' : 'Last received'} · UTC</dt>
          <dd>{utc(health.last_ingested)}</dd>
        </div>
        <div>
          <dt>{ru ? 'Время события' : 'Event time'} · UTC</dt>
          <dd>{utc(health.last_event)}</dd>
        </div>
      </dl>
      {lag != null && lag < 0 && (
        <p className="ov-warn">{ru ? 'Проверьте часы источника.' : 'Check the source clock.'}</p>
      )}
      {summary && (health.event_count || summary.invalid || summary.conflicts) ? (
        <p>
          {ru ? 'Последняя партия' : 'Latest batch'} · {ru ? 'принято' : 'accepted'}{' '}
          {fmt(summary.accepted ?? 0)} · {ru ? 'повторов' : 'duplicates'} {fmt(summary.duplicates ?? 0)}{' '}
          · {ru ? 'отклонено' : 'rejected'} {fmt((summary.invalid ?? 0) + (summary.conflicts ?? 0))}
        </p>
      ) : null}
    </>
  )
}

const statuses = {
  online: ['Online', 'На связи'],
  offline: ['Offline', 'Нет связи'],
  enrolled: ['Awaiting contact', 'Ожидание связи'],
  revoked: ['Revoked', 'Отозвано'],
  expired: ['Expired', 'Срок истёк'],
}

export function Availability({
  fleet,
  active,
  teamLive,
  ru,
  focus,
}: {
  fleet?: Fleet | null
  active: boolean
  teamLive?: boolean
  ru: boolean
  focus: (id: string) => void
}) {
  const [id, select] = useState('')
  if (!active && teamLive)
    return (
      <p>
        {ru
          ? 'Здесь показаны общие дела Team. Проверьте доступность устройств на сервере с приёмником.'
          : 'This Team view shows shared cases. Check availability on the server running the receiver.'}
      </p>
    )
  if (!active)
    return (
      <p>
        {ru
          ? 'В этом пространстве нет подключённого приёмника. По именам хостов нельзя установить доступность устройств.'
          : 'No receiver is connected in this workspace. Host names alone cannot establish availability.'}
      </p>
    )
  if (!fleet) return loading(ru, fleet === null)
  if (!fleet.devices.length)
    return <p>{ru ? 'Нет зарегистрированных устройств.' : 'No enrolled devices.'}</p>
  const devices = fleet.devices
  const current = devices.find((d) => d.id === id) || devices[0]
  return (
    <>
      <p>
        {ru ? 'Весь парк' : 'Entire fleet'} · {utc(fleet.at)} UTC
      </p>
      <div className="ov-availability">
        {Object.entries(statuses).map(([status, names]) => {
          const n = devices.filter((d) => d.status === status).length
          return n || status === 'online' ? (
            <span key={status} data-status={status}>
              <b>{n}</b> {names[+ru]}
            </span>
          ) : null
        })}
      </div>
      <select
        aria-label={ru ? 'Устройство' : 'Device'}
        value={current.id}
        onChange={(e) => select(e.target.value)}
      >
        {devices.map((d) => (
          <option key={d.id} value={d.id}>
            {d.alias} · {d.id.slice(0, 8)} ·{' '}
            {statuses[d.status as keyof typeof statuses]?.[+ru] || d.status}
          </option>
        ))}
      </select>
      <p>
        {ru ? 'Последняя связь' : 'Last contact'} · {utc(current.last_seen)} UTC
        <br />
        {ru ? 'Последний отчёт агента' : 'Latest health sample'} · {utc(current.readings.at(-1)?.ts)} UTC
      </p>
      <button onClick={() => focus(current.id)}>
        {ru ? 'Открытые оповещения' : 'Open alerts'} · {current.alerts}
        <ArrowUpRight size={14} />
      </button>
    </>
  )
}
