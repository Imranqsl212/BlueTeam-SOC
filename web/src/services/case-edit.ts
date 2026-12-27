import type { Case, CasePatch, State } from '../api'
import { permissions } from '../investigate/permissions.ts'
import type { Incident } from './types'
import { validCase } from './case-page.ts'

type Session = Pick<State, 'workspace' | 'actor' | 'role' | 'profile'>
export type CaseDraft = {
  base: Case
  owner: string
  disposition: string
  note: string
}

export const dispositions = ['open', 'investigating', 'escalated', 'benign', 'closed']
export const isClosed = (file: Case) => file.disposition === 'closed' || file.disposition === 'benign'

export function sameSession(a: Session, b: Session) {
  return (
    !!b &&
    a.workspace === b.workspace &&
    a.actor === b.actor &&
    a.role === b.role &&
    a.profile === b.profile
  )
}

export function editable(state: Session, service: string, issue: Incident) {
  return (
    !!state.role &&
    permissions(state.role).canEdit &&
    validCase(issue, state.workspace, service) &&
    !issue.case.superseded &&
    issue.status !== 'superseded' &&
    Number.isSafeInteger(issue.case.version) &&
    issue.case.version > 0
  )
}

function sameCase(a: Case, b: Case) {
  return (
    !!b &&
    a.id === b.id &&
    a.host === b.host &&
    a.source === b.source &&
    a.workspace === b.workspace &&
    !b.superseded
  )
}

function exact(a: string[] = [], b: string[] = []) {
  return a.length === b.length && a.every((value, index) => value === b[index])
}

export function matchesCase(a: Case, b: Case) {
  return (
    sameCase(a, b) &&
    a.version === b.version &&
    a.owner === b.owner &&
    a.disposition === b.disposition &&
    exact(a.notes || [], b.notes || []) &&
    exact(a.event_ids || [], b.event_ids || [])
  )
}

export function beginEdit(file: Case, reopen = false): CaseDraft {
  return {
    base: file,
    owner: file.owner,
    disposition: reopen && isClosed(file) ? 'open' : file.disposition,
    note: '',
  }
}

// Never replay a possibly committed note. A stale owner or disposition is
// reset to the server value and the remaining note must be reviewed again.
export function reviewDraft(draft: CaseDraft, latest: Case) {
  if (!sameCase(draft.base, latest) || latest.version < draft.base.version) return
  const appended = (latest.notes || []).slice(draft.base.notes?.length || 0)
  const present = !!draft.note.trim() && appended.includes(draft.note.trim())
  return { draft: { ...beginEdit(latest), note: present ? '' : draft.note }, present }
}

const bytes = (value: string) => new TextEncoder().encode(value).length

export function prepareEdit(draft: CaseDraft) {
  const { base, disposition } = draft
  const owner = draft.owner.trim()
  const note = draft.note.trim()
  const ownerBytes = bytes(owner),
    noteBytes = bytes(note)
  const full = (base.notes?.length || 0) >= 100
  const invalidOwner = ownerBytes > 128 || owner.includes('\0')
  const invalidNote = noteBytes > 4096 || note.includes('\0') || (!!note && full)
  const patch: CasePatch = {}
  if (owner !== base.owner) patch.owner = owner
  if (disposition !== base.disposition) patch.disposition = disposition
  if (note) patch.note = note
  const valid =
    !invalidOwner && !invalidNote && dispositions.includes(disposition) && Object.keys(patch).length > 0
  return { ownerBytes, noteBytes, full, invalidOwner, invalidNote, patch: valid ? patch : undefined }
}

// PATCH is bound to a specific reviewed case revision. Its receipt must
// account for the whole transition, including preserved evidence and notes.
export function recordedEdit(base: Case, patch: CasePatch, result: Case) {
  return matchesCase(
    {
      ...base,
      version: base.version + 1,
      owner: patch.owner ?? base.owner,
      disposition: patch.disposition ?? base.disposition,
      notes: patch.note ? [...(base.notes || []), patch.note] : base.notes,
    },
    result,
  )
}

// The projection may have advanced between PATCH and the subsequent GET.
// Never replace that newer decision with the older mutation receipt.
export function currentCase(state: State, written: Case) {
  if (state.workspace !== written.workspace) return
  const current = state.cases?.find((c) => c.id === written.id)
  if (
    !current ||
    !sameCase(written, current) ||
    !Number.isSafeInteger(current.version) ||
    current.version < written.version
  )
    return
  if (current.version === written.version && !matchesCase(written, current)) return
  return current
}
