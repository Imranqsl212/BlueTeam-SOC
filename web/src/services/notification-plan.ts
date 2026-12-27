import type { Route } from './types'
import { instant } from './snapshot-time.ts'

export type Selection = Omit<Route, 'channel'>
type Rule = { rule: string; severity: Route['min_severity']; eligible: boolean }
export type Example = Rule & {
  at: string
  case_id: string
  training: boolean
  action: 'opened' | 'recovered' | 'updated' | 'corrected'
  reason:
    | 'above_threshold'
    | 'below_threshold'
    | 'paused'
    | 'prior_incident'
    | 'no_prior_incident'
    | 'update_only'
}
export type NotificationPlan = {
  workspace: string
  service: string
  from: string
  to: string
  current: Route
  proposed: Route
  revision: string
  pending: number
  capacity: number
  waiting: number
  sending: number
  rules: Rule[]
  reviewed: number
  eligible: number
  training: number
  eligible_training: number
  truncated: boolean
  examples: Example[]
}

export function selection(route: Selection): Selection {
  const { receiver, min_severity, enabled } = route
  return { receiver, min_severity, enabled }
}

export function sameSelection(a: Selection, b: Selection) {
  return (
    !!a &&
    !!b &&
    a.receiver === b.receiver &&
    a.min_severity === b.min_severity &&
    a.enabled === b.enabled
  )
}

const levels = ['low', 'medium', 'high']
const level = (v: string) => levels.includes(v)
function includesOpening(entry: Rule, proposed: Selection) {
  return proposed.enabled && levels.indexOf(entry.severity) >= levels.indexOf(proposed.min_severity)
}
const count = (v: number) => Number.isSafeInteger(v) && v >= 0

function rule(item: Rule) {
  return (
    !!item &&
    typeof item.rule === 'string' &&
    /^[a-z][a-z0-9_]{0,63}$/.test(item.rule) &&
    level(item.severity) &&
    typeof item.eligible === 'boolean'
  )
}

function example(item: Example, proposed: Selection) {
  if (!rule(item) || !/^case-[a-f0-9]{24}$/.test(item.case_id) || typeof item.training !== 'boolean')
    return false
  if (item.action === 'updated' || item.action === 'corrected')
    return !item.eligible && item.reason === 'update_only'
  if (item.action !== 'opened' && item.action !== 'recovered') return false
  if (!proposed.enabled) return !item.eligible && item.reason === 'paused'
  if (item.action === 'opened')
    return (
      item.eligible === includesOpening(item, proposed) &&
      item.reason === (item.eligible ? 'above_threshold' : 'below_threshold')
    )
  return item.reason === (item.eligible ? 'prior_incident' : 'no_prior_incident')
}

// A plan is a snapshot of eligibility, not a count of successful sends.
// Queue counters can move without changing the reviewed settings.
export function validPlan(
  plan: NotificationPlan,
  workspace: string,
  service: string,
  current: Route,
  proposed: Selection,
) {
  if (
    !plan ||
    plan.workspace !== workspace ||
    plan.service !== service ||
    typeof plan.revision !== 'string' ||
    !/^[a-f0-9]{64}$/.test(plan.revision) ||
    current.channel !== 'webhook' ||
    plan.current?.channel !== current.channel ||
    plan.proposed?.channel !== current.channel ||
    !sameSelection(current, plan.current) ||
    !sameSelection(proposed, plan.proposed) ||
    current.receiver !== proposed.receiver ||
    !level(proposed.min_severity) ||
    !level(current.min_severity) ||
    typeof proposed.enabled !== 'boolean' ||
    typeof current.enabled !== 'boolean'
  )
    return false
  const from = instant(plan.from),
    to = instant(plan.to)
  if (from === undefined || to === undefined || to - from + 1n !== 86400000000000n) return false
  const {
    pending,
    capacity,
    waiting,
    sending,
    reviewed,
    eligible,
    training,
    eligible_training: sample,
    examples,
    rules,
  } = plan
  if (
    ![pending, capacity, waiting, sending, reviewed, eligible, training, sample].every(count) ||
    !capacity ||
    pending > capacity ||
    sending + waiting > pending ||
    reviewed > 100 ||
    eligible > reviewed ||
    training > reviewed ||
    sample > training ||
    sample > eligible ||
    eligible - sample > reviewed - training ||
    (!proposed.enabled && eligible > 0) ||
    typeof plan.truncated !== 'boolean' ||
    (plan.truncated && reviewed !== 100) ||
    !Array.isArray(rules) ||
    !rules.length ||
    !rules.every((r) => rule(r) && r.eligible === includesOpening(r, proposed)) ||
    new Set(rules.map((r) => r.rule)).size !== rules.length ||
    !Array.isArray(examples) ||
    examples.length !== Math.min(reviewed, 5)
  )
    return false
  let previous = to
  // The visible examples must be a subset of the four disjoint counts.
  const available = [
    reviewed - training - eligible + sample,
    eligible - sample,
    training - sample,
    sample,
  ]
  for (const item of examples) {
    if (!example(item, proposed) || !rules.some((r) => r.rule === item.rule)) return false
    const group = Number(item.training) * 2 + Number(item.eligible)
    if (--available[group] < 0) return false
    const at = instant(item.at)
    if (at === undefined || at < from || at > previous) return false
    previous = at
  }
  return true
}

// The revision is an opaque binding for this exact review. It must never
// silently degrade to an unreviewed write if the response becomes stale.
export function saveRoute(
  workspace: string,
  service: string,
  current: Route,
  proposed: Selection,
  plan: NotificationPlan | undefined,
  needsReview: boolean,
) {
  if (
    current.channel !== 'webhook' ||
    !level(proposed.min_severity) ||
    typeof proposed.enabled !== 'boolean' ||
    sameSelection(current, proposed) ||
    current.receiver !== proposed.receiver
  )
    return
  if (plan) {
    if (!validPlan(plan, workspace, service, current, proposed)) return
    return { ...selection(proposed), revision: plan.revision }
  }
  if (!needsReview) return selection(proposed)
}
