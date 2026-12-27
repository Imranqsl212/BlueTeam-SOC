import { reviewedPoint } from './import.ts'
import { preciseUTC } from './snapshot-time.ts'
import type { SourceInput } from './types'

export type ImportReceipt = {
  accepted: number
  duplicates: number
  invalid: number
  conflicts: number
  issues?: { line: number; kind: string }[]
}

export type FilePeriod = { from: string; to: string; source_id: string; kind?: string }

// This is the exact page sent after local review. The receipt has a bounded
// issue list and no per-row success IDs. Offer a time window only if we can
// identify and exclude every rejected line, including conflicts.
function excludedLines(size: number, receipt: ImportReceipt) {
  const { accepted, duplicates, invalid, conflicts, issues = [] } = receipt
  if (
    ![accepted, duplicates, invalid, conflicts].every((n) => Number.isSafeInteger(n) && n >= 0) ||
    accepted + duplicates === 0 ||
    accepted + duplicates + invalid + conflicts !== size ||
    !Array.isArray(issues) ||
    issues.length !== invalid + conflicts
  )
    return
  const rejected = new Set<number>()
  let errors = 0
  for (const row of issues) {
    if (!row || !Number.isInteger(row.line) || row.line < 1 || row.line > size || rejected.has(row.line))
      return
    if (row.kind === 'invalid') errors++
    else if (row.kind !== 'conflict') return
    rejected.add(row.line)
  }
  if (errors === invalid) return rejected
}

export function importPeriod(
  source: SourceInput,
  data: string,
  receipt: ImportReceipt,
  routes: string[] = [],
): FilePeriod | undefined {
  if (
    source.mode !== 'import' ||
    (source.trusted_request_id && source.format !== 'nginx' && source.format !== 'app') ||
    !source.id
  )
    return
  const lines = data.split('\n')
  if (lines.length > 500) return
  const excluded = excludedLines(lines.length, receipt)
  if (!excluded) return
  let first: bigint | undefined
  let last: bigint | undefined
  const kinds = new Set<string>()
  for (const [i, line] of lines.entries()) {
    if (excluded.has(i + 1)) continue
    const item = reviewedPoint(line, source, routes)
    if (!item || item.time === undefined) return
    if (first === undefined || item.time < first) first = item.time
    if (last === undefined || item.time > last) last = item.time
    kinds.add(item.kind)
  }
  if (first === undefined || last === undefined) return
  return {
    source_id: source.id,
    from: preciseUTC(first),
    to: preciseUTC(last),
    ...(kinds.size === 1 ? { kind: [...kinds][0] } : {}),
  }
}

// Keep only counters and the link target after the receipt. Raw lines,
// filenames and any issue text stay out of the component's saved state.
export function summarizeImport(
  source: SourceInput,
  data: string,
  receipt: ImportReceipt,
  routes: string[] = [],
) {
  const { accepted, duplicates, invalid, conflicts } = receipt
  return {
    accepted,
    duplicates,
    invalid,
    conflicts,
    period: importPeriod(source, data, receipt, routes),
  }
}
