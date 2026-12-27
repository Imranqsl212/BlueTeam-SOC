// Separate loopback listeners and log files serve the two synthetic
// applications independently of the UI, model and gateway control client.
import { createServer } from 'node:http'
import { once } from 'node:events'
import { appendFileSync, writeFileSync, statSync } from 'node:fs'

export async function application(id, path) {
  if (!['shop', 'second'].includes(id)) throw new Error('Unknown test service')
  writeFileSync(path, '', { flag: 'wx', mode: 0o600 })
  const server = createServer(
    { maxHeaderSize: 8192, requestTimeout: 3000, headersTimeout: 2000 },
    (req, res) => {
      const started = performance.now()
      function respond(code) {
        res.writeHead(code, {
          'Content-Type': 'application/json',
          'Cache-Control': 'no-store',
          Connection: 'close',
        })
        res.end(JSON.stringify({ service: id, ready: code === 200 }))
      }
      // Direct readiness has no request ID and never counts as traffic.
      if (
        req.method === 'GET' &&
        req.url === '/healthz' &&
        req.socket.remoteAddress === '127.0.0.1' &&
        req.headers.host === '127.0.0.1:' + server.address().port
      ) {
        res.setHeader('X-Blue-SOC-Service', 'svc-lab/' + id + '/production')
        try {
          return respond(statSync(path).size < 8 * 1024 * 1024 ? 200 : 503)
        } catch {
          return respond(503)
        }
      }
      const rid = req.headers['x-request-id']
      if (
        req.socket.remoteAddress !== '127.0.0.1' ||
        req.headers.host !== id + '.test' ||
        !/^[0-9a-f]{32}$/.test(rid || '') ||
        !['/', '/api/login', '/api/orders'].includes(req.url) ||
        !['GET', 'POST'].includes(req.method)
      )
        return respond(400)
      try {
        if (statSync(path).size >= 8 * 1024 * 1024) return respond(503)
        const row = {
          id: rid,
          ts: new Date().toISOString(),
          request_id: rid,
          method: req.method,
          route: req.url,
          status: 200,
          latency_ms: Math.round(1000 * (performance.now() - started)) / 1000,
        }
        // These test requests do not represent user authentication.
        appendFileSync(path, JSON.stringify(row) + '\n')
        respond(200)
      } catch {
        respond(503)
      }
    },
  )
  server.maxConnections = 12
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  return server
}
