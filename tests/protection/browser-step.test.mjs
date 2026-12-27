import test from 'node:test'
import assert from 'node:assert/strict'
import { browserStep, usingBrowserResource, withBrowserContext } from './browser-step.mjs'

test('opening a stalled test page fails before a page timeout exists', async () => {
  const pending = () => new Promise(() => {})
  for (const stage of [
    'new-context',
    'new-page',
    'route',
    'init-script',
    'close-page',
    'close-context',
    'close-browser',
  ])
    await assert.rejects(browserStep(stage, pending, 10), { name: 'TimeoutError', browserStep: stage })
  await assert.rejects(browserStep('unknown', pending, 10), /Unknown browser step/)
})

test('opening and closing the test browser keep success and transport failures intact', async () => {
  const page = {}
  assert.equal(await browserStep('new-page', async () => page), page)
  const failure = new Error('local failure')
  await assert.rejects(
    browserStep('close-context', async () => {
      throw failure
    }),
    (e) => e === failure,
  )
})
test('cleanup cannot hide a failed visit or turn a failed cleanup into a pass', async () => {
  let closed = 0
  const close = async () => {
    closed++
    throw new Error('close failure')
  }
  await assert.rejects(
    usingBrowserResource(
      async () => {
        throw new Error('visit failure')
      },
      'close-context',
      close,
    ),
    /visit failure/,
  )
  await assert.rejects(
    usingBrowserResource(async () => true, 'close-context', close),
    /close failure/,
  )
  assert.equal(closed, 2)
})

test('a context failure never retries a site write or obscures the first transport failure', async () => {
  const order = []
  const context = {
    close() {
      order.push('close')
      throw new Error('cleanup failed')
    },
  }
  const browser = {
    newContext(options) {
      order.push(options.serviceWorkers)
      return context
    },
  }
  await assert.rejects(
    withBrowserContext(browser, { serviceWorkers: 'block' }, async (ctx) => {
      assert.equal(ctx, context)
      order.push('visit')
      throw new Error('first failure')
    }),
    /first failure/,
  )
  assert.deepEqual(order, ['block', 'visit', 'close'])
  const failed = {
    newContext() {
      throw new Error('transport unavailable')
    },
  }
  await assert.rejects(
    withBrowserContext(failed, {}, () => order.push('second visit')),
    /transport unavailable/,
  )
  assert.deepEqual(order, ['block', 'visit', 'close'])
})
