import type { CasePage, CaseQuery, Incident } from './types'
import { servicePath } from './model.ts'

export const allCases: CaseQuery = { state: 'all', scope: 'all', cursors: [] }

export function casesPath(service: string, query: CaseQuery, event?: string) {
  const args = new URLSearchParams({ state: query.state, scope: query.scope })
  if (event) args.set('event_id', event)
  const cursor = query.cursors.at(-1)
  if (cursor) args.set('cursor', cursor)
  return servicePath(service) + '/cases?' + args
}

export function validCase(item: Incident | undefined, workspace: string, service: string) {
  return (
    !!item &&
    item.service === service &&
    /^case-[a-f0-9]{24}$/.test(item.id) &&
    item.case?.id === item.id &&
    item.case.workspace === workspace &&
    item.case.host === service
  )
}

export function pageMatches(
  page: CasePage,
  query: CaseQuery,
  workspace: string,
  service: string,
  event?: string,
) {
  const cases = page?.cases
  if (
    !Array.isArray(cases) ||
    cases.length > 50 ||
    !Number.isSafeInteger(page.total) ||
    page.total < cases.length
  )
    return false
  if (
    page.next !== undefined &&
    (typeof page.next !== 'string' || page.next.length > 256 || query.cursors.includes(page.next))
  )
    return false
  if (page.next && (!cases.length || cases.length >= page.total)) return false
  if (
    !cases.every(
      (item) =>
        validCase(item, workspace, service) &&
        (!event || (Array.isArray(item.case.event_ids) && item.case.event_ids.includes(event))) &&
        (query.state === 'all' || item.status === 'open') &&
        (query.scope === 'all' || !!item.example === (query.scope === 'training')),
    )
  )
    return false
  return new Set(cases.map((item) => item.id)).size === cases.length
}

export function anotherPage(query: CaseQuery, next?: string) {
  return { ...query, cursors: next ? [...query.cursors, next] : query.cursors.slice(0, -1) }
}
