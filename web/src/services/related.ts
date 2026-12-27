import type { Incident, Related } from './types'
import { validCase } from './case-page.ts'

// A newer response explicitly names current references, including an empty
// selection. Only an older server needs the recent-case fallback.
export function relatedCases(
  related: Related | undefined,
  cases: Incident[] | undefined,
  workspace: string,
  service: string,
  event: string,
): Related | undefined {
  if (related === undefined) {
    const issue = cases?.find(
      (item) =>
        validCase(item, workspace, service) &&
        Array.isArray(item.case.event_ids) &&
        item.case.event_ids.includes(event),
    )
    return issue ? { case_ids: [issue.id], total: 1 } : { case_ids: [], total: 0 }
  }
  const ids = related?.case_ids
  if (
    !Array.isArray(ids) ||
    !Number.isSafeInteger(related.total) ||
    related.total < 0 ||
    ids.length !== Math.min(50, related.total) ||
    new Set(ids).size !== ids.length ||
    !ids.every((id) => typeof id === 'string' && /^case-[a-f0-9]{24}$/.test(id))
  )
    return
  return related
}
