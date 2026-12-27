import type { Incident } from './types'
import type { ActionLog, Report, ReportDelivery } from './protection'
import { validCase } from './case-page.ts'
import { reportScope } from './report-model.ts'
import { instant } from './snapshot-time.ts'

export type TimelineRow = { at: string } & (
  | { kind: 'signal' | 'evidence' | 'assessment' }
  | { kind: 'action'; entry: ActionLog }
  | { kind: 'queued' | 'accepted' | 'acknowledged'; receipt: ReportDelivery }
)

// The report endpoint returns a redacted case snapshot. A later case
// revision or another tenant's response must not decorate the open case.
export function timeline(
  report: Report,
  issue: Incident,
  workspace: string,
  service: string,
  environment: string,
) {
  const item = report?.incident
  if (
    !validCase(issue, workspace, service) ||
    !item ||
    !reportScope(report, workspace, service, environment, issue.id) ||
    item.version !== issue.case.version ||
    item.status !== issue.status ||
    item.rule !== issue.rule ||
    item.disposition !== issue.case.disposition ||
    item.started_at !== issue.started_at ||
    item.updated_at !== issue.updated_at ||
    instant(report.generated_at) === undefined
  )
    return
  const evidence = item.evidence_ids || []
  const expected = issue.case.event_ids || []
  if (
    !Array.isArray(evidence) ||
    evidence.length !== expected.length ||
    evidence.some((id, i) => id !== expected[i])
  )
    return

  // Keep source times and receipt times separate. UTC timestamps can be
  // nanoseconds apart even when the human-readable date looks identical.
  const rows: TimelineRow[] = []
  for (const receipt of report.deliveries || []) {
    if (
      (receipt.kind !== 'incident' && receipt.kind !== 'recovery') ||
      (receipt.status === 'accepted') !== !!receipt.accepted_at ||
      (!!receipt.acknowledged_at && !receipt.accepted_at)
    )
      return
    if (receipt.acknowledged_at)
      rows.push({ kind: 'acknowledged', at: receipt.acknowledged_at, receipt })
    if (receipt.accepted_at) rows.push({ kind: 'accepted', at: receipt.accepted_at, receipt })
    rows.push({ kind: 'queued', at: receipt.created_at, receipt })
  }
  const history = report.history || []
  for (const entry of history) rows.push({ kind: 'action', at: entry.at, entry })
  if (
    !history.some(
      (entry) =>
        entry.at === issue.updated_at &&
        ['opened', 'updated', 'corrected', 'recovered'].includes(entry.action),
    )
  )
    rows.push({ kind: 'assessment', at: issue.updated_at })
  if (issue.evidence_at && issue.evidence_at !== issue.started_at)
    rows.push({ kind: 'evidence', at: issue.evidence_at })
  rows.push({ kind: 'signal', at: issue.started_at })
  const ordered: { row: TimelineRow; time: bigint }[] = []
  for (const row of rows) {
    const time = instant(row.at)
    if (time === undefined) return
    ordered.push({ row, time })
  }
  ordered.sort((a, b) => (a.time > b.time ? -1 : a.time < b.time ? 1 : 0))
  return ordered.map((x) => x.row)
}
