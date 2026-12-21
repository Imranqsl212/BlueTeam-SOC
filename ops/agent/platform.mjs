// Offline builders only. The setup smoke test never launches either payload.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const [platform, output, option] = process.argv.slice(2)
assert(
  /^(windows|darwin|linux)-(amd64|arm64)$/.test(platform) &&
    output &&
    (process.argv.length === 4 || (process.argv.length === 5 && option === '--smoke')),
  'Use platform.mjs OS-ARCH NEW_DIRECTORY [--smoke]',
)
const [os, arch] = platform.split('-')
const native =
  (process.platform === 'win32' ? 'windows' : process.platform) +
  '-' +
  (process.arch === 'x64' ? 'amd64' : process.arch)
if (option) assert.equal(native, platform, 'Use the native OS and architecture for --smoke')
const out = resolve(output)
assert(!existsSync(out), 'Select a new directory for each build')
const env = {
  ...process.env,
  GOOS: os,
  GOARCH: arch,
  CGO_ENABLED: '0',
  GOFLAGS: '',
  GOWORK: 'off',
  GOTOOLCHAIN: 'local',
  GOPROXY: 'off',
}
const run = (cmd, args) => execFileSync(cmd, args, { cwd: root, env, stdio: 'inherit' })
const stage = mkdtempSync(join(tmpdir(), 'blue-platform-'))
const suffix = os === 'windows' ? '.exe' : ''
const product = (role) => 'bluesoc-' + role + suffix
const file = (role) => join(stage, product(role))
const sha = (name) => createHash('sha256').update(readFileSync(name)).digest('hex')
const goBuild = (role) =>
  run('go', [
    'build',
    '-mod=readonly',
    '-trimpath',
    '-buildvcs=false',
    '-o',
    file(role),
    './cmd/bluesoc-' + role,
  ])
try {
  goBuild('agent')
  if (os === 'windows') goBuild('endpoint')
  else {
    const triple =
      (arch === 'amd64' ? 'x86_64' : 'aarch64') +
      (os === 'linux' ? '-unknown-linux-musl' : '-apple-darwin')
    if (os === 'linux')
      env['CARGO_TARGET_' + triple.toUpperCase().replaceAll('-', '_') + '_LINKER'] = 'rust-lld'
    const cache = resolve(env.CARGO_TARGET_DIR || join(root, '.work/endpoint-build'))
    run('cargo', [
      'build',
      '--offline',
      '--locked',
      '--release',
      '--manifest-path',
      'endpoint/Cargo.toml',
      '--target-dir',
      cache,
      '--target',
      triple,
    ])
    copyFileSync(join(cache, triple, 'release', product('endpoint')), file('endpoint'))
  }
  run(process.execPath, [
    'ops/agent/build.mjs',
    '--os',
    os,
    '--arch',
    arch,
    '--agent',
    file('agent'),
    '--endpoint',
    file('endpoint'),
    '--out',
    file('setup'),
  ])
  if (option) {
    const testDir = join(stage, 'installed')
    for (const command of ['install', 'verify', 'remove']) {
      run(file('setup'), [command, '-dir', testDir])
      if (command === 'remove') assert(!existsSync(testDir))
      else
        for (const role of ['agent', 'endpoint'])
          assert.equal(sha(join(testDir, product(role))), sha(file(role)))
    }
    console.log(platform, 'native setup smoke PASS')
  }
  for (const name of ['LICENSE', 'NOTICE', 'third_party/go.LICENSE'])
    copyFileSync(join(root, name), join(stage, basename(name)))
  copyFileSync(join(root, 'docs/endpoint-install.md'), join(stage, 'agents.md'))
  const names = readdirSync(stage).sort()
  assert.equal(names.length, 7)
  const manifest = names.map((name) => sha(join(stage, name)) + '  ' + name + '\n').join('')
  writeFileSync(join(stage, 'SHA256SUMS'), manifest, { flag: 'wx' })
  mkdirSync(out, { mode: 0o700 })
  for (const name of [...names, 'SHA256SUMS']) {
    const src = join(stage, name),
      dst = join(out, name)
    writeFileSync(dst, readFileSync(src), {
      flag: 'wx',
      mode: name.startsWith('bluesoc-') ? 0o700 : 0o600,
    })
    assert.equal(sha(src), sha(dst))
  }
} finally {
  rmSync(stage, { recursive: true, force: true })
}
