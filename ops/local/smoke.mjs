// Invoke only on a fresh, locally produced package after its allowlist check.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, rmSync, readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { once } from 'node:events'
import { createInterface } from 'node:readline'

const target = execFileSync('go', ['env', 'GOOS', 'GOARCH'], { encoding: 'utf8' })
  .trim()
  .split(/\s+/)
  .join('-')
const archive = 'release/blue-soc-lite-' + target + '.tar.gz'
const digest = createHash('sha256').update(readFileSync(archive)).digest('hex')
assert.equal(readFileSync(archive + '.sha256', 'utf8'), digest + '  ' + archive + '\n')
const cwd = mkdtempSync(join(tmpdir(), 'blue-soc-release-'))
try {
  execFileSync('tar', ['-xzf', archive, '-C', cwd], { env: { ...process.env, LC_ALL: 'C' } })
  const proc = spawn('./bin/bluesoc', ['serve', '-port', '0'], {
    cwd,
    stdio: ['ignore', 'pipe', 'inherit'],
  })
  const exited = once(proc, 'exit')
  const kill = setTimeout(() => proc.kill('SIGKILL'), 15000)
  try {
    const lines = createInterface({ input: proc.stdout })
    const [line] = await Promise.race([
      once(lines, 'line'),
      exited.then(() => {
        throw Error('Release did not start')
      }),
    ])
    const url = line.match(/http:\/\/127\.0\.0\.1:[0-9]+$/)?.[0]
    assert.ok(url)
    const read = async (path) => {
      const res = await fetch(url + path, {
        headers: { 'X-Workspace': 'demo-third-export' },
        redirect: 'error',
        signal: AbortSignal.timeout(5000),
      })
      assert.equal(res.status, 200)
      return res
    }
    assert.match(await (await read('/')).text(), /app\.js/)
    assert.ok((await (await read('/app.js')).text()).length > 1000)
    assert.equal((await (await read('/health')).json()).status, 'ready')
    const state = await (await read('/api/v1/state')).json()
    assert.equal(state.count, 8)
    assert.equal(state.cases.length, 1)
    assert.equal(state.cases[0].alerts.length, 3)
    console.log('Extracted release serves its embedded client, 8 events and 3 alerts.')
  } finally {
    proc.kill('SIGTERM')
    const [code] = await exited
    clearTimeout(kill)
    assert.equal(code, 0)
  }
} finally {
  rmSync(cwd, { recursive: true, force: true })
}
