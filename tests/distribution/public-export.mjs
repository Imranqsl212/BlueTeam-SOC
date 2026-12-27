// node tests/distribution/public-export.mjs [--output .work/NAME.tar]
// Check committed source in memory. Only --output creates a local file.
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  closeSync,
  constants,
  fstatSync,
  fsyncSync,
  lstatSync,
  openSync,
  readSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const maxFiles = 4096
const maxMember = 2 << 20
const maxTar = 32 << 20
const hash = (bytes) => createHash('sha256').update(bytes).digest('hex')
class Blocked extends Error {}
function check(ok, code) {
  if (!ok) throw new Blocked(code)
}

export const attribution = [
  'LICENSE',
  'NOTICE',
  'third_party/yaml.NOTICE',
  ...['go', 'go-sqlite3', 'lib-pq', 'lucide-react', 'react', 'react-dom', 'scheduler', 'yaml'].map(
    (name) => 'third_party/' + name + '.LICENSE',
  ),
]
const guides = [
  'README.md',
  'README.ru.md',
  'RUN.md',
  'SECURITY.md',
  'docs/KNOWN_LIMITATIONS.md',
  'docs/collector.md',
  'docs/PLATFORMS.md',
  'docs/AI_MATRIX.md',
  'docs/quickstart/README.md',
  'docs/privacy.md',
  'docs/restore.md',
  'docs/troubleshooting.md',
  'docs/STATUS.md',
  'docs/private-install.md',
  'docs/private-install.ru.md',
]
const required = [
  'ops/install/lite.ps1',
  'tests/windows/lite.ps1',
  'ops/windows/package.py',
  'ops/windows/RUN.md',
  'tests/windows/test_package.py',
  '.github/workflows/lite-windows.yml',
  ...attribution,
  ...guides,
  'Makefile',
  'go.mod',
  'go.sum',
  'package.json',
  'package-lock.json',
  'tsconfig.json',
  'main.go',
  'fleet.go',
  'start.go',
  'cmd/bluesoc-agent/main.go',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
  'endpoint/src/main.rs',
  'endpoint/src/lib.rs',
  'web/index.html',
  'web/src/main.tsx',
]
const special = new Set([
  'docs/demo/index.html',
  ...required,
  '.gitignore',
  '.gitattributes',
  'docs/brand/mark-dark.svg',
  'docs/brand/mark-light.svg',
  'docs/brand/icon.svg',
  'internal/providers/adapters/models_test.go',
  '.prettierrc',
  'CHANGELOG.md',
  'CODE_OF_CONDUCT.md',
  'CONTRIBUTING.md',
  'MAINTAINERS.md',
  'VERSIONING.md',
  'docs/release-gates.json',
  'docs/support-matrix.json',
  'docs/daily-service.ru.md',
  'docs/local-trial.ru.md',
  'docs/portable.ru.md',
  'docs/fleet-quickstart.ru.md',
  'docs/one-site-folder.ru.md',
  'docs/one-site.ru.md',
  'docs/protection-lab.ru.md',
  'docs/rule-impact.ru.md',
  'docs/service-availability.ru.md',
  'docs/service-console.ru.md',
  'docs/service-gateway-cloudflare.ru.md',
  'docs/service-gateway-linux.ru.md',
  'docs/service-gateway.ru.md',
  'docs/service-inbox.ru.md',
  'docs/service-input-agent.ru.md',
  'docs/service-input-cloudflare.ru.md',
  'docs/service-input-exports.ru.md',
  'docs/service-input-fleet.ru.md',
  'docs/service-input-pair.ru.md',
  'docs/service-input.ru.md',
  'docs/service-integrity.ru.md',
  'docs/service-notify-channels.ru.md',
  'docs/service-notify.ru.md',
  'docs/service-vps-vm.ru.md',
  'docs/service-vps.ru.md',
  'docs/team-services-operations.ru.md',
  'docs/team-services.ru.md',
  'ops/ci/services-native.yml',
  'ops/protection/blue-lab',
  'ops/protection/gateway/linux/blue-gateway-lab',
  'ops/rules-kit/offline-guide.css',
  'ops/service-inbox/blue-inbox.service',
  'ops/service-input/agent.service',
  'ops/service-input/bluesoc-service',
  'ops/service-vps/blue-soc-vps.service',
  'tests/protection/test_kit.py',
  'tests/protection/tour.css',
  'tests/ruleskit/test_assembly.py',
  'tests/ruleskit/test_delivery.py',
  'tests/ruleskit/test_package.py',
  'tests/ruleskit/test_trial.py',
  'tests/serviceinbox/verify-linux.py',
  'tests/serviceinput/test_package.py',
  'tests/serviceinput/verify-agent.py',
  'tests/serviceinput/verify-installed.py',
  'tests/servicevps/test_vps_package.py',
  'tests/servicevps/verify-site.py',
  'tests/distribution/inspect.py',
  'tests/distribution/test_inspect.py',
  'tests/teamupgrade/verify.py',
  'tests/agentlab/upgrade.py',
  'ops/artifacts/.gitignore',
  'ops/evtx/.gitignore',
  'ops/requirements.txt',
  'internal/providers/adapters/models.go',
])
const omit = new Set([
  'AGENTS.md',
  'MASTER_PROMPT.md',
  'docs/launch-draft.md',
  'docs/starter-issues.md',
  'tests/evaluation/observatory-results.json',
])

// These 51 reviewed Git blobs include only the established synthetic fixtures,
// public documentation captures and benchmark. Check their inventory *before*
// archive reads content. A changed, added or removed member needs a new review.
const reviewed = (name) =>
  /^(docs\/(screenshots\/|contributing\/testdata\/|benchmark\.txt$)|internal\/(app\/lessons|readers\/testdata)\/|ops\/(artifacts\/example|evtx\/testdata)\/|testdata\/|tests\/(oracle\/.*\.json$|fleetlab\/benign\.yml$)|web\/src\/intel\/illustrative\.json$)/.test(
    name,
  )
const fixtureInventory = 'df95be20f6a3347e215a1013c55be187c83a091ad5f080df1f42558278de88ac'
// Keep the separate six synthetic service inputs pinned before reading the TAR.
// Their individual SHA-256 checks also run when packaging the source archive.
const serviceSamples = new Set(
  ['app', 'cloudflare', 'cloudtrail', 'docker', 'linux', 'nginx'].map(
    (kind) => 'internal/serviceinput/testdata/' + kind + '.jsonl',
  ),
)
const serviceInventory = '7ae98d110f21cde27b1ee168f6cd6aeeee89d2b4fada67d33b1284d7fe9f1c02'
// These suites contain embedded synthetic events. Pin their complete Git
// blobs before archive creation, independently of the YAML coverage claims.
const ruleSamples = new Set(['tests/rules/checkout.yaml', 'tests/rules/third-export.yaml'])
const ruleInventory = '9d7c736f5d78b0296ff9a65e3fa6c660f2a5f822549404785e74ff2b8ad33202'

export function validateRuleSamples(samples) {
  check(
    samples.length === ruleSamples.size && hash([...samples].sort().join('\n')) === ruleInventory,
    'review_rule_fixture_changes',
  )
}

const source = [
  /^[a-zA-Z0-9_-]+\.go$/,
  /^\.github\/[\w/-]+\.(md|yml)$/,
  /^(cmd|internal)\/[\w/-]+\.(go|md)$/,
  /^docs\/[\w/-]+\.(md|go|yaml)$/,
  /^endpoint\/[\w/-]+\.(md|rs|mjs)$/,
  /^ops\/[\w/.-]+\.(go|sh|py|mjs|md)$/,
  /^tests\/[\w/.-]+\.(go|md|mjs|yaml)$/,
  /^web\/src\/[\w/.-]+\.(ts|tsx|css|mjs)$/,
]

export function classify(name) {
  check(
    name.length > 0 &&
      name.length < 100 &&
      /^[a-zA-Z0-9_./-]+$/.test(name) &&
      name.split('/').every((p) => p && p !== '.' && p !== '..' && !p.endsWith('.')),
    'unsafe_path',
  )
  if (omit.has(name) || /^(AGENTS\.md|MASTER_PROMPT\.md|BLUE_SOC.*)$/i.test(name.split('/').at(-1)))
    return 'omit'
  if (special.has(name)) return 'source'
  const parts = name.toLowerCase().split('/')
  check(
    !/\.(pem|key|keystore|p12|pfx|jks|db\d*|sqlite\d*|token|secret|log)$/i.test(name) ||
      name === 'internal/readers/testdata/auth.log',
    'private_file_type',
  )
  check(
    parts.every(
      (p, i) =>
        (!p.startsWith('.') || (i === 0 && p === '.github')) &&
        !/^(private|credentials?|secrets?|tokens?|models|uploads|telemetry-data|node_modules|target|dist|release-output|__pycache__|id_rsa|id_ed25519|api[-_]?key|private[-_]?key)([_.-]|$)/.test(
          p,
        ),
    ),
    'private_or_generated_path',
  )
  if (serviceSamples.has(name) || ruleSamples.has(name) || reviewed(name)) return 'fixture'
  check(!/^tests\/rules(?:kit)?\/.*\.ya?ml$/i.test(name), 'unapproved_member_type')
  check(
    source.some((pattern) => pattern.test(name)),
    'unapproved_member_type',
  )
  return 'source'
}

function git(args, limit = 2 << 20) {
  // Do not allow a lazy fetch, credential prompt, alternative index, remote
  // archive or host-supplied substitution of Git objects.
  const result = spawnSync(
    'git',
    [
      '--no-optional-locks',
      ...(args[0] === 'archive' ? ['--literal-pathspecs'] : []),
      '-c',
      'core.attributesFile=/dev/null',
      '-c',
      'core.autocrlf=false',
      '-c',
      'tar.umask=0022',
      ...args,
    ],
    {
      env: {
        PATH: process.env.PATH,
        LC_ALL: 'C',
        GIT_CONFIG_NOSYSTEM: '1',
        GIT_CONFIG_GLOBAL: '/dev/null',
        GIT_NO_LAZY_FETCH: '1',
        GIT_NO_REPLACE_OBJECTS: '1',
        GIT_TERMINAL_PROMPT: '0',
        GIT_ATTR_NOSYSTEM: '1',
      },
      maxBuffer: limit,
      timeout: 30000,
      stdio: ['ignore', 'pipe', 'pipe'],
    },
  )
  check(!result.error && result.status === 0, 'local_git_check_failed')
  return result.stdout
}
const head = () => git(['rev-parse', '--verify', 'HEAD^{commit}']).toString().trim()
const records = (bytes) => bytes.toString().split('\0').filter(Boolean)

export function inventory() {
  check(!git(['rev-parse', '--show-prefix']).toString().trim(), 'run_from_repository_root')
  const revision = head()
  check(/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(revision), 'invalid_revision')
  const index = new Set(records(git(['ls-files', '--stage', '-z', '--'])))
  const tree = records(git(['ls-tree', '--long', '-rz', revision]))
  check(tree.length <= maxFiles && index.size === tree.length, 'index_or_size_mismatch')
  const files = new Map(),
    fixtures = [],
    samples = [],
    suites = [],
    excluded = [],
    seen = new Set()
  let inputBriefs = 0,
    bytes = 0
  for (const entry of tree) {
    const match = /^(100644|100755) blob ([a-f0-9]+) +(\d+)\t(.+)$/.exec(entry)
    check(match, 'unsupported_git_entry')
    const [, mode, id, size, name] = match
    check(index.delete(mode + ' ' + id + ' 0\t' + name), 'index_differs_from_commit')
    const kind = classify(name)
    check(!seen.has(name.toLowerCase()), 'colliding_names')
    seen.add(name.toLowerCase())
    if (kind === 'omit') {
      if (omit.has(name)) excluded.push(name)
      else inputBriefs++
      continue
    }
    if (serviceSamples.has(name)) samples.push(name + ' ' + id)
    else if (ruleSamples.has(name)) suites.push(name + ' ' + id)
    else if (kind === 'fixture') fixtures.push(name + ' ' + id)
    bytes += Number(size)
    check(Number(size) > 0 && Number(size) <= maxMember && bytes <= maxTar, 'invalid_member_size')
    files.set(name, { mode: parseInt(mode.slice(-3), 8), size: Number(size), id })
  }
  check(!index.size && required.every((name) => files.has(name)), 'missing_required_member')
  check(
    fixtures.length === 51 && hash(fixtures.sort().join('\n')) === fixtureInventory,
    'review_fixture_changes',
  )
  check(
    samples.length === serviceSamples.size && hash(samples.sort().join('\n')) === serviceInventory,
    'review_service_fixture_changes',
  )
  validateRuleSamples(suites)
  return { revision, files, tracked: tree.length, excluded, inputBriefs }
}

const homePrefixes = ['/' + 'Users/', '/' + 'home/', '/' + 'var/folders/', '/' + 'private/tmp/']
const forbidden = [
  /-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----/i,
  /\b(?:AKIA|ASIA)[A-Z0-9]{16}\b/,
  /\b(?:gh[pousr]_|github_pat_|sk-(?:proj-)?|xox[baprs]-)[A-Za-z0-9_-]{24,}/,
  /\beyJ[\w-]{12,}\.[\w-]{12,}\.[\w-]{12,}\b/,
  /(?:^|\n)\s*(?:export\s+)?(?:[A-Z0-9_]+_API_KEY|AWS_SECRET_ACCESS_KEY|PASSWORD|ACCESS_TOKEN|AUTH_TOKEN|CLIENT_SECRET)\s*=\s*["']?[A-Za-z0-9+/_=-]{16,}/i,
]
// Only these two exact, existing negative-test URLs use synthetic userinfo.
// Never suppress the rest of a test file or print the matching URL.
const rejectedURLTests = new Map([
  [
    'internal/providers/adapters/client_test.go',
    'adfe877721dab60f4273b81fbb01ea7d10cd2cedeee43e1c7bb736e4f8a4ab84',
  ],
  [
    'web/src/command/setup-config.test.mjs',
    'e24a5f0e1421dd9b113199aa3540409b6c09392de0f47b52d8866d315bd2bac0',
  ],
])

export function validateContent(name, data) {
  check(!data.includes(Buffer.from(process.cwd())), 'workspace_in_public_content')
  if (name === 'docs/screenshots/case.mp4') {
    // The reviewed Git inventory pins the complete capture. Reject incorrect
    // media types even if an inventory update accidentally included them.
    check(
      data.length >= 32 &&
        data.readUInt32BE(0) === 32 &&
        data.subarray(4, 12).equals(Buffer.from('ftypisom')) &&
        data.includes(Buffer.from('avc1')),
      'invalid_video',
    )
  } else if (name === 'docs/screenshots/walkthrough.gif') {
    check(
      data.length >= 14 &&
        data.subarray(0, 6).equals(Buffer.from('GIF89a')) &&
        data.readUInt16LE(6) === 1040 &&
        data.readUInt16LE(8) === 585 &&
        data.at(-1) === 0x3b,
      'invalid_animation',
    )
  } else if (name.endsWith('.png')) {
    check(data.subarray(0, 8).equals(Buffer.from('89504e470d0a1a0a', 'hex')), 'invalid_capture')
  } else {
    check(!data.includes(0), 'binary_content')
    new TextDecoder('utf-8', { fatal: true }).decode(data)
  }
  let text = data.toString('latin1')
  // Exact synthetic redaction test and the disposable Linux image account.
  if (name === 'internal/bundle/bundle_test.go')
    text = text.replaceAll(['C:', 'Users', 'private-name', 'Scheduler.exe'].join('\\'), '')
  if (name === 'ops/linux/prepare.sh' || name === 'ops/linux/verify.sh')
    text = text.replace(/\/home\/ubuntu(?=["\s]|$)/g, '')
  check(
    !homePrefixes.some((p) => text.includes(p)) && !/[A-Za-z]:[\\/]+Users[\\/]+/i.test(text),
    'private_home_in_public_content',
  )
  for (const match of text.matchAll(/https?:\/\/[^\s/:@]+:[^\s/@]+@[^/\s'"]*/gi)) {
    check(hash(match[0]) === rejectedURLTests.get(name), 'credential_marker_in_public_content')
  }
  check(!forbidden.some((re) => re.test(text)), 'credential_marker_in_public_content')
}

function field(block, start, length) {
  const bytes = block.subarray(start, start + length)
  check(
    bytes.every((b) => b < 128),
    'non_ascii_tar_header',
  )
  return bytes.toString('ascii').replace(/\0+$/, '')
}
function octal(block, start, length) {
  const s = field(block, start, length).replace(/[\0 ]+$/, '')
  check(/^[0-7]+$/.test(s), 'invalid_tar_number')
  return parseInt(s, 8)
}

// Git emits a single global PAX comment containing the exact commit, directory
// headers and ordinary USTAR blobs. No extraction, extensions or links.
export function verifyArchive(tar, { revision, files }) {
  check(tar.length % 512 === 0 && tar.length <= maxTar, 'invalid_tar_size')
  const remaining = new Map(files),
    directories = new Set()
  for (const name of files.keys()) {
    for (let i = 0; i < name.length; i++) if (name[i] === '/') directories.add(name.slice(0, i + 1))
  }
  let pos = 0
  while (pos + 512 <= tar.length) {
    const h = tar.subarray(pos, pos + 512)
    if (h.every((b) => b === 0)) break
    const checksum = h.reduce((sum, b, i) => sum + (i >= 148 && i < 156 ? 32 : b), 0)
    check(
      checksum === octal(h, 148, 8) &&
        field(h, 257, 6) === 'ustar' &&
        !field(h, 345, 155) &&
        !field(h, 157, 100) &&
        !octal(h, 108, 8) &&
        !octal(h, 116, 8) &&
        field(h, 265, 32) === 'root' &&
        field(h, 297, 32) === 'root',
      'invalid_tar_header',
    )
    const name = field(h, 0, 100),
      type = field(h, 156, 1),
      mode = octal(h, 100, 8),
      size = octal(h, 124, 12)
    const start = pos + 512,
      end = start + size,
      next = start + Math.ceil(size / 512) * 512
    check(
      size <= maxMember && next <= tar.length && tar.subarray(end, next).every((b) => !b),
      'invalid_tar_body',
    )
    const data = tar.subarray(start, end)
    if (pos === 0) {
      check(
        type === 'g' &&
          name === 'pax_global_header' &&
          data.toString() === String(revision.length + 12) + ' comment=' + revision + '\n',
        'invalid_tar_revision',
      )
    } else if (type === '5') {
      check(mode === 0o755 && !size && directories.delete(name), 'invalid_tar_directory')
    } else {
      const entry = remaining.get(name)
      check(type === '0' && entry && entry.mode === mode && entry.size === size, 'unexpected_tar_member')
      const blob = createHash(entry.id.length === 40 ? 'sha1' : 'sha256')
        .update('blob ' + size + '\0')
        .update(data)
        .digest('hex')
      check(blob === entry.id, 'tar_member_differs_from_commit')
      validateContent(name, data)
      remaining.delete(name)
    }
    pos = next
  }
  check(
    pos > 0 &&
      !remaining.size &&
      !directories.size &&
      tar.length - pos >= 1024 &&
      tar.subarray(pos).every((b) => b === 0),
    'incomplete_or_appended_tar',
  )
}

export function outputPath(output, root = '.') {
  check(
    /^\.work\/(?:[a-zA-Z0-9_-][a-zA-Z0-9_.-]*\/)*[a-zA-Z0-9_-][a-zA-Z0-9_.-]*\.tar$/.test(output),
    'invalid_output_name',
  )
  let dir = root
  for (const part of output.split('/').slice(0, -1)) {
    dir = join(dir, part)
    const info = lstatSync(dir, { throwIfNoEntry: false })
    check(
      info?.isDirectory() &&
        info.uid === process.getuid() &&
        !(info.mode & (part === '.work' ? 0o022 : 0o077)),
      'unsafe_or_missing_parent',
    )
  }
  const path = join(root, output)
  check(!lstatSync(path, { throwIfNoEntry: false }), 'refusing_existing_output')
  return path
}

export function writeNew(output, tar, root = '.') {
  const path = outputPath(output, root)
  const fd = openSync(
    path,
    constants.O_CREAT | constants.O_EXCL | constants.O_RDWR | constants.O_NOFOLLOW,
    0o600,
  )
  const own = fstatSync(fd)
  try {
    check((own.mode & 0o777) === 0o600 && own.isFile() && own.nlink === 1, 'unsafe_new_output')
    writeFileSync(fd, tar)
    fsyncSync(fd)
    const scratch = Buffer.alloc(64 << 10)
    const actual = createHash('sha256')
    for (let offset = 0; offset < tar.length; ) {
      const n = readSync(fd, scratch, 0, scratch.length, offset)
      check(n > 0, 'short_write')
      actual.update(scratch.subarray(0, n))
      offset += n
    }
    check(
      actual.digest('hex') === hash(tar) && fstatSync(fd).size === tar.length,
      'output_digest_mismatch',
    )
  } catch (error) {
    const entry = lstatSync(path, { throwIfNoEntry: false })
    if (entry?.dev === own.dev && entry.ino === own.ino) unlinkSync(path)
    throw error
  } finally {
    closeSync(fd)
  }
}

export function publicExport(args) {
  check(!args.length || (args.length === 2 && args[0] === '--output'), 'use_optional_output_in_work')
  const output = args[1]
  if (args.length) outputPath(output)
  git(['check-ignore', '--quiet', '--', output || '.work/public-source.tar'])
  const selected = inventory()
  const { revision, tracked, files, excluded, inputBriefs } = selected
  const tar = git(['archive', '--format=tar', revision, '--', ...files.keys()], maxTar)
  verifyArchive(tar, selected)
  check(head() === revision, 'commit_changed_during_check')
  if (output) writeNew(output, tar)
  return {
    result: 'PASS',
    revision,
    tracked,
    files: files.size,
    excluded,
    excluded_input_briefs: inputBriefs,
    sha256: hash(tar),
    bytes: tar.length,
    written: !!output,
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    console.log(JSON.stringify(publicExport(process.argv.slice(2))))
  } catch (error) {
    console.error(
      JSON.stringify({
        result: 'BLOCKED',
        reason: error instanceof Blocked ? error.message : 'local_export_error',
      }),
    )
    process.exitCode = 1
  }
}
