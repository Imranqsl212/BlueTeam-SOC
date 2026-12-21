import type { EventRecord, View } from '../api'

export const clockPattern = String.raw`(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]{1,9})?`

// The server supplies UTC RFC3339Nano. JS Date would silently merge events
// in the same millisecond. Pad only for comparisons and keep exact cutoffs.
function key(iso: string) {
  return iso.slice(0, 19) + iso.slice(20, -1).padEnd(9, '0')
}

export function timestamps(events: { ts: string }[]) {
  const byTime = new Map<string, string>()
  for (const { ts } of events) {
    const instant = key(ts)
    const prior = byTime.get(instant)
    if (!prior || ts.length < prior.length) byTime.set(instant, ts)
  }
  return Array.from(byTime.keys())
    .sort()
    .map((t) => byTime.get(t)!)
}

// A correlation can cite an earlier UTC day outside its grouping bucket.
// Keep the selected calendar day separate from fractional seconds.
export function parseClock(time: string, day: string) {
  if (!new RegExp('^' + clockPattern + '$').test(time)) return null
  const date = day.slice(0, 10)
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return null
  const midnight = Date.parse(date + 'T00:00:00Z')
  if (!Number.isFinite(midnight) || new Date(midnight).toISOString().slice(0, 10) !== date) return null
  return date + 'T' + time + 'Z'
}

export function position(times: string[], until: string) {
  const first = times[0],
    last = times.at(-1)!
  const now = until || last
  const k = key(now)
  let before: string | undefined
  for (const time of times) {
    if (key(time) >= k) break
    before = time
  }
  const after = times.find((t) => key(t) > k)
  // Use elapsed seconds for the slider. Step buttons move between distinct
  // event instants, including multiple instants in the same second.
  const second = (ts: string) => Date.parse(ts.slice(0, 19) + 'Z') / 1000
  const start = second(first)
  const span = Math.max(1, second(last) - start)
  const offset = k >= key(last) ? span : Math.max(0, second(now) - start)
  const atOffset = (n: number) =>
    n <= 0 ? first : n >= span ? '' : new Date((start + n) * 1000).toISOString().replace('.000Z', 'Z')
  const cutoff = (ts: string) => (!ts || key(ts) >= key(last) ? '' : ts)
  return { first, now, before, after, span, offset, atOffset, cutoff }
}

type Node = View['nodes'][number]
type Row = { node: Node; depth: number; parent?: Node; reason?: string }

function sameScope(a: EventRecord, b: EventRecord) {
  return (
    a.workspace === b.workspace &&
    a.host === b.host &&
    a.source === b.source &&
    a.user === b.user &&
    a.attrs?.device_id === b.attrs?.device_id
  )
}

// Reconcile all references against the same snapshot. The drawer, finding
// links and graph must never disagree about the scope or direction of a link.
export function visibleSnapshot(view: View): View {
  const seen = new Set<string>()
  const duplicates = new Set<string>()
  for (const e of view.events) {
    if (seen.has(e.id)) duplicates.add(e.id)
    seen.add(e.id)
  }
  const events = duplicates.size ? view.events.filter((e) => !duplicates.has(e.id)) : view.events
  const visible = new Map(events.map((e, i) => [e.id, { e, i }]))
  function citedTogether(primary: string, ids: string[] = []) {
    const root = visible.get(primary)
    return (
      !!root &&
      ids.every((id) => {
        const next = visible.get(id)
        return !!next && sameScope(root.e, next.e)
      })
    )
  }
  const alerts = (view.alerts ?? []).filter((a) => citedTogether(a.event_id, a.evidence_ids))
  const findings = (view.findings ?? []).filter(
    (f) => f.event_ids.length && citedTogether(f.event_ids[0], f.event_ids),
  )
  const nodes = new Map(
    view.nodes
      .filter((n) => {
        const row = visible.get(n.event_id)
        return !!row && row.e.kind === n.kind
      })
      .map((n) => [n.id, n]),
  )
  const incoming = new Map<string, View['edges'][number]>()
  const ambiguous = new Set<string>()
  for (const edge of view.edges) {
    const child = nodes.get(edge.to)
    const parent = nodes.get(edge.from)
    if (!child || child.event_id !== edge.event_id || !parent) continue
    const from = visible.get(parent.event_id)!
    const to = visible.get(child.event_id)!
    // A stale relationship must never combine two scopes or create a cycle.
    if (from.i >= to.i || !sameScope(from.e, to.e)) continue
    if (
      parent.kind &&
      (parent.kind !== 'process_start' ||
        !from.e.proc ||
        from.e.proc !== (child.kind === 'process_start' ? to.e.parent : to.e.proc))
    )
      continue
    const prior = incoming.get(child.id)
    if (prior && prior.from !== edge.from) ambiguous.add(child.id)
    incoming.set(child.id, edge)
  }
  for (const id of ambiguous) incoming.delete(id)
  return { events, alerts, findings, nodes: [...nodes.values()], edges: [...incoming.values()] }
}

// Iterative traversal also works for deep process chains without recursing
// through untrusted telemetry.
export function treeRows(view: View) {
  return snapshotRows(visibleSnapshot(view))
}

export function snapshotRows(snapshot: View) {
  const nodes = new Map(snapshot.nodes.map((n) => [n.id, n]))
  const incoming = new Map(snapshot.edges.map((edge) => [edge.to, edge]))
  const children = new Map<string, Node[]>()
  for (const edge of incoming.values()) {
    const child = nodes.get(edge.to)!
    const list = children.get(edge.from) ?? []
    list.push(child)
    children.set(edge.from, list)
  }
  const stack: Row[] = []
  for (const node of nodes.values()) if (!incoming.has(node.id)) stack.push({ node, depth: 0 })
  stack.reverse()
  const rows: Row[] = []
  const seen = new Set<string>()
  while (stack.length) {
    const row = stack.pop()!
    if (seen.has(row.node.id)) continue
    seen.add(row.node.id)
    rows.push(row)
    const list = children.get(row.node.id) ?? []
    for (let i = list.length - 1; i >= 0; i--) {
      const node = list[i]
      stack.push({ node, depth: row.depth + 1, parent: row.node, reason: incoming.get(node.id)?.reason })
    }
  }
  return rows
}
