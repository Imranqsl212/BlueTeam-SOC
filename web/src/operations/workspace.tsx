import { useEffect, useMemo, useState, useRef } from 'react'
import {
  AccessError,
  request,
  streamHeaders,
  type Alert,
  type Case,
  type EventRecord,
  type State,
} from '../api'
import { priority } from '../overview/model'
import OperationsConsole, { measureWindow } from './index'
import { evidenceHref, parseEvidenceLink } from './evidence'
import { runAuthenticatedSSE, type SSEClientState, type SSEEvent } from './live'
import { projectEvent } from './model'
import { RecordPanel } from './record'
import { cursorPosition, DeliveryWindow, recentEvents } from './window'
import type {
  EndpointStatus,
  DetectionActivity,
  IngestionHealth,
  LiveConnection,
  OperationsEvent,
  OperationsIncident,
  OperationsSnapshot,
} from './model'

type LivePayload = {
  cursor: string
  event: EventRecord
  alerts: Alert[]
  superseded_ids?: string[]
}

type Arrival = { at: number; alerts: number }

export type OperationsWorkspaceProps = {
  ru?: boolean
  state: State
  onOpenCase: (incident: Case, focus?: string, destination?: 'Cases' | 'Rules') => void
  onOpenSearch: () => void
  onRefresh?: (state: State) => void
  onAccessRevoked: () => void
}

const cursorKey = (workspace: string) => 'bluesoc.live.cursor.' + workspace

function savedCursor(workspace: string): string {
  try {
    const value = sessionStorage.getItem(cursorKey(workspace)) || ''
    return cursorPosition(value) !== undefined ? value : ''
  } catch {
    return ''
  }
}

function rememberCursor(workspace: string, cursor: string) {
  try {
    sessionStorage.setItem(cursorKey(workspace), cursor)
  } catch {
    // A blocked session store does not weaken server-side resume or authorization.
  }
}

function forgetCursor(workspace: string) {
  try {
    sessionStorage.removeItem(cursorKey(workspace))
  } catch {
    // Access revocation still clears in-memory state when browser storage is unavailable.
  }
}

function milliseconds(later: string, earlier: string): number | null {
  const normalize = (value: string) => value.replace(/(\.\d{3})\d+(?=Z|[+-]\d\d:\d\d$)/, '$1')
  const end = Date.parse(normalize(later))
  const start = Date.parse(normalize(earlier))
  return Number.isFinite(end) && Number.isFinite(start) ? end - start : null
}

function connectionFromState(state: SSEClientState): LiveConnection {
  switch (state.status) {
    case 'connecting':
    case 'live':
      return { status: state.status, cursor: state.cursor }
    case 'reconnecting':
      return {
        status: 'reconnecting',
        cursor: state.cursor,
        reconnect_attempt: state.attempt,
        retry_at: new Date(Date.now() + state.retry_ms).toISOString(),
        reason: state.reason,
      }
    case 'unauthorized':
      return { status: 'unauthorized', cursor: '' }
    default:
      return { status: 'offline', cursor: state.cursor, reason: state.reason }
  }
}

function parseTelemetry(frame: SSEEvent, workspace: string): LivePayload {
  const payload = JSON.parse(frame.data) as LivePayload
  if (
    frame.event !== 'telemetry' ||
    !frame.id ||
    !payload ||
    payload.cursor !== frame.id ||
    cursorPosition(frame.id) === undefined ||
    !payload.event ||
    payload.event.workspace !== workspace ||
    !payload.event.id ||
    !Array.isArray(payload.alerts) ||
    (payload.superseded_ids !== undefined &&
      (!Array.isArray(payload.superseded_ids) ||
        payload.superseded_ids.some((id) => typeof id !== 'string' || !id)))
  )
    throw new Error('The live stream returned an invalid workspace event.')
  return payload
}

export function OperationsWorkspace(props: OperationsWorkspaceProps) {
  // A language change must preserve the stream, selected event and cursor.
  // Switching the workspace or signed-in actor starts a fresh view.
  return (
    <OperationsSession
      key={JSON.stringify([props.state.workspace, props.state.actor, props.state.role])}
      {...props}
    />
  )
}

function OperationsSession({
  ru = false,
  state,
  onOpenCase,
  onOpenSearch,
  onAccessRevoked,
  onRefresh,
}: OperationsWorkspaceProps) {
  const [endpoints, deviceList] = useState<EndpointStatus[] | null>(null)
  const [fragment, setFragment] = useState(() => location.hash)
  const reference = parseEvidenceLink(fragment)
  const cursorScope =
    state.role === 'local' ? state.workspace : JSON.stringify([state.workspace, state.actor, state.role])
  const [inventoryFailed, markInventoryFailed] = useState(false)
  const previousFocus = useRef<HTMLElement | null>(null)
  const stream = useRef<AbortController | null>(null)
  const revoked = useRef(false)
  useEffect(() => {
    const changed = () => {
      if (document.activeElement instanceof HTMLElement) previousFocus.current = document.activeElement
      setFragment(location.hash)
    }
    window.addEventListener('hashchange', changed)
    return () => window.removeEventListener('hashchange', changed)
  }, [])
  const dismiss = () => {
    try {
      if (location.hash.startsWith('#operations?'))
        history.replaceState(history.state, '', location.pathname + location.search)
    } catch {
      // Browser history restrictions must never prevent clearing evidence.
    }
    setFragment('')
  }
  const closeDetail = () => {
    dismiss()
    previousFocus.current?.focus()
  }
  const revoke = () => {
    if (revoked.current) return
    revoked.current = true
    stream.current?.abort()
    forgetCursor(cursorScope)
    dismiss()
    deviceList(null)
    setEvents([])
    setLiveAlerts([])
    setArrivals([])
    setHealth(undefined)
    setConnection({ status: 'unauthorized', cursor: '' })
    onAccessRevoked()
  }
  const fleet = state.workspace === state.fleet_workspace
  useEffect(() => {
    if (!fleet) return
    let timer: ReturnType<typeof setTimeout>
    const controller = new AbortController()
    async function devices() {
      try {
        const data = await request<{
          workspace: string
          devices: { id: string; alias: string; os: string; last_seen: string; status: string }[]
        }>('/fleet', undefined, 'GET', {}, controller.signal)
        if (data.workspace !== state.workspace) throw new Error('Unexpected Fleet workspace')
        if (!controller.signal.aborted)
          deviceList(data.devices.map((d) => ({ ...d, name: d.alias, source: state.source })))
      } catch (e) {
        if (controller.signal.aborted) return
        if (e instanceof AccessError) {
          revoke()
          return
        }
        deviceList(null)
        markInventoryFailed(true)
      }
      if (!controller.signal.aborted) timer = setTimeout(devices, 5000)
    }
    void devices()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [fleet, state.workspace])
  const [health, setHealth] = useState<IngestionHealth>()
  const [connection, setConnection] = useState<LiveConnection>({ status: 'connecting' })
  const [events, setEvents] = useState<OperationsEvent[]>([])
  const [liveAlerts, setLiveAlerts] = useState<Alert[]>([])
  const [arrivals, setArrivals] = useState<Arrival[]>([])
  const [observedAt, setObservedAt] = useState(() => new Date().toISOString())
  const [startedAt, setStartedAt] = useState(() => Date.now())
  const [failed, setError] = useState(false)
  const [measuredAt, measure] = useState(() => Date.now())
  useEffect(() => {
    if (connection.status !== 'live') return
    const tick = setInterval(() => {
      const now = Date.now()
      measure(now)
      setArrivals((items) =>
        items.length && items[0].at < now - 60000
          ? items.filter((item) => item.at >= now - 60000)
          : items,
      )
    }, 1000)
    return () => clearInterval(tick)
  }, [connection.status])

  const [attempt, retry] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    let active = true
    const { signal } = controller
    stream.current = controller
    let delivery: DeliveryWindow
    let healthRefresh: ReturnType<typeof setTimeout> | undefined
    let refreshing = false
    let dirty = false
    let failures = 0

    // Send small best-effort read receipts without waiting on the stream.
    // No payload, header or acknowledgement of a service notice is sent.
    const readFrames = new Map<string, Set<string>>()
    let flushReads: number | undefined
    const observed = (event: EventRecord, cursor: string) => {
      if (event.source !== 'service-journal' || !state.workspace.startsWith('svc-')) return
      const pending = readFrames.get(event.host) || new Set<string>()
      if (pending.size >= 100) pending.delete(pending.values().next().value!)
      pending.add(cursor)
      readFrames.set(event.host, pending)
      scheduleReads()
    }
    const scheduleReads = () => {
      if (signal.aborted || !readFrames.size || flushReads !== undefined) return
      flushReads = window.setTimeout(async () => {
        const batch = Array.from(readFrames)
        readFrames.clear()
        for (const [service, cursors] of batch) {
          if (signal.aborted || streamHeaders()['X-Workspace'] !== state.workspace) return
          try {
            await request(
              '/services/' + encodeURIComponent(service) + '/trace/read',
              { cursors: [...cursors] },
              'POST',
              {},
              signal,
            )
          } catch (error) {
            if (!signal.aborted && error instanceof AccessError) {
              revoke()
              return
            }
          }
        }
        flushReads = undefined
        scheduleReads()
      }, 200)
    }

    // Throttle instead of waiting for a quiet period. A busy stream must
    // still publish updated incidents, without overlapping state requests.
    const refreshHealth = () => {
      if (signal.aborted) return
      dirty = true
      if (refreshing || healthRefresh !== undefined) return
      healthRefresh = setTimeout(
        async () => {
          healthRefresh = undefined
          if (signal.aborted) return
          refreshing = true
          dirty = false
          try {
            const fresh = await request<IngestionHealth>(
              '/ingestion/health',
              undefined,
              'GET',
              {},
              signal,
            )
            if (signal.aborted) return
            if (fresh.workspace !== state.workspace) return revoke()
            if (delivery.reconcile(fresh.cursor)) setHealth(fresh)
            else dirty = true
            if (onRefresh) {
              const latest = await request<State>('/state', undefined, 'GET', {}, signal)
              if (signal.aborted) return
              if (
                latest.workspace !== state.workspace ||
                latest.actor !== state.actor ||
                latest.role !== state.role
              )
                return revoke()
              onRefresh(latest)
              const loaded = new Set(latest.cases.flatMap((c) => c.alerts.map((a) => a.id)))
              for (const c of latest.superseded_cases || [])
                for (const alert of c.alerts) loaded.add(alert.id)
              setLiveAlerts((current) => current.filter((a) => !loaded.has(a.id)))
            }
            failures = 0
          } catch (cause) {
            if (signal.aborted) return
            if (cause instanceof AccessError) return revoke()
            if (++failures < 5) dirty = true
          } finally {
            refreshing = false
            if (dirty) refreshHealth()
          }
        },
        Math.min(5000, 400 * 2 ** failures),
      )
    }

    setHealth(undefined)
    setConnection({ status: 'connecting', cursor: savedCursor(cursorScope) })
    setEvents([])
    setLiveAlerts([])
    setArrivals([])
    setError(false)
    setStartedAt(Date.now())
    setObservedAt(new Date().toISOString())

    void request<IngestionHealth>('/ingestion/health?recent=50', undefined, 'GET', {}, signal)
      .then(async (data) => {
        if (signal.aborted) return
        if (data.workspace !== state.workspace) return revoke()
        const cursor = savedCursor(cursorScope) || data.cursor
        delivery = new DeliveryWindow(data, cursor)
        setEvents(recentEvents(data))
        const { recent, ...initial } = data
        setHealth(initial)
        rememberCursor(cursorScope, cursor)
        setConnection({ status: 'connecting', cursor })
        if (
          data.event_count !== state.count ||
          data.alert_count !== state.cases.reduce((sum, c) => sum + c.alerts.length, 0)
        )
          refreshHealth()
        const result = await runAuthenticatedSSE({
          url: '/api/v1/live',
          headers: streamHeaders,
          initialCursor: cursor,
          signal: controller.signal,
          onState(next) {
            if (!active || controller.signal.aborted) return
            if (next.status === 'live') {
              const start = Date.now()
              setStartedAt(start)
              measure(start)
              setArrivals([])
            }
            const mapped = connectionFromState(next)
            setConnection(mapped)
            if (next.status === 'unauthorized') revoke()
          },
          async onEvent(frame) {
            if (!active || controller.signal.aborted) return
            const payload = parseTelemetry(frame, state.workspace)
            observed(payload.event, frame.id)
            const at = Date.now()
            const row = projectEvent(payload.event, state.workspace, at)
            const progress = delivery.advance(frame.id)
            if (progress === 'duplicate') return
            rememberCursor(cursorScope, frame.id)
            setConnection({ status: 'live', cursor: frame.id })
            // A backfill can retire an alert even during catch-up. Remove pending
            // alerts immediately and reconcile persisted totals with the server.
            const retired = payload.superseded_ids?.length ? new Set(payload.superseded_ids) : undefined
            if (retired) {
              setLiveAlerts((current) => current.filter((alert) => !retired.has(alert.id)))
              refreshHealth()
            }
            // Catch-up may replay positions already inside the initial list.
            // Preserve receipt order and the newest health snapshot.
            if (progress === 'snapshot') return
            const newAlerts = payload.alerts.filter((alert) => alert.id && !retired?.has(alert.id))
            measure(at)
            setObservedAt(new Date(at).toISOString())
            setEvents((current) =>
              [row, ...current.filter((event) => event.id !== row.id)].slice(0, 100),
            )
            if (newAlerts.length) setLiveAlerts((current) => [...current, ...newAlerts])
            setArrivals((current) => [
              ...current.filter((arrival) => arrival.at >= at - 60_000),
              { at, alerts: newAlerts.length },
            ])
            if (progress === 'counted') return
            setHealth((current) =>
              current
                ? {
                    ...current,
                    event_count: current.event_count + 1,
                    alert_count: current.alert_count + newAlerts.length,
                    cursor: frame.id,
                    last_event: payload.event.ts,
                    last_observed: payload.event.observed,
                    last_ingested: payload.event.ingested,
                    transport_latency_ms: milliseconds(payload.event.ingested, payload.event.observed),
                    event_delay_ms: row.delay_ms,
                    commit_count: null,
                    source_lines: null,
                    last_commit: null,
                    last_summary: null,
                    source_snapshot_stale: true,
                  }
                : current,
            )
            refreshHealth()
          },
        })
        if (!active || signal.aborted) return
        if (result.reason === 'unauthorized') {
          revoke()
        } else if (result.reason === 'stale-cursor') {
          setConnection({
            status: 'offline',
            cursor: result.cursor,
            requires_resync: true,
            reason: result.reason,
          })
        } else if (result.reason !== 'cancelled') {
          setConnection({
            status: 'offline',
            cursor: result.cursor,
            reason: result.reason,
          })
        }
      })
      .catch((cause) => {
        if (!active || controller.signal.aborted) return
        if (cause instanceof AccessError) revoke()
        else setError(true)
      })
    return () => {
      active = false
      clearTimeout(healthRefresh)
      clearTimeout(flushReads)
      controller.abort()
    }
  }, [state.workspace, attempt])

  const incidents = useMemo<OperationsIncident[]>(
    () =>
      state.cases.map((incident) => ({
        id: incident.id,
        host: incident.host,
        started_at: incident.start,
        alert_count: incident.alerts.length,
        disposition: incident.disposition,
        owner: incident.owner,
      })),
    [state.cases],
  )
  const allAlerts = useMemo(() => {
    const unique = new Map<string, Alert>()
    for (const alert of state.cases.flatMap((incident) => incident.alerts)) unique.set(alert.id, alert)
    for (const alert of liveAlerts) unique.set(alert.id, alert)
    return [...unique.values()]
  }, [state.cases, liveAlerts])
  const detections = useMemo<DetectionActivity[]>(() => {
    const byRule = new Map<string, DetectionActivity>()
    for (const alert of allAlerts) {
      const revision = alert.rule_digest ?? alert.revision
      const key = alert.rule_id + ':' + revision
      const current = byRule.get(key)
      byRule.set(key, {
        rule_id: alert.rule_id,
        revision,
        alert_count: (current?.alert_count || 0) + 1,
      })
    }
    return [...byRule.values()].sort(
      (a, b) => a.rule_id.localeCompare(b.rule_id) || a.revision.localeCompare(b.revision),
    )
  }, [allAlerts])
  const throughput = useMemo(
    () => (connection.status === 'live' ? measureWindow(arrivals, startedAt, measuredAt) : null),
    [arrivals, connection.status, measuredAt, startedAt],
  )
  const snapshot = useMemo<OperationsSnapshot | undefined>(
    () =>
      health
        ? {
            observed_at: connection.status === 'live' ? new Date(measuredAt).toISOString() : observedAt,
            health,
            connection,
            throughput,
            latest_events: events,
            alert_distribution: fleet
              ? ['high', 'medium', 'low', 'unweighted']
                  .map((severity) => ({
                    severity,
                    count: allAlerts.filter((a) => priority(a.weight) === severity).length,
                  }))
                  .filter((v) => v.count)
              : null,
            source_health: null,
            endpoints,
            endpoint_state: !fleet
              ? 'outside-fleet'
              : endpoints
                ? undefined
                : inventoryFailed
                  ? 'unavailable'
                  : 'loading',
            incidents,
            detections,
          }
        : undefined,
    [
      connection,
      detections,
      events,
      health,
      incidents,
      observedAt,
      measuredAt,
      inventoryFailed,
      throughput,
      endpoints,
      allAlerts,
      fleet,
    ],
  )

  const incidentFor = (eventID: string) =>
    state.cases.find((c) => c.alerts.some((a) => a.event_id === eventID)) ||
    state.cases.find((c) => c.event_ids.includes(eventID))
  const openEvent = (eventID: string) => {
    const incident = incidentFor(eventID)
    const hash = events.find((e) => e.id === eventID)?.hash
    if (incident) {
      dismiss()
      onOpenCase(incident, eventID)
    } else if (fleet && hash)
      location.hash = evidenceHref({ workspace: state.workspace, event: eventID, hash })
    else onOpenSearch()
  }
  const openDetection = (ruleID: string, revision: string) => {
    const incident = state.cases.find((candidate) =>
      candidate.alerts.some(
        (alert) => alert.rule_id === ruleID && (alert.rule_digest ?? alert.revision) === revision,
      ),
    )
    if (incident)
      onOpenCase(
        incident,
        undefined,
        incident.alerts[0]?.revision === 'A' && ['local', 'admin', 'analyst'].includes(state.role)
          ? 'Rules'
          : 'Cases',
      )
    else onOpenSearch()
  }
  const resynchronize = () => {
    if (!health) return
    rememberCursor(cursorScope, health.cursor)
    setEvents([])
    setLiveAlerts([])
    setArrivals([])
    retry((value) => value + 1)
  }

  if (connection.status === 'unauthorized')
    return (
      <p className="ops" role="alert">
        {ru ? 'Доступ к пространству отозван.' : 'Workspace access revoked.'}
      </p>
    )
  return (
    <>
      {reference && reference.workspace === state.workspace ? (
        <RecordPanel
          key={fragment}
          reference={reference}
          ru={ru}
          close={closeDetail}
          incident={incidentFor(reference.event)}
          revoke={revoke}
          open={onOpenCase}
        />
      ) : (
        fragment.startsWith('#operations?') && (
          <p role="alert" className="sheet">
            {ru
              ? 'Ссылка недействительна или относится к другому пространству.'
              : 'This link is invalid or belongs to a different workspace.'}{' '}
            <button type="button" onClick={closeDetail}>
              {ru ? 'Закрыть' : 'Dismiss'}
            </button>
          </p>
        )
      )}
      <OperationsConsole
        snapshot={snapshot}
        ru={ru}
        onOpenSearch={onOpenSearch}
        loading={!snapshot && !failed}
        error={
          failed
            ? ru
              ? 'Не удалось загрузить данные пространства. Проверьте соединение и повторите попытку.'
              : 'Could not load the workspace snapshot. Check the connection and retry.'
            : ''
        }
        onRetry={() => retry((value) => value + 1)}
        onSelectEvent={openEvent}
        onOpenIncident={(incidentID) => {
          const incident = state.cases.find((candidate) => candidate.id === incidentID)
          if (incident) onOpenCase(incident)
        }}
        onOpenDetection={openDetection}
        onResynchronize={resynchronize}
      />
    </>
  )
}
