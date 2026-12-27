import assert from 'node:assert/strict'
import test from 'node:test'

test('a stale review exposes HTTP 409 even when the response has no application code', async () => {
  const storage = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  const requestFetch = globalThis.fetch
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: { getItem: () => null },
  })
  try {
    const { request, APIError, AccessError } = await import('./api.ts')
    const reply = (status, body) => async () => Response.json(body, { status })
    globalThis.fetch = reply(409, { error: 'case changed' })
    await assert.rejects(
      request('/services/shop'),
      (err) => err instanceof APIError && err.status === 409 && err.code === undefined,
    )
    globalThis.fetch = reply(400, { error: 'check source', code: 'source' })
    await assert.rejects(
      request('/services/shop'),
      (err) => err instanceof APIError && err.status === 400 && err.code === 'source',
    )
    for (const status of [401, 403]) {
      globalThis.fetch = reply(status, { error: 'denied' })
      await assert.rejects(request('/services/shop'), AccessError)
    }
  } finally {
    globalThis.fetch = requestFetch
    if (storage) Object.defineProperty(globalThis, 'localStorage', storage)
    else delete globalThis.localStorage
  }
})
