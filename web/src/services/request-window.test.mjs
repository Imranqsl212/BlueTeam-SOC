import { test } from 'node:test'
import assert from 'node:assert/strict'
import { nearbyRequestWindow } from './request-window.ts'
import { eventsPath } from './model.ts'
import { recordInstant } from './snapshot-time.ts'

const workspace = 'svc-site'
const source = {
  format: 'app',
  id: 'app-file',
  resource: 'api-1',
  mode: 'import',
  version: 'app/1',
  trusted_request_id: true,
}
const service = { id: 'site', environment: 'production', sources: [source] }
const event = {
  workspace,
  kind: 'http_request',
  ts: '2026-03-10T11:01:08.999000001Z',
  attrs: {
    service: service.id,
    environment: service.environment,
    request_id: '11112222333344445555666677778888',
    source_id: source.id,
    reader: source.version,
    resource: source.resource,
  },
}
const narrow = { from: event.ts, to: event.ts }
const expected = {
  from: '2026-03-10T10:56:08.999000001Z',
  to: '2026-03-10T11:06:08.999000001Z',
}
const windowFor = (record = event, selection = service, active = narrow) =>
  nearbyRequestWindow(record, workspace, selection, active)

test('The optional ID search crosses source boundaries only on an explicit scoped query', () => {
  const window = windowFor()
  assert.deepEqual(window, expected)
  assert.equal(recordInstant(event.ts) - recordInstant(window.from), 300000000000n)
  assert.equal(recordInstant(window.to) - recordInstant(event.ts), 300000000000n)
  assert.equal(windowFor(event, service, expected), undefined)
  assert.equal(windowFor(event, service, { ...expected, from: '2026-01-01T00:00:00Z' }), undefined)
  assert.deepEqual(
    windowFor(event, service, { ...expected, from: '2026-03-10T10:56:08.999000002Z' }),
    expected,
  )
  const search = { filters: { request_id: event.attrs.request_id, ...window }, frozen: window }
  const url = new URL(eventsPath(service.id, search, narrow), 'http://127.0.0.1')
  assert.equal(url.pathname, '/services/site/events')
  assert.deepEqual(Object.fromEntries(url.searchParams), search.filters)
  assert.deepEqual(narrow, { from: event.ts, to: event.ts })
  assert.deepEqual(
    windowFor(
      { ...event, attrs: { ...event.attrs, reader: 'nginx/1' } },
      { ...service, sources: [{ ...source, format: 'nginx', version: 'nginx/1' }] },
    ),
    expected,
  )
})

test('Show no extra ID search for an untrusted or out-of-scope observation', () => {
  for (const attrs of [
    { request_id: '' },
    { request_id: 'A'.repeat(32) },
    { request_id: '0'.repeat(33) },
    { request_id: 42 },
    { request_id: undefined },
    { environment: 'staging' },
    { reader: 'app/2' },
    { source_id: 'other-file' },
    { resource: 'other-host' },
    { service: 'other-site' },
  ])
    assert.equal(windowFor({ ...event, attrs: { ...event.attrs, ...attrs } }), undefined)
  for (const fields of [
    { workspace: 'svc-other' },
    { kind: 'deploy' },
    { kind: 'login' },
    { ts: '' },
    { ts: '2026-02-29T23:59:59Z' },
    { attrs: {} },
  ])
    assert.equal(windowFor({ ...event, ...fields }), undefined)
  for (const patch of [
    { id: 'other' },
    { resource: 'other' },
    { mode: 'live' },
    { trusted_request_id: false },
    { version: 'app/2' },
    { format: 'linux' },
    { format: 'cloudflare' },
  ])
    assert.equal(windowFor(event, { ...service, sources: [{ ...source, ...patch }] }), undefined)
  assert.equal(windowFor(event, { ...service, sources: [] }), undefined)
})

test('The ID search never emits an out-of-range calendar year', () => {
  assert.deepEqual(windowFor({ ...event, ts: '0001-01-01T00:00:00Z' }), {
    from: '0001-01-01T00:00:00.000000000Z',
    to: '0001-01-01T00:05:00.000000000Z',
  })
  assert.deepEqual(windowFor({ ...event, ts: '9999-12-31T23:59:59.999999999Z' }), {
    from: '9999-12-31T23:54:59.999999999Z',
    to: '9999-12-31T23:59:59.999999999Z',
  })
})
