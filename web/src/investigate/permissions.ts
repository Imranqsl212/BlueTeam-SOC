import type { State } from '../api'

// Keep controls in sync with internal/access. The server authorizes each request.
export function permissions(role: State['role'] = 'local') {
  const admin = role === 'admin' || role === 'local'
  const canEdit = admin || role === 'analyst'
  const canApprove = admin || role === 'approver'
  return { role, admin, canEdit, canApprove, canReview: canEdit || canApprove }
}
