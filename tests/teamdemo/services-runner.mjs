// Own every process, database and credential. Never inherit an application,
// home, model or PostgreSQL configuration from the calling account.
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { existsSync, mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { port, until } from '../../ops/protection/processes.mjs'
import { serviceAccounts } from '../../ops/team/services.mjs'
import { api } from '../protection/client.mjs'

export function command(env, tool, args, ok = true) {
  const result = spawnSync(tool, args, { env, encoding: 'utf8', timeout: 60000, maxBuffer: 2 ** 20 })
  assert.ok(
    !result.error && result.signal === null && (ok ? result.status === 0 : result.status > 0),
    tool + ' ' + args[0] + ' exited unexpectedly',
  )
  return result.stdout.trim()
}
export async function deployment(t) {
  const parent = realpathSync(mkdtempSync('/tmp/blue-teams-'))
  const root = join(parent, 'first')
  const used = new Set()
  const next = () => port(used)
  const env = {
    PATH: process.env.PATH,
    HOME: parent,
    LC_ALL: 'C',
    TEAM_PORT: '0',
    BLUE_TEAM_SERVICES_ROOT: root,
    BLUE_TEAM_SERVICES_FLEET: '127.0.0.1:' + (await next()),
    BLUE_TEAM_SERVICES_INBOXES: [await next(), await next()].join(','),
  }
  const running = new Map()
  function stopped(dir) {
    return ['app.sock', 'pgdata/postmaster.pid', 'socket/.s.PGSQL.15437', '.team-services-busy'].every(
      (name) => !existsSync(join(dir, name)),
    )
  }
  t.after(async () => {
    for (const [proc] of running)
      if (proc.exitCode === null && proc.signalCode === null) proc.kill('SIGTERM')
    for (const { closed, dir } of running.values()) {
      const status = await closed
      assert.ok(status !== null && stopped(dir), 'Keeping incomplete Team Services set for review')
    }
    rmSync(parent, { recursive: true, force: true })
  })
  const launch = async (override = {}, selector = false) => {
    const environment = { ...env, ...override }
    const dir = environment.BLUE_TEAM_SERVICES_ROOT
    const proc = spawn(
      process.execPath,
      ['ops/team/demo.mjs', selector ? '--services-model' : '--services'],
      {
        env: environment,
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    )
    const closed = once(proc, 'close').then(([code]) => code)
    running.set(proc, { closed, dir })
    let log = ''
    for (const stream of [proc.stdout, proc.stderr]) {
      stream.setEncoding('utf8')
      stream.on('data', (s) => {
        log = (log + s).slice(-8192)
      })
    }
    const site = { team: { tokens: new Map() }, dir, env: environment }
    site.origin = await until(
      async () => {
        const origin = log.match(/Blue SOC Team · (http:\/\/127\.0\.0\.1:\d+)/)?.[1]
        if (proc.exitCode !== null || proc.signalCode !== null) {
          const step = /Port [0-9]+ is unavailable/.test(log)
            ? 'port check'
            : /Private demo token/.test(log)
              ? 'panel'
              : /ready to accept connections/.test(log)
                ? 'database startup'
                : 'preflight'
          throw Error('Private Team Services stopped during ' + step)
        }
        if (!origin) await delay(60)
        return origin
      },
      'isolated Team Services startup',
      30000,
    )
    for (const [actor] of serviceAccounts) {
      const secret = readFileSync(join(dir, 'credentials', actor + '.token'), 'utf8').trim()
      assert.ok(/^[0-9a-f]{64}$/.test(secret), 'unexpected credential format')
      assert.ok(!log.includes(secret), 'credential in launch output')
      site.team.tokens.set(actor, secret)
    }
    assert.equal(new Set(site.team.tokens.values()).size, serviceAccounts.length)
    site.as = (user, workspace = 'svc-ops') => api(site, user, workspace)
    site.stop = async () => {
      command(environment, 'make', ['-s', 'team-services-stop'])
      assert.equal(await closed, 0)
      assert.ok(stopped(dir))
      running.delete(proc)
    }
    site.list = (service) =>
      JSON.parse(
        command(environment, 'bin/blue-inbox', [
          'list',
          '-dir',
          join(dir, 'inbox-' + service),
          '-json',
          '-all',
        ]),
      )
    return site
  }
  return { launch, parent, root, env, stopped }
}
