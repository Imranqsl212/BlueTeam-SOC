import assert from 'node:assert/strict'
import { test } from 'node:test'
import { intervalRate, translate, validRouteTemplate } from './model.ts'
import {
  currentRoutes,
  mayExtend,
  reviewRoutes,
  routeIssue,
  routeRequest,
  routesSaved,
  splitRoutes,
} from './routes.ts'
import { missingHTTP } from './traffic.ts'

const t = translate(false)
const access = { manage: true, lab: false }
const service = {
  id: 'store',
  environment: 'production',
  routes: ['/', '/api/auth'],
  sources: [
    { id: 'edge', format: 'nginx', mode: 'live', status: 'paused' },
    { id: 'backend', format: 'app', mode: 'import', status: 'imported' },
    { id: 'application', format: 'availability', mode: 'live', status: 'healthy' },
    { id: 'example-app', format: 'app', mode: 'import', status: 'imported' },
    { id: 'old', format: 'nginx', mode: 'live', status: 'revoked' },
  ],
}
const add = ['/orders/{id}', '/item/:slug']
const readers = [
  { id: 'backend', format: 'app', mode: 'import', paused: false },
  { id: 'edge', format: 'nginx', mode: 'live', paused: true },
]
const plan = {
  service: service.id,
  environment: service.environment,
  current: service.routes,
  add,
  readers,
  generated_at: '2026-01-20T12:00:00.123456789Z',
  expires_at: '2026-01-20T12:05:00.123456789Z',
  preview_id: '99'.repeat(32),
}
const at = { wall: 1860000000000, tick: 34 }
const review = reviewRoutes(service, add, plan, at)

test('route additions preserve exact template order, distinctness and service capacity', () => {
  assert.deepEqual(splitRoutes('  /orders/{id} \r\n  \n/item/:slug \n'), add)
  assert.equal(routeIssue(service.routes, add, t), undefined)
  assert.equal(validRouteTemplate('/' + 'a'.repeat(95)), true)
  for (const invalid of [
    '',
    'foo',
    '//api',
    '/a..b',
    '/../b',
    '/a//c',
    '/a%20b',
    '/private?query',
    '/item#x',
    '/file name',
    '/отчёт',
    '/a\nb',
    '/' + 'a'.repeat(96),
  ]) {
    assert.equal(validRouteTemplate(invalid), false, invalid)
    assert.ok(routeIssue(service.routes, [invalid], t))
  }
  assert.match(routeIssue(service.routes, ['/'], t), /Already/)
  assert.match(routeIssue(service.routes, [add[0], add[0]], t), /Repeated/)
  assert.ok(routeIssue(service.routes, [], t))
  const many = Array.from({ length: 31 }, (_, i) => '/items/' + i)
  assert.ok(routeIssue(service.routes, many, t))
  assert.equal(routeIssue(['/'], many, t), undefined)
  assert.equal(mayExtend(access, { ...service, routes: many }), true)
  assert.equal(mayExtend(access, { ...service, routes: ['/', ...many] }), false)
  for (const caps of [{ manage: false, lab: false }, { manage: true, lab: true }, { manage: true }])
    assert.equal(mayExtend(caps, service), false)
})

test('route comparison binds current and added templates plus all non-revoked HTTP readers', () => {
  assert.equal(currentRoutes(service, add, plan), true)
  assert.equal(
    currentRoutes({ ...service, sources: service.sources.slice().reverse() }, add, plan),
    true,
  )
  assert.equal(currentRoutes({ ...service, sources: [] }, add, { ...plan, readers: [] }), true)
  for (const broken of [
    { service: 'other' },
    { environment: 'canary' },
    { current: ['/'] },
    { current: service.routes.slice().reverse() },
    { add: add.slice().reverse() },
    { add: ['/extra'] },
    { readers: [] },
    { readers: null },
    { readers: [readers[0], readers[0]] },
    { readers: [readers[0], { ...readers[1], paused: false }] },
    { readers: [{ ...readers[0], mode: 'live' }, readers[1]] },
    { readers: [readers[0], { ...readers[1], format: 'app' }] },
    { preview_id: 'n'.repeat(64) },
    { preview_id: 'A'.repeat(64) },
    { generated_at: '2026-01-20T12:00:00' },
    { expires_at: plan.generated_at },
    { expires_at: '2026-01-20T12:05:00.123456790Z' },
  ])
    assert.equal(reviewRoutes(service, add, { ...plan, ...broken }, at), undefined)
  assert.equal(currentRoutes(service, ['/'], { ...plan, add: ['/'] }), false)
  assert.equal(currentRoutes(service, ['/b', '/b'], { ...plan, add: ['/b', '/b'] }), false)
})

test('only fresh explicit approval can save the bound addition, with an exact postcondition', () => {
  assert.ok(review)
  assert.equal(review.lifetime, 300000)
  const submit = (point, approve = true) => routeRequest(access, service, add, review, approve, point)
  assert.deepEqual(submit({ ...at, tick: at.tick + 299999 }), {
    add,
    confirm: true,
    preview_id: plan.preview_id,
  })
  assert.equal(submit({ ...at, wall: at.wall + 300000 }), undefined)
  assert.equal(submit({ ...at, tick: at.tick + 300000 }), undefined)
  assert.equal(submit({ ...at, wall: at.wall - 1 }), undefined)
  assert.equal(submit(at, false), undefined)
  const altered = {
    ...service,
    sources: service.sources.map((s) => (s.id === 'edge' ? { ...s, status: 'healthy' } : s)),
  }
  for (const [cap, target, extra, approval] of [
    [{ ...access, lab: true }, service, add, review],
    [{ ...access, manage: false }, service, add, review],
    [access, service, add, undefined],
    [access, service, add, { ...review, lifetime: 600000 }],
    [access, service, add, { ...review, plan: { ...plan, preview_id: '' } }],
    [access, service, ['/different'], review],
    [access, altered, add, review],
    [access, { ...service, id: 'other' }, add, review],
  ])
    assert.equal(routeRequest(cap, target, extra, approval, true, at), undefined)
  const saved = { ...service, routes: [...service.routes, ...add] }
  assert.equal(routesSaved(saved, plan), true)
  assert.equal(routesSaved(service, plan), false)
  assert.equal(routesSaved({ ...saved, id: 'other' }, plan), false)
  assert.equal(routesSaved({ ...saved, environment: 'dev' }, plan), false)
  assert.equal(routesSaved({ ...saved, routes: [...add, ...service.routes] }, plan), false)
})

test('application readiness alone cannot establish a zero request rate', () => {
  const interval = { from: plan.generated_at, to: plan.expires_at }
  assert.equal(intervalRate({ requests: 0 }, interval, true), 0)
  assert.equal(intervalRate({ requests: 0 }, interval, false), null)
  assert.equal(intervalRate({ requests: 0 }, { ...interval, to: interval.from }, true), null)
  const local = service.sources[2]
  assert.equal(missingHTTP([local], 0), true)
  assert.equal(missingHTTP([], 0), true)
  assert.equal(missingHTTP([service.sources[4]], 0), true)
  assert.equal(missingHTTP([local], 1), false)
  for (const source of service.sources.slice(0, 2)) assert.equal(missingHTTP([source, local], 0), false)
})
