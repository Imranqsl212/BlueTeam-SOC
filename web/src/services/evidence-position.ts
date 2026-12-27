import type { Category } from './analysis'

// Return only to the reviewed revision of the same case. No event bodies,
// report contents or model responses need to survive a trip into the logs.
export type APICategory = 'api-all' | 'api-errors' | 'api-deployments' | 'api-interval'
export type EvidencePosition = {
  incident: string
  version: number
  event: string
  offset: number
  category?: Category | APICategory
}

export function restoreEvidence(group: HTMLElement | null, point: EvidencePosition) {
  const dialog = group?.closest('dialog')
  if (!group || !dialog?.open) return
  // A new case read may finish after the operator moved to another control.
  const active = document.activeElement
  if (active !== dialog.querySelector('header button') && active !== dialog && active !== document.body)
    return
  const target = Array.from(group.querySelectorAll<HTMLElement>('[data-evidence-ref]')).find(
    (el) => el.dataset.evidenceRef === point.event,
  )
  if (!target) return
  if (group instanceof HTMLDetailsElement) group.open = true
  dialog.scrollTop = point.offset
  target.focus({ preventScroll: true })
  const rect = target.getBoundingClientRect()
  const frame = dialog.getBoundingClientRect()
  const top = dialog.querySelector('header')?.getBoundingClientRect().bottom || frame.top
  if (rect.top < Math.max(frame.top, top) || rect.bottom > frame.bottom)
    target.scrollIntoView({ block: 'center' })
}
