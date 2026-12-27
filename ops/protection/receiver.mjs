// Local synthetic webhook recipient for the protection lab.
// It accepts only the small, structured notification schema and records
// each delivery once across restarts. There is no external forwarding.
import {
  closeSync,
  constants,
  fstatSync,
  fsyncSync,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  writeFileSync,
} from 'node:fs'
import { createServer } from 'node:http'
import { isAbsolute, join } from 'node:path'
import { parseArgs } from 'node:util'

const summaries = {
  auth_denials:
    'Application records confirm refused sign-ins on this route. Review the related traffic. The cause remains unknown.',
  admin_change:
    'An application record describes administrative access or a role change. Check the approved changes.',
  api_errors:
    'The service recorded an availability or latency change. Check deployment and gateway evidence.',
  availability_failed:
    'Two consecutive local application checks did not confirm readiness. Public availability is unknown.',
  file_review:
    'A monitored file needs review. Check the release and file access with the service owner.',
  service_stopped: 'The service reported a stop. Check maintenance and current availability.',
  visibility_lost: 'Telemetry is incomplete. Check the source and the last successful read.',
  unexpected_process: 'A process needs review. Check the service owner and deployment history.',
  cloud_change:
    'The audit source recorded a request to change a resource. Its outcome is unknown. Check the approval and resulting state.',
  container_restarts:
    'The container source recorded repeated restarts. Check the deployment and service health.',
}

const fields = [
  'version',
  'delivery_id',
  'workspace',
  'service',
  'receiver',
  'kind',
  'case_id',
  'rule',
  'route',
  'severity',
  'created_at',
  'summary',
]

function canonical(message) {
  if (
    !message ||
    message.version !== 1 ||
    Object.keys(message).length !== fields.length ||
    fields.slice(1).some((key) => typeof message[key] !== 'string')
  )
    return null
  const slug = /^[a-z][a-z0-9_-]{0,39}$/
  if (
    !/^[a-f0-9]{64}$/.test(message.delivery_id) ||
    !/^svc-[a-z][a-z0-9_-]{0,39}$/.test(message.workspace) ||
    !slug.test(message.service) ||
    !slug.test(message.receiver) ||
    !['high', 'medium', 'low'].includes(message.severity) ||
    !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(message.created_at)
  )
    return null
  if (message.kind === 'test') {
    if (
      message.case_id ||
      message.rule ||
      message.route ||
      message.severity !== 'low' ||
      message.summary !== 'Blue SOC notification channel test. No incident or action was created.'
    )
      return null
  } else {
    if (
      !['incident', 'recovery'].includes(message.kind) ||
      !/^case-[a-f0-9]{24}$/.test(message.case_id) ||
      !Object.hasOwn(summaries, message.rule) ||
      (message.route && !/^\/[A-Za-z0-9_./:{}-]{0,95}$/.test(message.route)) ||
      message.route.includes('..') ||
      message.route.includes('//')
    )
      return null
    const localCheck = message.rule === 'availability_failed'
    if (
      (localCheck || message.rule === 'file_review') &&
      (message.route || message.severity !== (message.kind === 'incident' ? 'medium' : 'low'))
    )
      return null
    const recovery = localCheck
      ? 'The local application confirmed readiness again. Public availability is unknown.'
      : message.rule === 'file_review'
        ? 'A later file observation matched the approved digest. Review the case before closure.'
        : 'The observed condition has cleared. Review the case before closure.'
    const expected = message.kind === 'incident' ? summaries[message.rule] : recovery
    if (message.summary !== expected) return null
  }
  return JSON.stringify(Object.fromEntries(fields.map((key) => [key, message[key]])))
}

function journal(dir) {
  const cap = 4 * 1024 * 1024
  mkdirSync(dir, { mode: 0o700, recursive: true })
  const info = lstatSync(dir)
  if (!info.isDirectory() || info.uid !== process.getuid() || info.mode & 0o077) throw new Error()
  const file = join(dir, 'receipts.jsonl')
  const fd = openSync(
    file,
    constants.O_RDWR |
      constants.O_CREAT |
      constants.O_APPEND |
      constants.O_NOFOLLOW |
      constants.O_NONBLOCK,
    0o600,
  )
  const stats = fstatSync(fd)
  if (
    !stats.isFile() ||
    stats.uid !== process.getuid() ||
    stats.nlink !== 1 ||
    stats.mode & 0o077 ||
    stats.size > cap
  )
    throw new Error()
  const seen = new Map()
  const data = readFileSync(fd, 'utf8')
  if (data && !data.endsWith('\n')) throw new Error()
  for (const line of data.split('\n')) {
    if (!line) continue
    const { received_at, ...item } = JSON.parse(line)
    const body = canonical(item)
    if (!body || seen.has(item.delivery_id) || !Number.isFinite(Date.parse(received_at)))
      throw new Error()
    seen.set(item.delivery_id, body)
  }
  const directory = openSync(dir, constants.O_RDONLY | constants.O_DIRECTORY)
  fsyncSync(directory)
  closeSync(directory)
  let size = stats.size
  let failed = false
  return {
    count: () => seen.size,
    close: () => closeSync(fd),
    record(item, key) {
      const body = canonical(item)
      if (!body || key !== item.delivery_id) return 400
      if (seen.has(key)) return seen.get(key) === body ? 200 : 409
      const row = JSON.stringify({ ...item, received_at: new Date().toISOString() }) + '\n'
      const bytes = Buffer.byteLength(row)
      if (failed || size + bytes > cap) return 507
      try {
        writeFileSync(fd, row)
        fsyncSync(fd)
      } catch {
        failed = true
        return 507
      }
      size += bytes
      seen.set(key, body)
      return 202
    },
  }
}

function start() {
  const { values } = parseArgs({ options: { port: { type: 'string' }, dir: { type: 'string' } } })
  const port = Number(values.port)
  if (
    !isAbsolute(values.dir) ||
    !Number.isInteger(port) ||
    port < 1024 ||
    port > 65535 ||
    typeof process.getuid !== 'function' ||
    !constants.O_NOFOLLOW
  )
    throw new Error()
  const sink = journal(values.dir)
  const server = createServer(
    { maxHeaderSize: 8192, headersTimeout: 3000, requestTimeout: 3000 },
    async (req, res) => {
      function finish(code, data = {}) {
        res.writeHead(code, {
          'Content-Type': 'application/json',
          'Cache-Control': 'no-store',
          Connection: 'close',
        })
        res.end(JSON.stringify(data))
      }
      if (req.headers.host !== '127.0.0.1:' + port || req.socket.remoteAddress !== '127.0.0.1')
        return finish(400)
      if (req.method === 'GET' && req.url === '/health')
        return finish(200, { ready: true, received: sink.count() })
      if (
        req.method !== 'POST' ||
        req.url !== '/notify' ||
        req.headers['content-type'] !== 'application/json'
      )
        return finish(400)
      const len = Number(req.headers['content-length'])
      if (!Number.isInteger(len) || len < 1 || len > 4096) return finish(413)
      try {
        const chunks = []
        for await (const chunk of req) chunks.push(chunk)
        const message = JSON.parse(Buffer.concat(chunks).toString('utf8'))
        const status = sink.record(message, req.headers['idempotency-key'])
        finish(status, { accepted: status === 200 || status === 202, duplicate: status === 200 })
      } catch {
        finish(400)
      }
    },
  )
  server.maxConnections = 8
  server.on('error', () => {
    console.error('Local notification receiver unavailable')
    process.exitCode = 1
  })
  server.on('close', () => sink.close())
  const stop = () => server.close()
  process.once('SIGTERM', stop)
  process.once('SIGINT', stop)
  server.listen(port, '127.0.0.1', () => console.log('Local notification receiver ready'))
}

try {
  process.umask(0o077)
  start()
} catch {
  console.error('Use --port PORT --dir PRIVATE_ABSOLUTE_DIRECTORY with a valid local receipt journal')
  process.exitCode = 1
}
