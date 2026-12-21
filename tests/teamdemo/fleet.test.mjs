import assert from 'node:assert/strict'
import { test } from 'node:test'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'
import path from 'node:path'

test(
  'Team Fleet launcher isolates live accounts and retains the receiver across restarts',
  { timeout: 60000 },
  async () => {
    const dir = await mkdtemp('/tmp/blue-fleet-launch-')
    const env = {
      PATH: process.env.PATH,
      HOME: dir,
      BLUE_TEAM_FLEET_ROOT: dir,
      TEAM_PORT: '0',
      TEAM_FLEET_LISTEN: '127.0.0.1:0',
    }
    const launch = async () => {
      const child = spawn(process.execPath, ['ops/team/demo.mjs', '--fleet'], {
        env,
        stdio: ['ignore', 'pipe', 'pipe'],
      })
      const closed = once(child, 'close')
      let log = ''
      for (const pipe of [child.stdout, child.stderr]) pipe.on('data', (b) => (log += b))
      try {
        let base
        for (let i = 0; i < 200; i++) {
          base = log.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
          if (base || child.exitCode !== null) break
          await delay(100)
        }
        assert.ok(base, 'private launcher did not start')
        const tokens = new Set()
        for (const id of ['admin', 'analyst', 'analyst2', 'viewer']) {
          const token = (await readFile(path.join(dir, 'credentials', id + '.token'), 'utf8')).trim()
          assert.match(token, /^[a-f0-9]{64}$/)
          tokens.add(token)
          const headers = {
            Authorization: 'Bearer ' + token,
            'X-Workspace': 'fleet-main',
            Origin: base,
            'Content-Type': 'application/json',
          }
          const api = async (route, options = {}) =>
            fetch(base + '/api/v1/' + route, {
              ...options,
              headers,
              redirect: 'error',
              signal: AbortSignal.timeout(5000),
            })
          const state = await (await api('state')).json()
          assert.equal(state.actor, id)
          assert.equal(state.role, id === 'analyst2' ? 'analyst' : id)
          assert.equal(state.team_live, true)
          assert.equal(state.profile, 'team')
          assert.deepEqual(state.workspaces, ['fleet-main'])
          assert.equal(state.count, 0)
          assert.equal((await api('session')).status, 200)
          const devices = await (await api('fleet?limit=50')).json()
          assert.deepEqual(devices.devices, [])
          assert.equal(devices.has_more, false)
          if (id !== 'admin')
            assert.equal((await api('fleet/grants', { method: 'POST', body: '{}' })).status, 403)
        }
        assert.equal(tokens.size, 4)
        return await readFile(path.join(dir, 'access.json'), 'utf8')
      } finally {
        if (child.exitCode === null) child.kill('SIGTERM')
        const [code] = await closed
        assert.equal(code, 0, 'launcher failed')
      }
    }
    try {
      const original = await launch()
      assert.equal(await launch(), original)
    } finally {
      await rm(dir, { recursive: true, force: true })
    }
  },
)
