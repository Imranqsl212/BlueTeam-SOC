import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { spawnSync } from 'node:child_process'
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'

const read = (path) => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
const source = read('ops/install/lite.sh')
const digest = (input) => createHash('sha256').update(input).digest('hex')
const command =
  'curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/b90a12b59626ced5dac3a13a90c7e699abef2903/ops/install/lite.sh | sh -s -- --start'
const platforms = [
  ['Darwin', 'arm64', 'darwin-arm64'],
  ['Linux', 'aarch64', 'linux-arm64'],
  ['Linux', 'x86_64', 'linux-amd64'],
]
test('Each quickstart uses the reviewed installer, demo and animation', () => {
  for (const file of ['README.md', 'README.ru.md']) {
    const text = read(file)
    assert.equal(text.split(command).length, 2)
    assert.match(text.slice(0, 1300), /https:\/\/imranqsl212\.github\.io\/BlueTeam-SOC\//)
    assert.match(text.slice(0, 1300), /docs\/screenshots\/walkthrough\.gif/)
  }
  assert.equal(digest(source), '163223bc2c261cdf8827792f130aed5fdf4c0bc8412677df0f7d71bfbc386022')
  const hashes = [...source.matchAll(/expected=([a-f0-9]{64}) /g)].map((m) => m[1])
  assert.equal(new Set(hashes).size, 3)
  for (const hash of hashes) assert.ok(read('docs/lite-preview.md').includes(hash))
})

// Run the real platform dispatch and SHA check against a local synthetic tarball.
// Substituting one pin at a time also checks that the other two cannot match.
function sandbox(t, os, cpu) {
  const home = mkdtempSync(join(tmpdir(), 'lite home '))
  t.after(() => rmSync(home, { force: true, recursive: true }))
  const bin = join(home, 'tools')
  mkdirSync(bin)
  const stub = (name, body) =>
    writeFileSync(join(bin, name), '#!/bin/sh\n' + body + '\n', { mode: 0o700 })
  stub('uname', 'case "$1" in -s) echo ' + os + ' ;; -m) echo ' + cpu + ' ;; *) exit 3 ;; esac')
  stub(
    'curl',
    'echo "$@" > "$HOME/request"\nwhile [ "$1" != -o ]; do [ "$#" -gt 0 ] || exit 1; shift; done\ncp "$HOME/example.tar.gz" "$2"',
  )
  const run = (script, args = []) =>
    spawnSync('sh', ['-s', '--', ...args], {
      input: script,
      encoding: 'utf8',
      timeout: 8000,
      cwd: home,
      env: { HOME: home, PATH: bin + ':/usr/bin:/bin', COPYFILE_DISABLE: '1' },
    })
  return { home, dest: join(home, '.blue-soc'), run }
}
for (const [os, cpu, target] of platforms)
  test('Install, start and preserve ' + target, (t) => {
    const { home, dest, run } = sandbox(t, os, cpu)
    mkdirSync(join(home, 'bin'))
    writeFileSync(join(home, 'NOTICE'), 'Synthetic fixture')
    writeFileSync(join(home, 'bin/bluesoc'), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o700 })
    const archive = join(home, 'example.tar.gz')
    assert.equal(
      spawnSync('tar', ['-czf', archive, 'bin/bluesoc', 'NOTICE'], {
        cwd: home,
        env: { ...process.env, COPYFILE_DISABLE: '1' },
      }).status,
      0,
    )
    const pin = source.split('platform=' + target + '\n')[1].match(/expected=([a-f0-9]{64})/)[1]
    const testSource = source.replace(pin, digest(readFileSync(archive)))
    const rejected = run(source, ['--archive', archive])
    assert.notEqual(rejected.status, 0)
    assert.match(rejected.stderr, /SHA-256 mismatch/)
    assert.equal(existsSync(dest), false)
    const result = run(testSource, ['--start'])
    assert.equal(result.status, 0, result.stderr)
    assert.ok(result.stdout.endsWith('start\n-home\n' + dest + '/data\n-port\n0\n'))
    const request = readFileSync(join(home, 'request'), 'utf8')
    assert.ok(
      request.endsWith(
        'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.1/blue-soc-lite-' +
          target +
          '.tar.gz\n',
      ),
    )
    assert.equal(statSync(dest).mode & 0o777, 0o700)
    writeFileSync(join(dest, 'data'), 'keep')
    assert.notEqual(run(testSource).status, 0)
    assert.equal(readFileSync(join(dest, 'data'), 'utf8'), 'keep')
    assert.deepEqual(
      readdirSync(home).filter((x) => x.startsWith('.blue-soc-download.')),
      [],
    )
  })
test('Unsupported architectures, invalid arguments and existing links stop before download', (t) => {
  const a = sandbox(t, 'Darwin', 'x86_64')
  assert.match(a.run(source).stderr, /No Lite preview/)
  const b = sandbox(t, 'Linux', 'x86_64')
  assert.match(b.run(source, ['--force']).stderr, /Usage/)
  symlinkSync(join(b.home, 'absent'), b.dest)
  assert.match(b.run(source).stderr, /Left unchanged/)
  for (const { home } of [a, b]) assert.equal(existsSync(join(home, 'request')), false)
})
