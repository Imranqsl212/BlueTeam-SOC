import type { Receipt } from './client'
import { httpFormat, trainingSource, validRouteTemplate, type Text } from './model.ts'
import { checkLifetime, instant } from './snapshot-time.ts'
import type { Capabilities, Service } from './types'

type Reader = { id: string; format: 'app' | 'nginx'; mode: 'live' | 'import'; paused: boolean }
export type RoutePreview = {
  service: string
  environment: string
  current: string[]
  add: string[]
  readers: Reader[]
  generated_at: string
  expires_at: string
  preview_id: string
}
export type RouteReview = { plan: RoutePreview; started: Receipt; lifetime: number }
type Access = Pick<Capabilities, 'manage' | 'lab'>

export function mayExtend(access: Access, service: Service) {
  return (
    access.manage === true &&
    access.lab === false &&
    service.routes.length > 0 &&
    service.routes.length < 32 &&
    service.routes.every(validRouteTemplate) &&
    new Set(service.routes).size === service.routes.length
  )
}

export function splitRoutes(input: string) {
  return input
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean)
}

export function routeIssue(current: string[], add: string[], t: Text) {
  if (!add.length) return t('Add at least one route template.', 'Введите хотя бы один шаблон маршрута.')
  if (current.length + add.length > 32)
    return t('Additional templates allowed', 'Можно добавить шаблонов') + ' · ' + (32 - current.length)
  const seen = new Set<string>()
  for (const [index, value] of add.entries()) {
    const where = t('Template ', 'Шаблон ') + (index + 1) + ' · '
    if (!validRouteTemplate(value))
      return (
        where +
        t(
          'Start with /. Use up to 96 characters. Omit query strings, spaces, double slashes and consecutive dots.',
          'Начните с /. Допустимо до 96 символов. Исключите параметры, пробелы, // и две точки подряд.',
        )
      )
    if (current.includes(value))
      return where + t('Already allowed on this service.', 'Уже разрешён для этого сервиса.')
    if (seen.has(value)) return where + t('Repeated in the new list.', 'Повтор в новом списке.')
    seen.add(value)
  }
}

function samePaths(expected: string[], paths: unknown) {
  return (
    Array.isArray(paths) && expected.length === paths.length && expected.every((v, i) => v === paths[i])
  )
}

function sameReaders(service: Service, readers: Reader[]) {
  const inputs = (service.sources || []).filter(
    (source) => httpFormat(source.format) && source.status !== 'revoked' && !trainingSource(source.id),
  )
  if (!Array.isArray(readers) || readers.length !== inputs.length) return false
  const seen = new Set<string>()
  return readers.every((reader) => {
    if (!reader || seen.has(reader.id)) return false
    seen.add(reader.id)
    return inputs.some(
      (source) =>
        source.id === reader.id &&
        source.mode === reader.mode &&
        source.format === reader.format &&
        reader.paused === (source.status === 'paused'),
    )
  })
}

// Only compare the exact intended addition and the HTTP readers in its
// reviewed scope. A heartbeat on a Linux source does not change the plan.
export function currentRoutes(service: Service, add: string[], plan: RoutePreview) {
  const all = [...service.routes, ...add]
  return (
    !!plan &&
    plan.service === service.id &&
    plan.environment === service.environment &&
    add.length > 0 &&
    all.length <= 32 &&
    all.every(validRouteTemplate) &&
    new Set(all).size === all.length &&
    samePaths(service.routes, plan.current) &&
    samePaths(add, plan.add) &&
    sameReaders(service, plan.readers)
  )
}

export function reviewRoutes(
  service: Service,
  add: string[],
  plan: RoutePreview,
  started: Receipt,
): RouteReview | undefined {
  if (
    !currentRoutes(service, add, plan) ||
    typeof plan.preview_id !== 'string' ||
    !/^[a-f0-9]{64}$/.test(plan.preview_id)
  )
    return
  const at = instant(plan.generated_at),
    until = instant(plan.expires_at)
  if (at === undefined || until === undefined || until <= at || until - at > 300000000000n) return
  const lifetime = Number((until - at) / 1000000n)
  if (lifetime < 1) return
  return { plan, started, lifetime }
}

export function routeRequest(
  access: Access,
  service: Service,
  add: string[],
  review: RouteReview | undefined,
  checked: boolean,
  now: Receipt,
) {
  if (!checked || !review || !mayExtend(access, service)) return
  const fresh = reviewRoutes(service, add, review.plan, review.started)
  if (!fresh || fresh.lifetime !== review.lifetime || !checkLifetime(fresh.lifetime, fresh.started, now))
    return
  return { add, preview_id: review.plan.preview_id, confirm: true }
}

export function routesSaved(reply: Service | undefined, plan: RoutePreview) {
  return (
    !!reply &&
    reply.id === plan.service &&
    reply.environment === plan.environment &&
    samePaths([...plan.current, ...plan.add], reply.routes)
  )
}
