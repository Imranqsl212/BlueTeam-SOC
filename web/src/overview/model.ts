import type { Alert, Case, State } from '../api'

export const panels = ['timeline', 'priority', 'alerts', 'assets', 'telemetry', 'endpoints'] as const
export type Panel = (typeof panels)[number]
export type Layout = { order: Panel[]; hidden: Panel[] }
export const defaultLayout: Layout = { order: [...panels], hidden: [] }

// Persist panel IDs only. Filters, device names, evidence and accounts stay in memory.
export function parseLayout(raw: string | null): Layout {
  try {
    const { order, hidden } = JSON.parse(raw || '{}')
    if (
      Array.isArray(order) &&
      order.length === panels.length &&
      panels.every((p) => order.includes(p)) &&
      Array.isArray(hidden) &&
      hidden.length < panels.length &&
      hidden.every((p) => panels.includes(p)) &&
      hidden.length === new Set(hidden).size
    )
      return { order, hidden }
  } catch {
    /* Fall through to a usable view. */
  }
  return defaultLayout
}

export const bands = ['high', 'medium', 'low', 'unweighted'] as const
export type Band = (typeof bands)[number]
export type Row = {
  incident: Case
  alert: Alert
  asset: string
  band: Band
  start: number
}
export type Asset = {
  id: string
  host: string
  alerts: number
  risk: number | null
  cases: Set<string>
}
export type Period = { start: number; end: number }
export type Filters = { text: string; status: string; asset: string; band: Band | ''; period?: Period }
export const clearFilters: Filters = { text: '', status: '', asset: '', band: '' }

export function priority(weight?: number): Band {
  if (!weight || !Number.isSafeInteger(weight) || weight < 0) return 'unweighted'
  return weight >= 30 ? 'high' : weight >= 20 ? 'medium' : 'low'
}

function active(c: Case) {
  return c.disposition !== 'closed' && c.disposition !== 'benign'
}

export function rowsFor(state: Pick<State, 'workspace' | 'cases' | 'fleet_workspace' | 'team_live'>) {
  // A second Team UI reads the same authenticated evidence but has no
  // receiver of its own. Re-enrollment may reuse the alias with a new ID.
  const deviceBound = state.team_live || state.fleet_workspace === state.workspace
  return state.cases
    .filter((c) => c.workspace === state.workspace)
    .flatMap((incident) =>
      incident.alerts.map((alert) => ({
        incident,
        alert,
        start: Date.parse(incident.start),
        band: priority(alert.weight),
        asset:
          deviceBound && incident.source === 'authenticated-endpoint'
            ? alert.event_id.split(':', 1)[0]
            : JSON.stringify([incident.source, incident.host]),
      })),
    )
}

export function summarize(rows: Row[], filters: Filters) {
  const text = filters.text.trim().toLowerCase()
  const matches = rows.filter(({ asset, incident, alert }) => {
    if (filters.asset && asset !== filters.asset) return false
    if (
      filters.status === 'active'
        ? !active(incident)
        : filters.status && incident.disposition !== filters.status
    )
      return false
    return (
      !text ||
      [incident.host, incident.id, alert.rule_id, alert.event_id].some((v) =>
        v.toLowerCase().includes(text),
      )
    )
  })
  const counts = { high: 0, medium: 0, low: 0, unweighted: 0 }
  const filtered: Row[] = []
  const assets = new Map<string, Asset>()
  const incidents = new Set<string>()
  for (const row of matches) {
    const { incident, alert, band, asset, start } = row
    if (filters.period && !(start >= filters.period.start && start < filters.period.end)) continue
    counts[band]++
    if (filters.band && band !== filters.band) continue
    filtered.push(row)
    incidents.add(incident.id)
    const host: Asset = assets.get(asset) || {
      id: asset,
      host: incident.host,
      alerts: 0,
      cases: new Set(),
      risk: null,
    }
    host.alerts++
    host.cases.add(incident.id)
    if (active(incident) && band !== 'unweighted' && alert.weight !== undefined)
      host.risk = Math.min(100, (host.risk ?? 0) + alert.weight)
    assets.set(asset, host)
  }
  return {
    matches,
    counts,
    alerts: filtered.sort((a, b) => (b.alert.weight || 0) - (a.alert.weight || 0) || b.start - a.start),
    incidents: incidents.size,
    assets: [...assets.values()].sort(
      (a, b) => (b.risk ?? -1) - (a.risk ?? -1) || b.alerts - a.alerts || a.host.localeCompare(b.host),
    ),
  }
}

// Cases use fixed UTC windows. Alert timestamps are unavailable in /state.
export function timeline(rows: Row[], minutes: number) {
  let first = Infinity
  let last = -Infinity
  for (const { start } of rows) {
    if (!Number.isFinite(start)) continue
    first = Math.min(first, start)
    last = Math.max(last, start)
  }
  if (!Number.isFinite(last)) return []
  const step = Math.max(1, minutes) * 60_000
  const width = Math.max(1, Math.ceil((last - first + step) / (16 * step))) * step
  const bins = Array.from({ length: Math.floor((last - first) / width) + 1 }, (_, index) => ({
    start: first + index * width,
    end: first + (index + 1) * width,
    total: 0,
    high: 0,
    medium: 0,
    low: 0,
    unweighted: 0,
  }))
  for (const row of rows) {
    const bin = bins[Math.floor((row.start - first) / width)]
    if (bin) {
      bin.total++
      bin[row.band]++
    }
  }
  return bins
}

export function related(incident: Case, cases: Case[]) {
  const events = new Set(incident.event_ids)
  return cases
    .flatMap((c) => {
      if (c.workspace !== incident.workspace || c.id === incident.id) return []
      const shared = c.event_ids.filter((id) => events.has(id))
      return shared.length ? [{ incident: c, shared }] : []
    })
    .sort((a, b) => b.shared.length - a.shared.length)
}
