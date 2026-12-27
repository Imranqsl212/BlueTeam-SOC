// Parse a read-only selection once for both workspace login and the service
// console. The server still checks each workspace, service and record.
const slug = /^[a-z][a-z0-9_-]{0,39}$/
export const serviceEventID = /^[0-9a-f]{32}:svc-[0-9a-f]{64}$/

export function serviceSelection(fragment: string) {
  const prefix = '#services?'
  if (!fragment.startsWith(prefix) || fragment.length > 512) return
  const params = new URLSearchParams(fragment.slice(prefix.length))
  for (const key of params.keys()) {
    if (!['workspace', 'service', 'case', 'event'].includes(key) || params.getAll(key).length !== 1)
      return
  }
  const workspace = params.get('workspace')
  const service = params.get('service')
  const incident = params.get('case')
  const event = params.get('event')
  if (workspace !== null && (!workspace.startsWith('svc-') || !slug.test(workspace.slice(4)))) return
  if (service !== null && !slug.test(service)) return
  if (incident !== null && (!service || !/^case-[a-f0-9]{24}$/.test(incident))) return
  if (event !== null && (!workspace || !service || incident !== null || !serviceEventID.test(event)))
    return
  return { workspace, service, incident, event }
}

export function serviceWorkspace(fragment: string): string | undefined {
  return serviceSelection(fragment)?.workspace || undefined
}
