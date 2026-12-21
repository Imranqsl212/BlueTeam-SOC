export type SSEEvent = {
  id: string
  event: string
  data: string
}

export type SSEReconnectReason = 'eof' | 'network' | 'http' | 'idle' | 'unavailable'
export type SSEStopReason =
  | 'cancelled'
  | 'unauthorized'
  | 'server-stop'
  | 'stale-cursor'
  | 'protocol-error'
  | 'handler-error'

export type SSEClientState =
  | { status: 'connecting'; attempt: number; cursor: string }
  | { status: 'live'; attempt: number; cursor: string }
  | {
      status: 'reconnecting'
      attempt: number
      cursor: string
      retry_ms: number
      reason: SSEReconnectReason
    }
  | { status: 'unauthorized'; attempt: number; cursor: string }
  | {
      status: 'stopped'
      attempt: number
      cursor: string
      reason: Exclude<SSEStopReason, 'unauthorized'>
    }

export type SSEStop = {
  reason: SSEStopReason
  cursor: string
}

export type AuthenticatedSSEOptions = {
  url: string
  headers?: () => HeadersInit | Promise<HeadersInit>
  initialCursor?: string
  signal?: AbortSignal
  onState?: (state: SSEClientState) => void
  onEvent: (event: SSEEvent) => void | Promise<void>
  fetch?: typeof fetch
  wait?: (milliseconds: number, signal?: AbortSignal) => Promise<void>
  initialRetryMs?: number
  minRetryMs?: number
  maxRetryMs?: number
  maxEventBytes?: number
  idleTimeoutMs?: number
  random?: () => number
}

class Cancelled extends Error {}
class ProtocolFailure extends Error {}
class HandlerFailure extends Error {}
class AccessRevoked extends Error {}
class ServiceUnavailable extends Error {}

const defaultMinRetryMs = 250
const defaultRetryMs = 1_000
const defaultMaxRetryMs = 30_000
const defaultMaxEventBytes = 1024 * 1024

function finitePositive(value: number | undefined, fallback: number): number {
  return Number.isFinite(value) && Number(value) > 0 ? Math.floor(Number(value)) : fallback
}

function clamp(value: number, minimum: number, maximum: number): number {
  return Math.min(maximum, Math.max(minimum, value))
}

function reconnectDelay(
  base: number,
  attempt: number,
  minimum: number,
  maximum: number,
  random: () => number,
): number {
  const exponent = Math.max(0, Math.min(20, attempt - 1))
  const raw = Math.min(maximum, base * 2 ** exponent)
  const sample = clamp(Number(random()) || 0, 0, 1)
  return clamp(Math.round(raw * (0.8 + sample * 0.4)), minimum, maximum)
}

function resumeURL(raw: string, cursor: string): string {
  const hashAt = raw.indexOf('#')
  const hash = hashAt >= 0 ? raw.slice(hashAt) : ''
  const withoutHash = hashAt >= 0 ? raw.slice(0, hashAt) : raw
  const queryAt = withoutHash.indexOf('?')
  const path = queryAt >= 0 ? withoutHash.slice(0, queryAt) : withoutHash
  const query = queryAt >= 0 ? withoutHash.slice(queryAt + 1) : ''
  const parameters = new URLSearchParams(query)
  if (cursor) parameters.set('after', cursor)
  else parameters.delete('after')
  const encoded = parameters.toString()
  return path + (encoded ? '?' + encoded : '') + hash
}

async function defaultWait(milliseconds: number, signal?: AbortSignal): Promise<void> {
  if (signal?.aborted) throw new Cancelled()
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(done, milliseconds)
    function done() {
      signal?.removeEventListener('abort', aborted)
      resolve()
    }
    function aborted() {
      clearTimeout(timer)
      signal?.removeEventListener('abort', aborted)
      reject(new Cancelled())
    }
    signal?.addEventListener('abort', aborted, { once: true })
    if (signal?.aborted) aborted()
  })
}

async function readWithCancellation(
  reader: ReadableStreamDefaultReader<Uint8Array>,
  signal?: AbortSignal,
): Promise<ReadableStreamReadResult<Uint8Array>> {
  if (signal?.aborted) {
    await reader.cancel().catch(() => undefined)
    throw new Cancelled()
  }
  if (!signal) return reader.read()
  const activeSignal = signal
  return new Promise((resolve, reject) => {
    let settled = false
    function finish(callback: () => void) {
      if (settled) return
      settled = true
      activeSignal.removeEventListener('abort', aborted)
      callback()
    }
    function aborted() {
      void reader.cancel().catch(() => undefined)
      finish(() => reject(new Cancelled()))
    }
    activeSignal.addEventListener('abort', aborted, { once: true })
    if (activeSignal.aborted) {
      aborted()
      return
    }
    reader.read().then(
      (result) => finish(() => resolve(result)),
      (error) => finish(() => reject(error)),
    )
  })
}

type ParserOptions = {
  cursor: string
  maxEventBytes: number
  minRetryMs: number
  maxRetryMs: number
  onRetry: (milliseconds: number) => void
  onEvent: (event: SSEEvent) => Promise<void>
}

class SSEParser {
  private readonly decoder = new TextDecoder()
  private buffer = ''
  private data = ''
  private eventType = ''
  private eventID: string

  constructor(private readonly options: ParserOptions) {
    this.eventID = options.cursor
  }

  async push(chunk: Uint8Array): Promise<void> {
    this.buffer += this.decoder.decode(chunk, { stream: true })
    this.enforceBound()
    await this.consume(false)
  }

  async finish(): Promise<void> {
    this.buffer += this.decoder.decode()
    await this.consume(true)
    this.buffer = ''
    this.data = ''
    this.eventType = ''
  }

  private enforceBound() {
    if (this.buffer.length + this.data.length > this.options.maxEventBytes) throw new ProtocolFailure()
  }

  private async consume(final: boolean) {
    while (this.buffer) {
      const carriage = this.buffer.indexOf('\r')
      const newline = this.buffer.indexOf('\n')
      let end = -1
      if (carriage >= 0 && newline >= 0) end = Math.min(carriage, newline)
      else end = Math.max(carriage, newline)
      if (end < 0) break
      if (!final && this.buffer[end] === '\r' && end === this.buffer.length - 1) break
      const line = this.buffer.slice(0, end)
      const width = this.buffer[end] === '\r' && this.buffer[end + 1] === '\n' ? 2 : 1
      this.buffer = this.buffer.slice(end + width)
      await this.line(line)
      this.enforceBound()
    }
    if (final && this.buffer) {
      const line = this.buffer
      this.buffer = ''
      await this.line(line)
    }
  }

  private async line(line: string) {
    if (!line) {
      if (!this.data) {
        this.eventType = ''
        return
      }
      const event = {
        id: this.eventID,
        event: this.eventType || 'message',
        data: this.data.slice(0, -1),
      }
      this.data = ''
      this.eventType = ''
      await this.options.onEvent(event)
      return
    }
    if (line.startsWith(':')) return
    const colon = line.indexOf(':')
    const field = colon < 0 ? line : line.slice(0, colon)
    let value = colon < 0 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    switch (field) {
      case 'data':
        this.data += value + '\n'
        break
      case 'event':
        this.eventType = value
        break
      case 'id':
        if (!value.includes('\0')) this.eventID = value
        break
      case 'retry':
        if (/^\d+$/.test(value)) {
          const parsed = Number(value)
          if (Number.isSafeInteger(parsed))
            this.options.onRetry(clamp(parsed, this.options.minRetryMs, this.options.maxRetryMs))
        }
        break
    }
  }
}

function isAbort(error: unknown, signal?: AbortSignal): boolean {
  return (
    error instanceof Cancelled ||
    signal?.aborted === true ||
    (error instanceof DOMException && error.name === 'AbortError')
  )
}

export async function runAuthenticatedSSE(options: AuthenticatedSSEOptions): Promise<SSEStop> {
  if (!options.url) throw new TypeError('An SSE URL is required.')
  const minimum = finitePositive(options.minRetryMs, defaultMinRetryMs)
  const maximum = Math.max(minimum, finitePositive(options.maxRetryMs, defaultMaxRetryMs))
  let baseRetry = clamp(finitePositive(options.initialRetryMs, defaultRetryMs), minimum, maximum)
  const maxEventBytes = finitePositive(options.maxEventBytes, defaultMaxEventBytes)
  // The server writes a comment every ten seconds even when there are no
  // events. Missing three heartbeats indicates a stalled transport.
  const idleTimeout = finitePositive(options.idleTimeoutMs, 30_000)
  const fetcher = options.fetch ?? fetch
  const wait = options.wait ?? defaultWait
  const random = options.random ?? Math.random
  let cursor = options.initialCursor ?? ''
  let attempt = 0

  function state(next: SSEClientState) {
    try {
      options.onState?.(next)
    } catch {
      // State observers cannot change delivery or expose authentication material.
    }
  }

  function stopped(reason: Exclude<SSEStopReason, 'unauthorized'>): SSEStop {
    state({ status: 'stopped', attempt, cursor, reason })
    return { reason, cursor }
  }

  function unauthorized(): SSEStop {
    cursor = ''
    state({ status: 'unauthorized', attempt, cursor })
    return { reason: 'unauthorized', cursor }
  }

  async function reconnect(reason: SSEReconnectReason): Promise<boolean> {
    attempt += 1
    const milliseconds = reconnectDelay(baseRetry, attempt, minimum, maximum, random)
    state({ status: 'reconnecting', attempt, cursor, retry_ms: milliseconds, reason })
    try {
      await wait(milliseconds, options.signal)
      return !options.signal?.aborted
    } catch (error) {
      if (isAbort(error, options.signal)) return false
      return false
    }
  }

  if (options.signal?.aborted) return stopped('cancelled')
  state({ status: 'connecting', attempt, cursor })

  while (!options.signal?.aborted) {
    const idle = new AbortController()
    const signal = options.signal ? AbortSignal.any([options.signal, idle.signal]) : idle.signal
    const watchdog = () => setTimeout(() => idle.abort(), idleTimeout)
    let response: Response
    let timer = watchdog()
    try {
      const headers = new Headers(await options.headers?.())
      if (options.signal?.aborted) return stopped('cancelled')
      if (!headers.has('Accept')) headers.set('Accept', 'text/event-stream')
      response = await fetcher(resumeURL(options.url, cursor), {
        method: 'GET',
        headers,
        signal,
        cache: 'no-store',
        credentials: 'same-origin',
        redirect: 'error',
      })
    } catch (error) {
      if (options.signal?.aborted || (!idle.signal.aborted && isAbort(error)))
        return stopped('cancelled')
      clearTimeout(timer)
      if (!(await reconnect(idle.signal.aborted ? 'idle' : 'network'))) return stopped('cancelled')
      continue
    } finally {
      clearTimeout(timer)
    }

    if (!response.ok) void response.body?.cancel().catch(() => undefined)
    if (response.status === 401 || response.status === 403) return unauthorized()
    if (response.status === 409) {
      return stopped('stale-cursor')
    }
    if (response.status === 204) return stopped('server-stop')
    if (!response.ok || !response.body) {
      if (!(await reconnect('http'))) return stopped('cancelled')
      continue
    }
    const type = response.headers.get('Content-Type')?.split(';')[0].trim().toLowerCase()
    if (type && type !== 'text/event-stream') {
      void response.body.cancel().catch(() => undefined)
      return stopped('protocol-error')
    }

    state({ status: 'live', attempt, cursor })
    const reader = response.body.getReader()
    const parser = new SSEParser({
      cursor,
      maxEventBytes,
      minRetryMs: minimum,
      maxRetryMs: maximum,
      onRetry(milliseconds) {
        baseRetry = milliseconds
      },
      async onEvent(event) {
        if (event.event === 'access-revoked') throw new AccessRevoked()
        if (event.event === 'unavailable') throw new ServiceUnavailable()
        try {
          await options.onEvent(event)
        } catch {
          throw new HandlerFailure()
        }
        cursor = event.id
        attempt = 0
      },
    })
    try {
      while (true) {
        timer = watchdog()
        const chunk = await readWithCancellation(reader, signal)
        clearTimeout(timer)
        if (chunk.done) break
        await parser.push(chunk.value)
      }
      await parser.finish()
    } catch (error) {
      clearTimeout(timer)
      void reader.cancel().catch(() => undefined)
      if (options.signal?.aborted || (!idle.signal.aborted && isAbort(error)))
        return stopped('cancelled')
      if (error instanceof AccessRevoked) return unauthorized()
      if (error instanceof ProtocolFailure) return stopped('protocol-error')
      if (error instanceof HandlerFailure) return stopped('handler-error')
      const reason =
        error instanceof ServiceUnavailable ? 'unavailable' : idle.signal.aborted ? 'idle' : 'network'
      if (!(await reconnect(reason))) return stopped('cancelled')
      continue
    } finally {
      reader.releaseLock()
    }

    if (!(await reconnect('eof'))) return stopped('cancelled')
  }
  return stopped('cancelled')
}
