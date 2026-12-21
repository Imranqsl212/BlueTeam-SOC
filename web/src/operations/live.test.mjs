import { test } from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'

const { outputFiles } = await build({
  entryPoints: [fileURLToPath(new URL('./live.ts', import.meta.url))],
  write: false,
  bundle: true,
  platform: 'node',
  format: 'esm',
})
const source = 'data:text/javascript;base64,' + Buffer.from(outputFiles[0].text).toString('base64')
const { runAuthenticatedSSE } = await import(source)

function byteStream(chunks) {
  return new ReadableStream({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(chunk)
      controller.close()
    },
  })
}

function response(status, chunks = []) {
  return new Response(chunks.length ? byteStream(chunks) : null, {
    status,
    headers: chunks.length ? { 'content-type': 'text/event-stream' } : undefined,
  })
}

test('parse split UTF-8 and multiline frames, honor retry and resume from committed id', async () => {
  const encoder = new TextEncoder()
  const payload = encoder.encode(
    ': heartbeat\r\nid: 4\r\nevent: telemetry\r\ndata: {"host":"høst"}\r\ndata: second line\r\nretry: 25\r\n\r\ndata: next\n\n',
  )
  const multibyte = payload.indexOf(0xc3)
  const chunks = [payload.slice(0, 7), payload.slice(7, multibyte + 1), payload.slice(multibyte + 1)]
  const urls = []
  const authorization = []
  const waits = []
  const states = []
  const events = []
  let calls = 0
  const result = await runAuthenticatedSSE({
    url: '/api/v1/events/live?view=compact#stream',
    initialCursor: '3',
    minRetryMs: 10,
    maxRetryMs: 100,
    initialRetryMs: 20,
    random: () => 0.5,
    headers: () => ({ Authorization: 'Bearer private-test-token' }),
    fetch: async (url, init) => {
      urls.push(String(url))
      authorization.push(new Headers(init.headers).get('authorization'))
      calls += 1
      return calls === 1 ? response(200, chunks) : response(403)
    },
    wait: async (milliseconds) => {
      waits.push(milliseconds)
    },
    onState: (state) => states.push(state),
    onEvent: async (event) => events.push(event),
  })

  assert.deepEqual(events, [
    { id: '4', event: 'telemetry', data: '{"host":"høst"}\nsecond line' },
    { id: '4', event: 'message', data: 'next' },
  ])
  assert.deepEqual(urls, [
    '/api/v1/events/live?view=compact&after=3#stream',
    '/api/v1/events/live?view=compact&after=4#stream',
  ])
  assert.deepEqual(waits, [25])
  assert.deepEqual(authorization, ['Bearer private-test-token', 'Bearer private-test-token'])
  assert.deepEqual(result, { reason: 'unauthorized', cursor: '' })
  assert.equal(states.at(-1).status, 'unauthorized')
  assert.equal(states.at(-1).cursor, '')
  assert.doesNotMatch(JSON.stringify(states), /private-test-token|Authorization|Bearer/)
})

test('use jittered exponential reconnect delays with a deterministic cap', async () => {
  const controller = new AbortController()
  const delays = []
  const states = []
  const result = await runAuthenticatedSSE({
    url: '/events',
    signal: controller.signal,
    minRetryMs: 10,
    initialRetryMs: 10,
    maxRetryMs: 25,
    random: () => 0.5,
    fetch: async () => {
      throw new TypeError('synthetic network failure')
    },
    wait: async (milliseconds) => {
      delays.push(milliseconds)
      if (delays.length === 4) controller.abort()
    },
    onState: (state) => states.push(state),
    onEvent: () => {},
  })

  assert.deepEqual(delays, [10, 20, 25, 25])
  assert.deepEqual(
    states.filter((state) => state.status === 'reconnecting').map((state) => state.reason),
    ['network', 'network', 'network', 'network'],
  )
  assert.deepEqual(result, { reason: 'cancelled', cursor: '' })
  assert.equal(states.at(-1).status, 'stopped')
})

test('stop for operator review when a resume cursor is rejected', async () => {
  const urls = []
  const states = []
  const result = await runAuthenticatedSSE({
    url: '/events?scope=workspace',
    initialCursor: 'stale cursor',
    fetch: async (url) => {
      urls.push(String(url))
      return response(409)
    },
    wait: async () => {
      throw new Error('409 reset must not wait')
    },
    onState: (state) => states.push(state),
    onEvent: () => {},
  })

  assert.deepEqual(urls, ['/events?scope=workspace&after=stale+cursor'])
  assert.equal(states.filter((state) => state.status === 'reconnecting').length, 0)
  assert.deepEqual(result, { reason: 'stale-cursor', cursor: 'stale cursor' })
})

test('apply bounded reconnect jitter', async () => {
  async function delay(random) {
    const controller = new AbortController()
    let observed = 0
    await runAuthenticatedSSE({
      url: '/events',
      signal: controller.signal,
      minRetryMs: 1,
      initialRetryMs: 10,
      maxRetryMs: 100,
      random,
      fetch: async () => {
        throw new TypeError('synthetic network failure')
      },
      wait: async (milliseconds) => {
        observed = milliseconds
        controller.abort()
      },
      onEvent: () => {},
    })
    return observed
  }
  assert.equal(await delay(() => 0), 8)
  assert.equal(await delay(() => 1), 12)
})

for (const status of [401, 403]) {
  test(`classify ${status} as unauthorized without retrying`, async () => {
    let calls = 0
    let waits = 0
    const states = []
    const result = await runAuthenticatedSSE({
      url: '/events',
      fetch: async () => {
        calls += 1
        return response(status)
      },
      wait: async () => {
        waits += 1
      },
      onState: (state) => states.push(state),
      onEvent: () => {},
    })
    assert.equal(calls, 1)
    assert.equal(waits, 0)
    assert.deepEqual(result, { reason: 'unauthorized', cursor: '' })
    assert.equal(states.at(-1).status, 'unauthorized')
  })
}

test('cancel before an asynchronous authenticated fetch without reconnecting', async () => {
  const controller = new AbortController()
  let waits = 0
  const states = []
  const running = runAuthenticatedSSE({
    url: '/events',
    signal: controller.signal,
    fetch: async (_url, init) =>
      new Promise((_resolve, reject) => {
        init.signal.addEventListener(
          'abort',
          () => reject(new DOMException('cancelled', 'AbortError')),
          { once: true },
        )
      }),
    wait: async () => {
      waits += 1
    },
    onState: (state) => states.push(state),
    onEvent: () => {},
  })
  controller.abort()
  const result = await running
  assert.deepEqual(result, { reason: 'cancelled', cursor: '' })
  assert.equal(waits, 0)
  assert.equal(states.at(-1).status, 'stopped')
})

test('cancel and release an open response stream without reconnecting', async () => {
  const controller = new AbortController()
  let streamCancelled = false
  let waits = 0
  const body = new ReadableStream({
    cancel() {
      streamCancelled = true
    },
  })
  const result = await runAuthenticatedSSE({
    url: '/events',
    signal: controller.signal,
    fetch: async () => new Response(body, { status: 200 }),
    wait: async () => {
      waits += 1
    },
    onState: (state) => {
      if (state.status === 'live') controller.abort()
    },
    onEvent: () => {},
  })
  assert.deepEqual(result, { reason: 'cancelled', cursor: '' })
  assert.equal(streamCancelled, true)
  assert.equal(waits, 0)
})

test('stop safely when an event handler rejects and do not reconnect', async () => {
  const payload = new TextEncoder().encode('id: 9\ndata: accepted frame\n\n')
  let waits = 0
  const result = await runAuthenticatedSSE({
    url: '/events',
    fetch: async () => response(200, [payload]),
    wait: async () => {
      waits += 1
    },
    onEvent: async () => {
      throw new Error('synthetic consumer failure')
    },
  })
  assert.deepEqual(result, { reason: 'handler-error', cursor: '' })
  assert.equal(waits, 0)
})

test('a terminal revocation discards later records in the same chunk', async () => {
  const accepted = [],
    states = []
  const payload = new TextEncoder().encode(
    'event: telemetry\nid: 5\ndata: first\n\nevent: access-revoked\ndata: {}\n\nevent: telemetry\nid: 6\ndata: hidden\n\n',
  )
  let calls = 0
  const result = await runAuthenticatedSSE({
    url: '/events',
    fetch: async () => {
      calls++
      return response(200, [payload])
    },
    onEvent: (event) => accepted.push(event.id),
    onState: (state) => states.push(state),
    wait: async () => {
      throw Error('unexpected retry')
    },
  })
  assert.equal(calls, 1)
  assert.deepEqual(accepted, ['5'])
  assert.equal(states.at(-1).status, 'unauthorized')
  assert.deepEqual(result, { reason: 'unauthorized', cursor: '' })
})

for (const outage of ['idle', 'unavailable']) {
  test(
    'resume the last confirmed position after ' + outage + ' and stop on denied reconnect',
    async () => {
      const urls = [],
        states = [],
        rows = []
      let closed = false
      const body = new ReadableStream({
        start(controller) {
          controller.enqueue(
            new TextEncoder().encode(
              'id: 7\nevent: telemetry\ndata: current\n\n' +
                (outage === 'idle' ? 'id: 8\ndata: incomplete' : 'event: unavailable\ndata: {}\n\n'),
            ),
          )
        },
        cancel() {
          closed = true
        },
      })
      const result = await runAuthenticatedSSE({
        url: '/events',
        initialCursor: '5',
        idleTimeoutMs: 30,
        fetch: async (url) => {
          urls.push(url)
          return urls.length === 1
            ? new Response(body, { headers: { 'content-type': 'text/event-stream; charset=utf-8' } })
            : response(403)
        },
        wait: async () => {},
        onEvent: (event) => rows.push(event.id),
        onState: (state) => states.push(state),
      })
      assert.equal(closed, true)
      assert.deepEqual(urls, ['/events?after=5', '/events?after=7'])
      assert.deepEqual(rows, ['7'])
      assert.equal(states.find((s) => s.status === 'reconnecting').reason, outage)
      assert.deepEqual(result, { reason: 'unauthorized', cursor: '' })
    },
  )
}

test('reject a non-stream body without claiming a live connection', async () => {
  const states = []
  const result = await runAuthenticatedSSE({
    url: '/events',
    fetch: async () => new Response('<synthetic>', { headers: { 'content-type': 'text/html' } }),
    onEvent: () => assert.fail(),
    onState: (state) => states.push(state.status),
  })
  assert.deepEqual(states, ['connecting', 'stopped'])
  assert.equal(result.reason, 'protocol-error')
})
