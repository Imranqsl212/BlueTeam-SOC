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
import { offlineInstaller, writeKit } from '../../ops/install/offline.mjs'

const read = (path) => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
const source = read('ops/install/lite.sh')
const digest = (input) => createHash('sha256').update(input).digest('hex')
const command =
  'curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/30551e583b7d5133bfc771ae8ce5340e99d1c118/ops/install/lite.sh | sh -s -- --start'
const platforms = [
  ['Darwin', 'arm64', 'darwin-arm64'],
  ['Darwin', 'x86_64', 'darwin-amd64'],
  ['Linux', 'aarch64', 'linux-arm64'],
  ['Linux', 'x86_64', 'linux-amd64'],
]
test('Each quickstart uses the reviewed installer, demo and animation', () => {
  for (const file of ['README.md', 'README.ru.md']) {
    const text = read(file)
    assert.equal(text.split(command).length, 2)
    const snippets = [...text.matchAll(/```powershell\n([^\n]+)\n```/gu)]
    assert.equal(snippets.length, 1)
    const [, ps] = snippets[0]
    assert.equal(digest(ps + '\n'), '2ce5495da13f73b5bf82763ae7ee525be764452f50521c7619279de61067f8ce')
    assert(ps.includes('6a6d949c57d00cdb84ef9982fabb1a4bfa1551f4c233eac331d14f62e5b1edf0'))
    assert(ps.includes('/v0.2.0-rc.2/blue-soc-lite-windows-amd64.zip'))
    assert.doesNotMatch(ps, /\b(?:iex|Invoke-Expression|Set-ExecutionPolicy|Bypass)\b/iu)
    assert.match(text.slice(0, 1300), /https:\/\/imranqsl212\.github\.io\/BlueTeam-SOC\//)
    assert.match(text.slice(0, 1300), /docs\/screenshots\/walkthrough\.gif/)
  }
  assert.equal(digest(source), '615c4df8bf3d089ec0fcd423474ffbbf17c7f9d9283246cceeb25553429e1dbe')
  const hashes = [...source.matchAll(/expected=([a-f0-9]{64}) /g)].map((m) => m[1])
  assert.equal(new Set(hashes).size, platforms.length)
  for (const hash of hashes) assert.ok(read('docs/lite-preview.md').includes(hash))
})

test('Windows backups stand alone and upgrades keep the verified endpoint pair', () => {
  const commands = [
    "$Lite = Join-Path $env:LOCALAPPDATA 'BlueSOC-Lite'",
    String.raw`& "$Lite\app\bluesoc.exe" backup -db "$Lite\data\evidence.db" -file "$Lite\data\backup-01.db"`,
  ].join('\n')
  for (const file of ['ops/windows/RUN.md', 'docs/lite-preview.md']) {
    const snippets = [...read(file).matchAll(/```powershell\n([\s\S]*?)\n```/gu)]
    assert(
      snippets.some(([, body]) => body === commands),
      'standalone backup in ' + file,
    )
  }
  const guide = read('docs/upgrades.md')
  assert.doesNotMatch(guide, /--status/u)
  for (const step of [
    'update -from ./tools -dir ./next',
    'verify -dir ./next',
    'recover -from ./tools -dir ./next',
  ]) {
    assert(guide.includes(step) && read('docs/endpoint-install.md').includes(step), step)
  }
})

// Run the real platform dispatch and SHA check against a local synthetic tarball.
// Substituting one pin at a time also checks that all the other pins remain distinct.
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
    writeFileSync(join(home, 'SOURCE_REVISION'), '080669dc3fc9591f64a8bee89be3b62099e86e7b\n')
    writeFileSync(join(home, 'bin/bluesoc'), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o700 })
    const archive = join(home, 'example.tar.gz')
    assert.equal(
      spawnSync('tar', ['-czf', archive, 'bin/bluesoc', 'NOTICE', 'SOURCE_REVISION'], {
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
    const wrong = run(testSource.replace('080669dc3fc9591f64a8bee89be3b62099e86e7b', '0'.repeat(40)), [
      '--archive',
      archive,
    ])
    assert.equal(wrong.status, 1)
    assert.match(wrong.stderr, /Unexpected Lite source revision/)
    assert(!existsSync(dest))
    const result = run(testSource, ['--start'])
    assert.equal(result.status, 0, result.stderr)
    assert.ok(result.stdout.endsWith('start\n-home\n' + dest + '/data\n-port\n0\n'))
    const request = readFileSync(join(home, 'request'), 'utf8')
    assert.ok(
      request.endsWith(
        'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-lite-' +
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
  const a = sandbox(t, 'Linux', 's390x')
  assert.match(a.run(source).stderr, /No Lite preview/)
  const b = sandbox(t, 'Linux', 'x86_64')
  assert.match(b.run(source, ['--force']).stderr, /Usage/)
  symlinkSync(join(b.home, 'absent'), b.dest)
  assert.match(b.run(source).stderr, /Left unchanged/)
  for (const { home } of [a, b]) assert.equal(existsSync(join(home, 'request')), false)
})
// Exercise each shell dispatch path with synthetic program bytes. Real
// executable, data and upgrade checks live in lite-native.mjs.
for (const [os, cpu, target] of platforms)
  test('Private kit checks local bytes without a download for ' + target, (t) => {
    const { home, dest, run } = sandbox(t, os, cpu)
    const rev = 'a'.repeat(40)
    const name = 'blue-soc-lite-' + target + '.tar.gz'
    const archive = join(home, name)
    mkdirSync(join(home, 'bin'))
    writeFileSync(join(home, 'NOTICE'), 'Synthetic fixture')
    writeFileSync(join(home, 'SOURCE_REVISION'), rev + '\n')
    writeFileSync(join(home, 'bin/bluesoc'), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o700 })
    assert.equal(
      spawnSync('tar', ['-czf', name, 'bin/bluesoc', 'NOTICE', 'SOURCE_REVISION'], {
        cwd: home,
        env: { ...process.env, COPYFILE_DISABLE: '1' },
      }).status,
      0,
    )
    const expected = digest(readFileSync(archive))
    assert.throws(() => writeKit(home, target, rev, '0'.repeat(64)), /archive changed/u)
    assert.throws(() => offlineInstaller(target, rev, '1'))
    assert.throws(() => offlineInstaller(target, rev + '!', expected))
    assert.throws(() => offlineInstaller('mac', rev, expected))
    const other = target === 'linux-arm64' ? 'linux-amd64' : 'linux-arm64'
    assert.match(run(offlineInstaller(other, rev, expected)).stderr, /private kit requires/u)
    const link = join(home, 'linked.tar.gz')
    symlinkSync(archive, link)
    assert.match(
      run(offlineInstaller(target, rev, expected), ['--archive', link]).stderr,
      /local Lite archive/u,
    )
    const first = writeKit(home, target, rev, expected)
    const second = writeKit(home, target, rev, expected)
    assert.notEqual(second.kit, first.kit)
    const invoke = (kit, args = []) =>
      spawnSync('sh', [join(kit, 'install.sh'), ...args], {
        cwd: home,
        encoding: 'utf8',
        timeout: 8000,
        env: { HOME: home, PATH: join(home, 'tools') + ':/usr/bin:/bin', COPYFILE_DISABLE: '1' },
      })
    const sums = readFileSync(join(first.kit, 'SHA256SUMS'), 'utf8').trimEnd().split('\n')
    assert.equal(sums.length, 4)
    for (const line of sums) {
      const [pin, file] = line.split('  ')
      assert.equal(pin, digest(readFileSync(join(first.kit, file))))
    }
    assert.equal(first.installer_sha256, digest(readFileSync(join(first.kit, 'install.sh'))))
    assert.equal(first.archive_sha256, expected)
    assert.match(invoke(writeKit(home, target, 'b'.repeat(40), expected).kit).stderr, /source revision/u)
    writeFileSync(join(second.kit, name), 'changed')
    assert.match(invoke(second.kit).stderr, /SHA-256 mismatch/u)
    assert(!existsSync(dest))
    const success = invoke(first.kit, ['--start'])
    assert.equal(success.status, 0, success.stderr)
    assert(success.stdout.endsWith('start\n-home\n' + dest + '/data\n-port\n0\n'))
    writeFileSync(join(dest, 'data'), 'keep')
    assert.match(invoke(first.kit).stderr, /Left unchanged/u)
    assert.equal(readFileSync(join(dest, 'data'), 'utf8'), 'keep')
    assert(!existsSync(join(home, 'request')))
    assert.deepEqual(
      readdirSync(home).filter((file) => file.startsWith('.blue-soc-download.')),
      [],
    )
  })
