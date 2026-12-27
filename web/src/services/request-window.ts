import type { EventRecord } from '../api'
import type { Range, Service } from './types'
import { inScope } from './model.ts'
import { preciseUTC, recordInstant } from './snapshot-time.ts'

// The server allows this much clock skew between two trusted observations.
// A window is a search aid only. It does not establish a unique pair.
const clockGap = 5n * 60n * 1000000000n
const earliest = recordInstant('0001-01-01T00:00:00Z')!
const latest = recordInstant('9999-12-31T23:59:59.999999999Z')!

export function nearbyRequestWindow(
  event: EventRecord,
  workspace: string,
  service: Service,
  active?: Range,
): Range | undefined {
  if (event.kind !== 'http_request' || !inScope(event, workspace, service)) return
  const { source_id, request_id, resource, reader } = event.attrs
  if (typeof request_id !== 'string' || !/^[0-9a-f]{32}$/.test(request_id)) return
  const source = service.sources?.find((s) => s.id === source_id)
  if (
    !source ||
    source.mode !== 'import' ||
    !source.trusted_request_id ||
    (source.format !== 'nginx' && source.format !== 'app') ||
    resource !== source.resource ||
    reader !== source.format + '/1' ||
    source.version !== reader
  )
    return
  const at = recordInstant(event.ts)
  if (at === undefined) return
  const from = at - clockGap < earliest ? earliest : at - clockGap
  const to = at + clockGap > latest ? latest : at + clockGap
  const start = recordInstant(active?.from)
  const end = recordInstant(active?.to)
  if (start !== undefined && end !== undefined && start <= from && end >= to) return
  return { from: preciseUTC(from), to: preciseUTC(to) }
}
