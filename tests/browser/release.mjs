// node tests/browser/release.mjs --online | --directory <verified release files>
// Use the shipped binary for the browser tests, without a source build.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright-core'

const root = fileURLToPath(new URL('../../', import.meta.url))
const url = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/'
const manifestSHA = '065dd4252e6b2f945f19f77fa75ef11d54123c579e54a8d3350dddb7cabce031'
const revision = '080669dc3fc9591f64a8bee89be3b62099e86e7b'
const win = process.platform === 'win32'
const target =
  (win ? 'windows' : process.platform) + '-' + (process.arch === 'x64' ? 'amd64' : process.arch)
assert.match(target, /^(windows-amd64|(darwin|linux)-(arm64|amd64))$/)
if (process.env.EXPECTED_TARGET) assert.equal(target, process.env.EXPECTED_TARGET)
const archive = 'blue-soc-lite-' + target + (win ? '.zip' : '.tar.gz')
const online = process.argv[2] === '--online'
assert(
  online ? process.argv.length === 3 : process.argv[2] === '--directory' && process.argv.length === 4,
)

async function verified(name, expected) {
  let bytes
  if (online) {
    const r = await fetch(url + name, { signal: AbortSignal.timeout(180000) })
    assert(r.ok && r.url.startsWith('https://'), 'Release fetch failed for ' + name)
    bytes = Buffer.from(await r.arrayBuffer())
  } else {
    bytes = await readFile(resolve(process.argv[3], name))
  }
  assert.equal(
    createHash('sha256').update(bytes).digest('hex'),
    expected,
    'Unexpected SHA-256 for ' + name,
  )
  return bytes
}

const manifest = (await verified('SHA256SUMS', manifestSHA)).toString('ascii')
async function payload(name) {
  const rows = manifest
    .trimEnd()
    .split('\n')
    .filter((line) => line.slice(64) === '  ' + name)
  assert.equal(rows.length, 1, 'Missing or repeated release entry')
  return verified(name, rows[0].slice(0, 64))
}

const installer = win ? 'install-windows.ps1' : 'install.sh'
const kit = await payload(archive)
const setup = await payload(installer)
process.umask(0o077)
const dir = await mkdtemp(join(tmpdir(), 'blue-browser-'))
try {
  for (const [name, bytes] of [
    [archive, kit],
    [installer, setup],
  ])
    await writeFile(join(dir, name), bytes, { flag: 'wx', mode: 0o600 })
  // Use the same offline install and directory layout as the recovery guide.
  // Keep the offline script and the destination separate. PowerShell and
  // its archive module need the normal Windows directory environment.
  const local = win ? join(dir, 'Local') : dir
  if (win) await mkdir(local)
  const opts = {
    cwd: dir,
    env: {
      PATH: process.env.PATH,
      HOME: dir,
      TMPDIR: dir,
      ...(win
        ? {
            SystemRoot: process.env.SystemRoot,
            WINDIR: process.env.WINDIR,
            ComSpec: process.env.ComSpec,
            PROCESSOR_ARCHITECTURE: process.env.PROCESSOR_ARCHITECTURE,
            PATHEXT: process.env.PATHEXT,
            USERPROFILE: dir,
            LOCALAPPDATA: local,
            TEMP: dir,
            TMP: dir,
            APPDATA: local,
            SystemDrive: process.env.SystemDrive,
            ProgramData: process.env.ProgramData,
            ProgramFiles: process.env.ProgramFiles,
            'ProgramFiles(x86)': process.env['ProgramFiles(x86)'],
            ProgramW6432: process.env.ProgramW6432,
          }
        : {}),
    },
    timeout: 45000,
  }
  const install = win
    ? spawnSync(
        'pwsh.exe',
        ['-NoProfile', '-NonInteractive', '-File', join(dir, installer), '-Archive', join(dir, archive)],
        opts,
      )
    : spawnSync('sh', [installer, '--archive', archive], opts)
  if (install.status !== 0) {
    // Report only known categories. Child messages can include local paths.
    const categories = [
      'running scripts is disabled',
      'cannot be loaded',
      'not digitally signed',
      '64-bit PowerShell',
      'fixed drive',
      'local folder without links',
      'already exists',
      'SHA-256 mismatch',
      'Get-FileHash',
      'Expand-Archive',
      'could not find',
      'access is denied',
    ]
    const message = (install.stderr || '').toString().toLowerCase()
    const reason = categories.find((s) => message.includes(s.toLowerCase()))
    assert.fail('Offline install failed: ' + (reason || install.error?.code || 'unclassified exit'))
  }
  const base = join(local, win ? 'BlueSOC-Lite' : '.blue-soc', 'app')
  assert.equal((await readFile(join(base, 'SOURCE_REVISION'), 'ascii')).trim(), revision)
  const binary = win ? join(base, 'bluesoc.exe') : join(base, 'bin/bluesoc')
  console.log('Verified', target, revision)
  for (const engine of ['chromium', 'firefox', 'webkit']) {
    for (const [name, args] of [
      ['static-demo', []],
      ['first-run', [binary]],
    ]) {
      const result = spawnSync(process.execPath, ['tests/browser/' + name + '.mjs', ...args, engine], {
        cwd: root,
        env: { ...process.env, BROWSER_PATH: process.env.BROWSER_PATH || chromium.executablePath() },
        stdio: 'inherit',
        timeout: 180000,
      })
      if (result.status !== 0) {
        console.error('FAIL', target, engine, name, result.error?.code || result.signal || result.status)
        process.exitCode = 1
      }
    }
  }
} finally {
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
