import type { Service, ServiceInput, SourceInput, Source } from './types'

export const sourceLimit = 32

export function validFileLabel(value: unknown): value is string {
  return typeof value === 'string' && /^[a-z][a-z0-9_-]{0,39}$/.test(value)
}

type ApprovedInput = SourceInput & { confirm_local_check?: true; confirm_file_label?: string }

// Revocation leaves the original ID reserved to protect retained history.
export function slots(service?: Service) {
  return Math.max(0, sourceLimit - (service?.sources?.length || 0))
}

export function definition({
  id,
  name,
  domain,
  owner,
  environment,
  routes,
}: ServiceInput): ServiceInput {
  return { id, name, domain, owner, environment, routes: [...routes] }
}

export function sameService(expected: ServiceInput, actual?: ServiceInput) {
  return (
    !!actual &&
    actual.id === expected.id &&
    actual.name === expected.name &&
    actual.domain === expected.domain &&
    actual.owner === expected.owner &&
    actual.environment === expected.environment &&
    Array.isArray(actual.routes) &&
    actual.routes.length === expected.routes.length &&
    expected.routes.every((route, index) => actual.routes[index] === route)
  )
}

export function sourceItems(
  sources: SourceInput[],
  labels: ReadonlyMap<string, string> = new Map(),
): ApprovedInput[] {
  return sources.map((item): ApprovedInput => {
    const label = labels.get(item.id)
    if (label !== undefined) {
      if (item.mode !== 'live' || item.format !== 'linux' || !validFileLabel(label))
        throw new Error('Invalid file check registration')
      return { ...item, confirm_file_label: label }
    }
    return item.format === 'availability' ? { ...item, confirm_local_check: true } : item
  })
}

export type ConnectionReceipt = ServiceInput & { sources: Source[] }

// A receipt covers only the requested IDs. Keep the selection order and
// resolve registrations by ID, independently of subsequent catalog order.
export function connected(service: ServiceInput, sources: ApprovedInput[], result?: ConnectionReceipt) {
  if (
    !result ||
    !sameService(service, result) ||
    !Array.isArray(result.sources) ||
    result.sources.length > sourceLimit ||
    result.sources.length !== sources.length ||
    !sources.length ||
    new Set(sources.map((s) => s.id)).size !== sources.length
  )
    return false
  return sources.every((item) => {
    const matches = result.sources.filter((row) => row?.id === item.id)
    const row = matches[0]
    return (
      matches.length === 1 &&
      row.status === 'waiting' &&
      row.file_label === item.confirm_file_label &&
      row.mode === item.mode &&
      row.format === item.format &&
      row.resource === item.resource &&
      row.trusted_request_id === item.trusted_request_id
    )
  })
}
