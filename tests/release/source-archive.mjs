// Independent, offline rehearsal for the public source archive. This checker
// inspects only archive members, extracts them into a private temporary tree,
// and never publishes or contacts a package registry.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync } from 'node:fs'
import { chmod, lstat, mkdir, mkdtemp, readFile, rm, utimes, writeFile } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { gunzipSync } from 'node:zlib'

const root = process.cwd()
const archivePath = path.join(root, 'release/blue-soc-source.tar.gz')
const checksumPath = archivePath + '.sha256'
const sharedCache = process.env.BLUE_SOC_REHEARSAL_CACHE
const npmCache = sharedCache ? path.join(sharedCache, 'npm') : path.join(root, '.work/npm')
const maxArchiveBytes = 64 * 1024 * 1024
const maxExpandedBytes = 128 * 1024 * 1024
const maxMemberBytes = 32 * 1024 * 1024
const maxMembers = 5_000
const blockSize = 512
const endpointFixture = 'internal/readers/testdata/endpoint.jsonl'
const reviewedLogFixture = 'internal/readers/testdata/auth.log'
const revisionMember = 'SOURCE_REVISION'
const fixtureDigests = new Map([
  [
    'internal/serviceinput/testdata/cloudflare.jsonl',
    '6d6df9adb9ca4b5456ac1f4a9b9e88cd734e251e71457fc89e265288bb961c90',
  ],
  [
    'internal/serviceinput/testdata/app.jsonl',
    '49ceb01a6cec9b38f259b64f50eea48b395894dc0647415cae38c2d4a8d8616f',
  ],
  [
    'internal/serviceinput/testdata/cloudtrail.jsonl',
    '211e138f29ffa08af3d907c41e57bc453fd803a85d0f46174316a0b93b00adc6',
  ],
  [
    'internal/serviceinput/testdata/docker.jsonl',
    '369bb306f5a1e1d3798c4b0e8891090f0687a090b6353c49eef864ffbb9e94c5',
  ],
  [
    'internal/serviceinput/testdata/linux.jsonl',
    '7bbee6727e850d6f0105e0a3b620c9e865630aedc7a3f3bcb5fe212a0d6d7664',
  ],
  [
    'internal/serviceinput/testdata/nginx.jsonl',
    '5df7da780d0ab107fd545635f7d63b7fe2127705b129291879281b5e9543eb3d',
  ],
  [endpointFixture, '7f7bdd1edcf2a4bdea9fd4675aaf46029d1693a961ba8a7accfbca05897450f2'],
  [reviewedLogFixture, 'cbff88a676d6a305259a742bd5aede1edcc56f96c3a7dc59f3c6e1521a9d79e3'],
])

const serviceFiles = [
  'ops/protection/blue-lab',
  'ops/protection/gateway/linux/blue-gateway-lab',
  'ops/service-inbox/blue-inbox.service',
  'ops/service-input/agent.service',
  'ops/service-input/bluesoc-service',
  'ops/service-vps/blue-soc-vps.service',
  ...Array.from(fixtureDigests.keys()).filter((name) => name.startsWith('internal/serviceinput/')),
]
const serviceCommands = [
  'check_pair.go',
  'check_pair_test.go',
  'prepare_export.go',
  'prepare_export_test.go',
]
const requiredMembers = new Set([
  ...serviceFiles,
  ...serviceCommands,
  'docs/openapi-services.yaml',
  'internal/app/service_connect.go',
  'internal/app/service_connect_test.go',
  'internal/app/service_file_browser_test.go',
  'internal/app/service_file_check.go',
  'internal/app/service_file_check_test.go',
  'internal/app/service_fleet_integrity_test.go',
  'internal/serviceinput/fleet_integrity.go',
  'internal/servicesignals/file.go',
  'docs/service-integrity.md',
  'docs/service-integrity.ru.md',
  'docs/one-site.md',
  'docs/one-site.ru.md',
  'docs/team-services.md',
  'docs/team-services.ru.md',
  'tests/protection/film.mjs',
  'tests/protection/record.mjs',
  'tests/protection/tour.css',
  'tests/protection/tour.mjs',
  'tests/protection/tour-check.mjs',
  'tests/protection/verify.mjs',
  'tests/protection/withdraw.mjs',
  'ops/install/lite.sh',
  'ops/install/offline.mjs',
  'tests/community/lite-native.mjs',
  'tests/community/lite-pair.mjs',
  'tests/browser/services-receipt.mjs',
  'tests/browser/services-delivery-follow.mjs',
  'web/src/services/delivery-follow.test.mjs',
  'tests/browser/services-sources.mjs',
  'tests/browser/services-file.mjs',
  'tests/browser/services-file-live.mjs',
  'web/src/services/source-connect.test.mjs',
  'tests/community/install.test.mjs',
  'tests/serviceinput/verify-agent.py',
  'tests/serviceinput/test_package.py',
  'tests/serviceinput/acceptance_store_linux_test.go',
  'tests/serviceinput/control_linux_test.go',
  'tests/serviceinput/service_file_linux_test.go',
  'docs/service-input-build.md',
  'tests/teamdemo/services-api.mjs',
  'tests/teamdemo/services-edge.mjs',
  'ops/ci/services-native.yml',
  'docs/private-install.md',
  'docs/private-install.ru.md',
  'ops/install/lite.ps1',
  'tests/windows/lite.ps1',
  'ops/windows/package.py',
  'ops/windows/RUN.md',
  'tests/windows/test_package.py',
  '.github/workflows/lite-windows.yml',
  '.gitattributes',
  'docs/gallery.md',
  'tests/browser/walkthrough.mjs',
  'internal/bundle/replay.go',
  'internal/bundle/roundtrip_test.go',
  'internal/app/file_revision.go',
  'internal/app/file_revision_test.go',
  'docs/screenshots/raw.png',
  'docs/screenshots/saved.png',
  'docs/screenshots/passed.png',
  'docs/screenshots/trace.png',
  'README.md',
  'README.ru.md',
  'RUN.md',
  revisionMember,
  'LICENSE',
  'NOTICE',
  'SECURITY.md',
  'CONTRIBUTING.md',
  'CHANGELOG.md',
  'CODE_OF_CONDUCT.md',
  'MAINTAINERS.md',
  'VERSIONING.md',
  'docs/release.md',
  'docs/AI_MATRIX.md',
  'docs/PLATFORMS.md',
  'docs/screenshots/case.mp4',
  'docs/demo/index.html',
  'docs/screenshots/walkthrough.gif',
  'docs/screenshots/case.en.srt',
  'docs/screenshots/case.ru.srt',
  'docs/brand/mark-dark.svg',
  'docs/brand/mark-light.svg',
  'docs/brand/icon.svg',
  'docs/screenshots/comparison.png',
  'docs/screenshots/missed.png',
  'docs/screenshots/enrollment.png',
  'docs/screenshots/decision-evidence.png',
  'docs/screenshots/report.png',
  'docs/release-gates.json',
  'docs/support-matrix.json',
  'docs/supported-platforms.md',
  'docs/KNOWN_LIMITATIONS.md',
  'requests.go',
  'requests_test.go',
  'cmd/release-check/main.go',
  'internal/releasegate/check.go',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
  'endpoint/src/main.rs',
  'endpoint/src/lib.rs',
  endpointFixture,
])

const allowedTopLevel = new Set([
  ...serviceCommands,
  '.github',
  '.gitattributes',
  '.gitignore',
  '.prettierrc',
  'CHANGELOG.md',
  'CODE_OF_CONDUCT.md',
  'CONTRIBUTING.md',
  'LICENSE',
  'Makefile',
  'MAINTAINERS.md',
  'NOTICE',
  'README.md',
  'README.ru.md',
  'RUN.md',
  'SECURITY.md',
  revisionMember,
  'VERSIONING.md',
  'cmd',
  'docs',
  'endpoint',
  'go.mod',
  'go.sum',
  'integration_test.go',
  'fleet.go',
  'lock_unix.go',
  'lock_windows.go',
  'recovery.go',
  'recovery_test.go',
  'requests.go',
  'requests_test.go',
  'start.go',
  'start_test.go',
  'internal',
  'main.go',
  'ops',
  'package-lock.json',
  'package.json',
  'profiles.go',
  'profiles_test.go',
  'testdata',
  'tests',
  'third_party',
  'tsconfig.json',
  'web',
])

const sourceSuffixes = [
  '.go',
  '.rs',
  '.toml',
  '.lock',
  '.ts',
  '.tsx',
  '.mjs',
  '.css',
  '.py',
  '.sh',
  '.md',
  '.yml',
  '.yaml',
  '.LICENSE',
  '.NOTICE',
]

const allowedSpecialMembers = new Set([
  ...serviceFiles,
  'ops/install/lite.ps1',
  'tests/windows/lite.ps1',
  '.github/workflows/verify.yml',
  '.gitattributes',
  '.gitignore',
  '.prettierrc',
  'LICENSE',
  'Makefile',
  'NOTICE',
  revisionMember,
  'go.mod',
  'go.sum',
  'package-lock.json',
  'package.json',
  'tsconfig.json',
  'web/index.html',
  'docs/benchmark.txt',
  'docs/screenshots/case.mp4',
  'docs/demo/index.html',
  'docs/screenshots/walkthrough.gif',
  'docs/screenshots/case.en.srt',
  'docs/screenshots/case.ru.srt',
  'docs/brand/mark-dark.svg',
  'docs/brand/mark-light.svg',
  'docs/brand/icon.svg',
  'docs/release-gates.json',
  'docs/support-matrix.json',
  'docs/contributing/testdata/print-preview/events.jsonl',
  'docs/contributing/testdata/print-preview/expected.json',
  'docs/contributing/testdata/print-preview/rule.yml',
  'internal/app/lessons/authentication.jsonl',
  'internal/app/lessons/maintenance.jsonl',
  'internal/app/lessons/keys.json',
  'internal/app/lessons/questions.json',
  'internal/readers/testdata/auth.log',
  'internal/readers/testdata/cloudtrail.jsonl',
  'internal/readers/testdata/endpoint.jsonl',
  'internal/readers/testdata/suricata.jsonl',
  'internal/readers/testdata/sysmon.jsonl',
  'internal/readers/testdata/wazuh.jsonl',
  'internal/readers/testdata/zeek.jsonl',
  'ops/artifacts/.gitignore',
  'ops/artifacts/example/notice.yar',
  'ops/artifacts/example/review.jsonl',
  'ops/artifacts/example/synthetic.txt',
  'ops/evtx/.gitignore',
  'ops/evtx/testdata/projected.jsonl',
  'ops/requirements.txt',
  'testdata/held-out/events.jsonl',
  'testdata/third-export/events.jsonl',
  'testdata/third-export/rule-a.yml',
  'testdata/third-export/rule-b.yml',
  'tests/oracle/held-out.json',
  'tests/oracle/third-export.json',
  'web/src/intel/illustrative.json',
])

for (const name of [
  'academy',
  'comparison',
  'decision-evidence',
  'enrollment',
  'missed',
  'raw',
  'saved',
  'passed',
  'trace',
  'report',
  'data',
  'investigation',
  'reopened',
  'review',
  'search',
  'team-notes',
  'team-review',
  'administration-access',
  'administration-audit',
  'administration-retention-preview',
]) {
  allowedSpecialMembers.add('docs/screenshots/' + name + '.png')
}

const forbiddenComponents = new Set([
  '.git',
  '.work',
  '.data',
  'node_modules',
  'target',
  '__pycache__',
  '.cache',
  'cache',
  '.npm',
  '.cargo',
  '.rustup',
  'credentials',
  'secrets',
  'private',
  'private-data',
  'telemetry-data',
  'uploads',
  'models',
  'model-cache',
])

const forbiddenFileSuffixes = [
  '.db',
  '.db3',
  '.sqlite',
  '.sqlite3',
  '.wal',
  '.shm',
  '.dump',
  '.dmp',
  '.log',
  '.trace',
  '.prof',
  '.token',
  '.secret',
  '.pem',
  '.key',
  '.p12',
  '.pfx',
  '.jks',
  '.keystore',
  '.gguf',
  '.ggml',
  '.safetensors',
  '.onnx',
  '.pt',
  '.pth',
]

const archiveSuffixes = [
  '.tar',
  '.tar.gz',
  '.tgz',
  '.zip',
  '.7z',
  '.rar',
  '.gz',
  '.bz2',
  '.xz',
  '.zst',
  '.jar',
  '.war',
  '.whl',
  '.deb',
  '.rpm',
  '.dmg',
  '.iso',
]

function sha256(data) {
  return createHash('sha256').update(data).digest('hex')
}

function boundedAppend(current, chunk, maximum) {
  const next = current + chunk
  return next.length <= maximum ? next : next.slice(0, maximum)
}

async function run(command, args, { cwd = root, env = process.env, timeout = 60_000 } = {}) {
  const outputLimit = 1024 * 1024
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd, env, stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = ''
    let stderr = ''
    let outputBytes = 0
    let overflow = false
    let timedOut = false
    const read = (stream) => (chunk) => {
      outputBytes += chunk.length
      if (outputBytes > outputLimit) {
        overflow = true
        child.kill('SIGTERM')
        return
      }
      if (stream === 'stdout') stdout = boundedAppend(stdout, chunk, outputLimit)
      else stderr = boundedAppend(stderr, chunk, outputLimit)
    }
    child.stdout.on('data', read('stdout'))
    child.stderr.on('data', read('stderr'))
    child.once('error', reject)
    const timer = setTimeout(() => {
      timedOut = true
      child.kill('SIGTERM')
      setTimeout(() => child.kill('SIGKILL'), 3_000).unref()
    }, timeout)
    child.once('close', (code, signal) => {
      clearTimeout(timer)
      resolve({ code, signal, stdout, stderr, overflow, timedOut })
    })
  })
}

function assertCommand(result, label) {
  assert.equal(result.timedOut, false, label + ' timed out')
  assert.equal(result.overflow, false, label + ' exceeded its output bound')
  assert.equal(result.signal, null, label + ' terminated by ' + result.signal)
  assert.equal(result.code, 0, label + ' failed:\n' + result.stdout + result.stderr)
}

function cString(block, offset, length) {
  const field = block.subarray(offset, offset + length)
  const zero = field.indexOf(0)
  const end = zero === -1 ? field.length : zero
  if (zero !== -1) {
    assert(
      field.subarray(zero).every((byte) => byte === 0),
      'tar string has nonzero NUL padding',
    )
  }
  return field.subarray(0, end).toString('utf8')
}

function octal(block, offset, length, label) {
  const field = block.subarray(offset, offset + length)
  assert.equal(field[0] & 0x80, 0, label + ' uses a non-USTAR base-256 number')
  const text = field
    .toString('ascii')
    .replace(/[\0 ]+$/u, '')
    .replace(/^ +/u, '')
  if (!text) return 0
  assert.match(text, /^[0-7]+$/u, label + ' is not canonical octal')
  const value = Number.parseInt(text, 8)
  assert(Number.isSafeInteger(value), label + ' exceeds the safe integer range')
  return value
}

function headerChecksum(block) {
  let sum = 0
  for (let index = 0; index < block.length; index += 1) {
    sum += index >= 148 && index < 156 ? 0x20 : block[index]
  }
  return sum
}

function validateMemberPath(name) {
  assert(name.length > 0 && name.length <= 255, 'tar member path length is invalid')
  assert(!name.startsWith('/') && !name.startsWith('\\'), 'absolute tar member path')
  assert(!/^[A-Za-z]:/u.test(name), 'drive-qualified tar member path')
  assert(!name.includes('\\'), 'tar member path uses a backslash')
  assert.equal(path.posix.normalize(name), name, 'tar member path is not canonical: ' + name)
  assert(!['docs/starter-issues.md', 'docs/launch-draft.md'].includes(name), 'internal draft in source')
  const components = name.split('/')
  assert(
    components.every((component) => component && component !== '.' && component !== '..'),
    'tar member path contains an empty, dot or parent component: ' + name,
  )
  assert(allowedTopLevel.has(components[0]), 'tar member is outside the public allowlist: ' + name)
  for (const component of components) {
    assert(!forbiddenComponents.has(component.toLowerCase()), 'forbidden path component: ' + name)
  }

  const lower = name.toLowerCase()
  const base = components.at(-1).toLowerCase()
  assert(!archiveSuffixes.some((suffix) => lower.endsWith(suffix)), 'nested archive member: ' + name)
  assert(!(base === '.env' || base.startsWith('.env.')), 'environment file member: ' + name)
  assert(
    !/^(access|credentials?)(-[^.]+)?\.json$/u.test(base),
    'credential or access-policy member: ' + name,
  )
  assert(
    !/^(id_(rsa|dsa|ecdsa|ed25519)|authorized_keys|private[-_.]?key|secret[-_.]?key|api[-_.]?key|access[-_.]?token|refresh[-_.]?token)(\.|$)/u.test(
      base,
    ),
    'credential key or token member: ' + name,
  )
  if (name !== reviewedLogFixture) {
    assert(
      !forbiddenFileSuffixes.some((suffix) => lower.endsWith(suffix)),
      'database, log, token, key, model or private artifact member: ' + name,
    )
  }
  assert(
    allowedSpecialMembers.has(name) || sourceSuffixes.some((suffix) => name.endsWith(suffix)),
    'member type is not independently allowlisted: ' + name,
  )
}

function parseTar(expanded) {
  assert.equal(expanded.length % blockSize, 0, 'expanded tar length is not block aligned')
  const entries = []
  const names = new Set()
  let offset = 0
  let ended = false
  let totalBytes = 0
  while (offset + blockSize <= expanded.length) {
    const header = expanded.subarray(offset, offset + blockSize)
    if (header.every((byte) => byte === 0)) {
      assert(
        offset + blockSize * 2 <= expanded.length &&
          expanded.subarray(offset + blockSize, offset + blockSize * 2).every((byte) => byte === 0),
        'tar is missing its second end-of-archive block',
      )
      assert(
        expanded.subarray(offset).every((byte) => byte === 0),
        'tar has nonzero data after its end-of-archive marker',
      )
      ended = true
      break
    }

    assert.equal(cString(header, 257, 6), 'ustar', 'member does not use a USTAR header')
    assert.equal(cString(header, 263, 2), '00', 'member has an unsupported USTAR version')
    assert.equal(
      octal(header, 148, 8, 'header checksum'),
      headerChecksum(header),
      'tar header checksum mismatch',
    )
    const namePart = cString(header, 0, 100)
    const prefix = cString(header, 345, 155)
    const name = prefix ? prefix + '/' + namePart : namePart
    validateMemberPath(name)
    assert(!names.has(name), 'duplicate tar member: ' + name)
    names.add(name)

    const type = header[156]
    assert(type === 0 || type === 0x30, 'non-regular tar member type for ' + name)
    assert.equal(cString(header, 157, 100), '', 'regular member has a link target: ' + name)
    const mode = octal(header, 100, 8, 'mode')
    assert(mode === 0o644 || mode === 0o755, 'member mode is not sanitized: ' + name)
    assert.equal(octal(header, 108, 8, 'uid'), 0, 'member uid is not sanitized: ' + name)
    assert.equal(octal(header, 116, 8, 'gid'), 0, 'member gid is not sanitized: ' + name)
    assert.equal(octal(header, 136, 12, 'mtime'), 0, 'member mtime is not reproducible: ' + name)
    assert.equal(cString(header, 265, 32), '', 'member uname is not sanitized: ' + name)
    assert.equal(cString(header, 297, 32), '', 'member gname is not sanitized: ' + name)
    assert.equal(octal(header, 329, 8, 'device major'), 0, 'member has a device major: ' + name)
    assert.equal(octal(header, 337, 8, 'device minor'), 0, 'member has a device minor: ' + name)

    const size = octal(header, 124, 12, 'size')
    assert(size <= maxMemberBytes, 'tar member exceeds its size bound: ' + name)
    const contentStart = offset + blockSize
    const contentEnd = contentStart + size
    const paddedEnd = contentStart + Math.ceil(size / blockSize) * blockSize
    assert(paddedEnd <= expanded.length, 'tar member is truncated: ' + name)
    assert(
      expanded.subarray(contentEnd, paddedEnd).every((byte) => byte === 0),
      'tar member has nonzero padding: ' + name,
    )
    totalBytes += size
    assert(totalBytes <= maxExpandedBytes, 'tar member payload exceeds its aggregate bound')
    entries.push({ name, mode, data: expanded.subarray(contentStart, contentEnd) })
    assert(entries.length <= maxMembers, 'tar member count exceeds its bound')
    offset = paddedEnd
  }
  assert(ended, 'tar has no end-of-archive marker')
  assert(entries.length > 0, 'source archive is empty')
  for (const required of requiredMembers) {
    assert(names.has(required), 'required source archive member is missing: ' + required)
  }
  for (const [name, digest] of fixtureDigests) {
    const entry = entries.find((candidate) => candidate.name === name)
    assert(entry, 'reviewed synthetic fixture is missing: ' + name)
    assert.equal(sha256(entry.data), digest, 'reviewed synthetic fixture digest changed: ' + name)
  }
  return { entries, totalBytes }
}

function scanDeveloperPaths(entries) {
  // Build this value without embedding the forbidden absolute prefix in the
  // checker itself, keeping the scan meaningful if tooling is packaged later.
  const developerHomePrefix = '/' + ['Users', ''].join('/')
  const needles = [
    { label: 'developer home prefix', data: Buffer.from(developerHomePrefix) },
    { label: 'current workspace path', data: Buffer.from(root) },
  ]
  const decoder = new TextDecoder('utf-8', { fatal: true })
  let textFiles = 0
  for (const entry of entries) {
    for (const needle of needles) {
      assert.equal(entry.data.indexOf(needle.data), -1, entry.name + ' contains ' + needle.label)
    }
    if (entry.data.includes(0)) continue
    try {
      decoder.decode(entry.data)
      textFiles += 1
    } catch {
      // Reviewed screenshots are binary. Absolute ASCII path bytes were still
      // checked above, so binary metadata cannot bypass the path scan.
    }
  }
  return textFiles
}

async function extract(entries, destination) {
  await mkdir(destination, { mode: 0o700 })
  for (const entry of entries) {
    const target = path.join(destination, ...entry.name.split('/'))
    const expectedPrefix = destination + path.sep
    assert(target.startsWith(expectedPrefix), 'extraction target escaped the temporary root')
    await mkdir(path.dirname(target), { recursive: true, mode: 0o700 })
    await writeFile(target, entry.data, { flag: 'wx', mode: entry.mode })
    await chmod(target, entry.mode)
    const metadata = await lstat(target)
    assert(metadata.isFile() && !metadata.isSymbolicLink(), 'extracted member is not regular')
  }
}

function compactLimitation(output, temporary) {
  const sanitized = output
    .replaceAll(root, '<workspace>')
    .replaceAll(temporary, '<temporary>')
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
  const important = sanitized.filter((line) => /ENOTCACHED|only-if-cached|cache miss/iu.test(line))
  return (important.length ? important : sanitized).slice(0, 3).join(' | ')
}

// Optional build caches belong to this operator and are external to
// both the archive and the extracted copy. Never inherit make flags,
// configuration files, test results or a working database.
async function sharedBuildArgs() {
  if (!sharedCache) return []
  assert(
    path.isAbsolute(sharedCache) && !/[\0-\x1f$#]/u.test(sharedCache),
    'expected an absolute build cache path',
  )
  const go = path.join(sharedCache, 'go')
  for (const dir of [sharedCache, npmCache, go]) {
    const item = await lstat(dir)
    assert(
      item.isDirectory() && item.uid === process.getuid() && !(item.mode & 0o077),
      'expected private, operator-owned build caches',
    )
  }
  return ['GOCACHE=' + go, 'GOFLAGS=-count=1']
}

async function cleanCopyRehearsal(checkout, temporary) {
  const args = await sharedBuildArgs()
  if (!existsSync(npmCache)) {
    return {
      npm_ci: 'SKIPPED_CACHE_MISSING',
      make_test: 'SKIPPED_DEPENDENCIES',
      limitation: 'Project-local offline npm cache directory is absent.',
    }
  }
  const home = path.join(temporary, 'home')
  const temp = path.join(temporary, 'tmp')
  await mkdir(home, { mode: 0o700 })
  await mkdir(temp, { mode: 0o700 })
  await writeFile(path.join(home, '.npmrc'), '', { mode: 0o600 })
  const environment = {
    PATH: process.env.PATH || '',
    HOME: home,
    TMPDIR: temp,
    LANG: 'C',
    LC_ALL: 'C',
    CI: '1',
    GOPROXY: 'off',
    GOSUMDB: 'off',
    npm_config_offline: 'true',
    npm_config_cache: npmCache,
    npm_config_audit: 'false',
    npm_config_fund: 'false',
    npm_config_update_notifier: 'false',
    npm_config_userconfig: path.join(home, '.npmrc'),
  }
  const npm = await run('npm', ['ci', '--offline', '--ignore-scripts', '--no-audit', '--no-fund'], {
    cwd: checkout,
    env: environment,
    timeout: 120_000,
  })
  assert.equal(npm.timedOut, false, 'clean-copy npm ci timed out')
  assert.equal(npm.overflow, false, 'clean-copy npm ci exceeded its output bound')
  if (npm.code !== 0) {
    const output = npm.stdout + npm.stderr
    if (/ENOTCACHED|only-if-cached|cache miss|not in cache/iu.test(output)) {
      return {
        npm_ci: 'SKIPPED_CACHE_MISS',
        make_test: 'SKIPPED_DEPENDENCIES',
        limitation: compactLimitation(output, temporary),
      }
    }
    assert.fail('clean-copy npm ci failed for a non-cache reason:\n' + output)
  }

  const goModuleCache = await run('go', ['env', 'GOMODCACHE'], {
    cwd: checkout,
    env: { ...process.env, GOPROXY: 'off', GOSUMDB: 'off' },
    timeout: 10_000,
  })
  assertCommand(goModuleCache, 'go module cache lookup')
  const goModuleCachePath = goModuleCache.stdout.trim()
  assert(path.isAbsolute(goModuleCachePath), 'go module cache path is not absolute')
  assert(existsSync(goModuleCachePath), 'offline go module cache is unavailable')
  environment.GOMODCACHE = goModuleCachePath
  const makeTest = await run('make', [...args, 'test'], {
    cwd: checkout,
    env: environment,
    timeout: 300_000,
  })
  assertCommand(makeTest, 'clean-copy make test')
  return { npm_ci: 'PASS', make_test: 'PASS', limitation: null }
}

async function reviewedInventory() {
  const listed = await run('sh', ['ops/linux/source.sh', '--list'], { timeout: 30_000 })
  assertCommand(listed, 'reviewed source inventory')
  const names = listed.stdout.split('\0').filter(Boolean)
  assert.equal(new Set(names).size, names.length, 'reviewed source inventory has duplicates')
  return names.toSorted()
}

async function reviewedGitIndex() {
  const listed = await run('git', ['ls-files', '--stage', '-z', '--'], { timeout: 30_000 })
  assertCommand(listed, 'Git index inventory')
  const entries = new Map()
  for (const record of listed.stdout.split('\0').filter(Boolean)) {
    const match = /^([0-9]{6}) ([0-9a-f]{40,64}) ([0-3])\t([\s\S]+)$/u.exec(record)
    assert(match, 'Git index contains a malformed entry')
    const [, mode, objectId, stage, name] = match
    assert.equal(stage, '0', 'Git index contains an unmerged entry: ' + name)
    assert(!entries.has(name), 'Git index contains a duplicate entry: ' + name)
    entries.set(name, { mode, objectId })
  }
  assert(entries.size > 0, 'Git index is empty')
  return entries
}

async function assertArchiveMatchesGitIndex(entries) {
  const index = await reviewedGitIndex()
  const formatResult = await run('git', ['rev-parse', '--show-object-format'], { timeout: 10_000 })
  assertCommand(formatResult, 'Git object format')
  const format = formatResult.stdout.trim()
  assert(format === 'sha1' || format === 'sha256', 'unsupported Git object format: ' + format)
  const headResult = await run('git', ['rev-parse', '--verify', 'HEAD'], { timeout: 10_000 })
  assertCommand(headResult, 'Git source revision')
  const head = headResult.stdout.trim()
  for (const entry of entries) {
    if (entry.name === revisionMember) {
      assert.equal(entry.mode, 0o644, 'source revision member mode is not sanitized')
      assert.equal(entry.data.toString('ascii'), `${head}\n`, 'source revision member is stale')
      continue
    }
    const expected = index.get(entry.name)
    assert(expected, 'archive member is absent from the Git index: ' + entry.name)
    assert(
      expected.mode === '100644' || expected.mode === '100755',
      'archive member is not a regular Git blob: ' + entry.name,
    )
    assert.equal(
      entry.mode,
      expected.mode === '100755' ? 0o755 : 0o644,
      'archive member mode differs from the Git index: ' + entry.name,
    )
    const objectId = createHash(format)
      .update(Buffer.from(`blob ${entry.data.length}\0`, 'utf8'))
      .update(entry.data)
      .digest('hex')
    assert.equal(objectId, expected.objectId, 'archive bytes differ from the Git index: ' + entry.name)
  }
}

async function assertUntrackedSourceIsExcluded() {
  const relative = 'docs/source-archive-untracked-negative-control.md'
  const sentinel = path.join(root, relative)
  assert.equal(existsSync(sentinel), false, 'untracked source negative-control path already exists')
  await writeFile(sentinel, 'private local operator note negative control\n', {
    flag: 'wx',
    mode: 0o600,
  })
  try {
    const inventory = await reviewedInventory()
    assert.equal(inventory.includes(relative), false, 'untracked local source entered the inventory')
  } finally {
    await rm(sentinel, { force: true })
  }
}

async function assertConcurrentSourceBuildIsRejected() {
  const release = path.join(root, 'release')
  const lock = path.join(release, '.blue-soc-source.lock')
  await mkdir(release, { recursive: true, mode: 0o700 })
  const holder = spawn(
    'python3',
    [
      '-I',
      '-B',
      '-c',
      'import fcntl, os, signal, sys; fd=os.open(sys.argv[1], os.O_RDWR|os.O_CREAT, 0o600); os.fchmod(fd, 0o600); fcntl.flock(fd, fcntl.LOCK_EX); print("ready", flush=True); signal.pause()',
      lock,
    ],
    { cwd: root, stdio: ['ignore', 'pipe', 'pipe'] },
  )
  await new Promise((resolve, reject) => {
    let output = ''
    const timeout = setTimeout(() => reject(new Error('source lock holder did not start')), 5_000)
    holder.stdout.on('data', (chunk) => {
      output += chunk.toString('utf8')
      if (output.includes('ready')) {
        clearTimeout(timeout)
        resolve()
      }
    })
    holder.once('error', (error) => {
      clearTimeout(timeout)
      reject(error)
    })
    holder.once('exit', (code) => {
      if (!output.includes('ready')) {
        clearTimeout(timeout)
        reject(new Error(`source lock holder exited early with ${code}`))
      }
    })
  })
  try {
    const concurrent = await run('sh', ['ops/linux/source.sh'], { timeout: 30_000 })
    assert.notEqual(concurrent.code, 0, 'concurrent source package build unexpectedly succeeded')
    assert.match(
      concurrent.stdout + concurrent.stderr,
      /already running/u,
      'concurrent source package failure did not identify the active owner',
    )
  } finally {
    holder.kill('SIGTERM')
    await new Promise((resolve) => {
      const timeout = setTimeout(resolve, 5_000)
      holder.once('close', () => {
        clearTimeout(timeout)
        resolve()
      })
    })
  }
}

assert(existsSync(path.join(root, 'ops/linux/source.sh')), 'Run from the Blue SOC repository root.')
// The packager discovers root Go files by glob. Each new name still needs review here.
assert.throws(
  () => validateMemberPath('requests_extra.go'),
  /outside the public allowlist/,
  'an unreviewed root Go file passed the source archive check',
)
const temporary = await mkdtemp(path.join(os.tmpdir(), 'bluesoc-source-archive-'))
try {
  await assertUntrackedSourceIsExcluded()
  const expectedInventory = await reviewedInventory()
  await assertConcurrentSourceBuildIsRejected()
  const built = await run('sh', ['ops/linux/source.sh'], { timeout: 60_000 })
  assertCommand(built, 'source archive build')

  const knownGoodArchive = await readFile(archivePath)
  const knownGoodChecksum = await readFile(checksumPath)
  const knownGoodDigest = sha256(knownGoodArchive)
  const preserved = await run('sh', ['ops/linux/source.sh'], { timeout: 60_000 })
  assertCommand(preserved, 'source archive previous-candidate preservation')
  const alternateArchive = Buffer.from('valid but not logically latest source candidate\n')
  const alternateDigest = sha256(alternateArchive)
  const alternateDirectory = path.join(root, 'release', `.blue-soc-previous-source-${alternateDigest}`)
  await mkdir(alternateDirectory, { mode: 0o700 })
  try {
    await writeFile(path.join(alternateDirectory, path.basename(archivePath)), alternateArchive, {
      mode: 0o600,
    })
    await writeFile(
      path.join(alternateDirectory, path.basename(checksumPath)),
      `${alternateDigest}  release/blue-soc-source.tar.gz\n`,
      { mode: 0o600 },
    )
    const future = new Date(Date.now() + 60_000)
    await utimes(alternateDirectory, future, future)
    assert.equal(
      await readFile(path.join(root, 'release/.blue-soc-previous-source-latest'), 'ascii'),
      `${knownGoodDigest}\n`,
      'source previous-candidate marker does not identify the logical latest pair',
    )
    await writeFile(archivePath, 'interrupted source archive replacement\n', { mode: 0o600 })
    const interrupted = await run('sh', ['ops/linux/source.sh'], {
      timeout: 60_000,
      env: { ...process.env, BLUESOC_TEST_FAIL_AFTER_SOURCE_ARCHIVE_REPLACE: '1' },
    })
    assert.notEqual(interrupted.code, 0, 'injected source pair replacement failure succeeded')
    assert.deepEqual(
      await readFile(archivePath),
      knownGoodArchive,
      'source archive rollback changed bytes',
    )
    assert.deepEqual(
      await readFile(checksumPath),
      knownGoodChecksum,
      'source checksum rollback changed bytes',
    )
  } finally {
    await rm(alternateDirectory, { recursive: true, force: true })
  }

  const archiveMetadata = await lstat(archivePath)
  const checksumMetadata = await lstat(checksumPath)
  assert(
    archiveMetadata.isFile() && !archiveMetadata.isSymbolicLink() && archiveMetadata.nlink === 1,
    'source archive must be one ordinary file',
  )
  assert(
    checksumMetadata.isFile() && !checksumMetadata.isSymbolicLink() && checksumMetadata.nlink === 1,
    'source checksum must be one ordinary file',
  )
  assert(archiveMetadata.size > 0 && archiveMetadata.size <= maxArchiveBytes, 'archive size bound')
  assert(checksumMetadata.size > 0 && checksumMetadata.size <= 1024, 'checksum size bound')

  const archive = await readFile(archivePath)
  const digest = sha256(archive)
  const checksum = await readFile(checksumPath, 'ascii')
  assert.equal(
    checksum,
    digest + '  release/blue-soc-source.tar.gz\n',
    'source archive checksum file does not match the exact artifact',
  )
  assert.equal(archive[0], 0x1f, 'source archive is not gzip')
  assert.equal(archive[1], 0x8b, 'source archive is not gzip')
  assert.equal(archive[2], 0x08, 'source archive uses an unsupported compression method')
  assert.equal(archive.readUInt32LE(4), 0, 'gzip timestamp is not reproducible')

  const expanded = gunzipSync(archive, { maxOutputLength: maxExpandedBytes })
  const parsed = parseTar(expanded)
  assert.deepEqual(
    parsed.entries.map((entry) => entry.name).toSorted(),
    expectedInventory,
    'source archive members differ from the reviewed Git inventory',
  )
  await assertArchiveMatchesGitIndex(parsed.entries)
  const textFiles = scanDeveloperPaths(parsed.entries)
  const checkout = path.join(temporary, 'checkout')
  await extract(parsed.entries, checkout)
  const cleanCopy = await cleanCopyRehearsal(checkout, temporary)

  console.log(
    JSON.stringify({
      status: 'PASS',
      structural: 'PASS',
      archive: 'release/blue-soc-source.tar.gz',
      sha256: digest,
      compressed_bytes: archive.length,
      member_count: parsed.entries.length,
      member_bytes: parsed.totalBytes,
      text_files_scanned: textFiles,
      reviewed_synthetic_log_exception: reviewedLogFixture,
      npm_ci: cleanCopy.npm_ci,
      make_test: cleanCopy.make_test,
      limitation: cleanCopy.limitation,
    }),
  )
} finally {
  await rm(temporary, { recursive: true, force: true })
}
