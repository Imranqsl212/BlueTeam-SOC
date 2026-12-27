import { hasQueue } from './delivery-query.ts'
import type { RetryPlan } from './delivery'
import { browserTime, checkLifetime } from './snapshot-time.ts'
import type { DeliveryQuery, Snapshot } from './types'

export const deliveryInterval = 3000
const earlyChecks = [300, 600, 1200] as const

type Target =
  | { kind: 'test'; id: string; receiver: string }
  | Pick<RetryPlan, 'kind' | 'id' | 'receiver' | 'caseID' | 'cycle' | 'attempts'>

function pending(data: Snapshot, target: Target) {
  if (!Array.isArray(data.deliveries) || !Array.isArray(data.routes)) return false
  const matches = data.deliveries.filter((row) => row?.id === target.id)
  const row = matches[0]
  if (
    matches.length !== 1 ||
    row.receiver !== target.receiver ||
    row.kind !== target.kind ||
    (row.status !== 'queued' && row.status !== 'sending') ||
    row.reason ||
    row.accepted_at ||
    row.acknowledged_at ||
    !data.routes.some(
      (route) =>
        route?.receiver === target.receiver &&
        route.channel === 'webhook' &&
        (route.enabled || target.kind === 'test'),
    )
  )
    return false
  if (target.kind === 'test') return !row.case_id && !row.retry_count
  return (
    row.case_id === target.caseID &&
    row.retry_count === target.cycle &&
    Number.isSafeInteger(row.attempts) &&
    row.attempts >= target.attempts
  )
}

// The normal post-write refresh owns the first read. Only a matching,
// visible GET result can shorten the next delay. No timer or POST is
// created here. A slow page, a hidden tab or a different result ends it.
export function followDelivery(
  scope: string,
  query: DeliveryQuery,
  target: Target,
  now = browserTime,
  hidden = () => document.hidden,
) {
  if (
    !/^[0-9a-f]{64}$/.test(target.id) ||
    !target.receiver ||
    hidden() ||
    (query.state !== 'all' && query.state !== 'pending')
  )
    return
  const filtered = query.state !== 'all' || query.before.length > 0
  const start = now()
  let step = 0
  function stop() {
    step = earlyChecks.length
  }
  function interval(data?: Snapshot) {
    // useRead asks for the fallback before each GET, including a failed one.
    if (!data || step >= earlyChecks.length) return deliveryInterval
    const delay = earlyChecks[step]
    if (
      hidden() ||
      !(checkLifetime(deliveryInterval, start, now()) > delay) ||
      (filtered && !hasQueue(data)) ||
      !pending(data, target)
    ) {
      stop()
      return deliveryInterval
    }
    step++
    return delay
  }
  return { scope, interval, stop }
}

export type DeliveryFollow = NonNullable<ReturnType<typeof followDelivery>>
