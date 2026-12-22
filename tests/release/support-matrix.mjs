import { lstatSync, readFileSync, realpathSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const matrixPath = path.join(repository, 'docs/support-matrix.json')
const markdownPath = path.join(repository, 'docs/supported-platforms.md')

const maturities = [
  'PLANNED',
  'PARTIAL',
  'FIXTURE_ONLY',
  'BUILT_ONLY',
  'VERIFIED_LOCAL',
  'VERIFIED_LIVE',
]
const evidenceKinds = new Set(['executable_check', 'implementation', 'platform_record', 'status_record'])
const components = [
  'demo',
  'browser',
  'lite',
  'team',
  'cli',
  'receiver',
  'agent',
  'rust_endpoint',
  'package',
]
const platforms = [
  ['macos', 'arm64'],
  ['macos', 'x86_64'],
  ['linux', 'arm64'],
  ['linux', 'x86_64'],
  ['windows', 'x86_64'],
  ['windows', 'arm64'],
  ['other', 'various'],
]

const verifiedLocalTargets = new Set([
  'demo|macos|arm64',
  'browser|macos|arm64',
  'lite|macos|arm64',
  'cli|macos|arm64',
  'team|macos|arm64',
])
// A successful CI exercise can establish only its named operations. Reserve
// VERIFIED_LOCAL for the independently repeated, full local exercises above.
const partialChecks = new Map([
  ['team|linux|arm64', ['.github/workflows/fleet-release.yml', 'tests/browser/team-fleet.mjs']],
  [
    'team|linux|x86_64',
    [
      '.github/workflows/verify.yml',
      'tests/browser/team.mjs',
      '.github/workflows/fleet-release.yml',
      'tests/browser/team-fleet.mjs',
    ],
  ],
])
const builtOnlyTargets = new Set([
  'browser|other|various',
  'rust_endpoint|macos|arm64',
  'rust_endpoint|macos|x86_64',
  'agent|macos|arm64',
  'agent|macos|x86_64',
])

for (const [os, arch] of platforms) {
  if (os === 'other') continue
  const target = os + '|' + arch
  const windows = os === 'windows'
  const sourceOnly = target === 'windows|arm64'
  const desktop = sourceOnly ? '.github/workflows/agents.yml' : 'tests/browser/release.mjs'
  const installer = windows ? 'tests/windows/lite.ps1' : 'tests/community/lite-native.mjs'
  const cli = sourceOnly ? ['tests/agentlab/desktop.mjs'] : [installer]
  if (target === 'linux|x86_64')
    cli.push('tests/analytics/regression_test.go', '.github/workflows/verify.yml')
  if (target !== 'macos|arm64') {
    partialChecks.set('demo|' + target, [desktop, 'tests/browser/static-demo.mjs'])
    partialChecks.set('browser|' + target, [desktop, 'tests/browser/first-run.mjs'])
    partialChecks.set(
      'lite|' + target,
      sourceOnly ? [desktop, 'tests/agentlab/desktop.mjs'] : [installer, desktop],
    )
    partialChecks.set('cli|' + target, cli)
  }
  partialChecks.set('receiver|' + target, ['tests/browser/first-run.mjs', 'tests/agentlab/desktop.mjs'])
  const setup = ['.github/workflows/agents.yml', 'ops/agent/platform.mjs']
  if (target === 'windows|x86_64') setup.push(installer)
  partialChecks.set('package|' + target, setup)
  if (windows)
    partialChecks.set('agent|' + target, [
      'tests/agentlab/installed_windows_test.go',
      '.github/workflows/agents.yml',
    ])
  if (target === 'windows|x86_64') {
    for (const component of ['agent', 'receiver']) {
      partialChecks.get(component + '|' + target).push('tests/windows/receiver.mjs')
    }
  }
  if (os === 'linux') {
    partialChecks
      .get('receiver|' + target)
      .push('.github/workflows/fleet-release.yml', 'tests/browser/team-fleet.mjs')
    for (const component of ['agent', 'rust_endpoint']) {
      partialChecks.set(component + '|' + target, [
        '.github/workflows/fleet-release.yml',
        'tests/browser/team-fleet.mjs',
        'ops/agent/verify_linux.py',
      ])
    }
  }
}
const verifiedEvidence = new Map([
  ['demo|macos|arm64', [{ kind: 'executable_check', path: 'tests/browser/static-demo.mjs' }]],
  ['browser|macos|arm64', [{ kind: 'executable_check', path: 'tests/browser/journey.mjs' }]],
  [
    'lite|macos|arm64',
    [
      { kind: 'executable_check', path: 'integration_test.go' },
      { kind: 'executable_check', path: 'tests/browser/journey.mjs' },
    ],
  ],
  [
    'cli|macos|arm64',
    [
      { kind: 'executable_check', path: 'integration_test.go' },
      { kind: 'executable_check', path: 'internal/app/sync_follow_test.go' },
    ],
  ],
  [
    'team|macos|arm64',
    [
      { kind: 'executable_check', path: 'tests/browser/team.mjs' },
      { kind: 'executable_check', path: 'tests/browser/team-fleet.mjs' },
      { kind: 'status_record', path: 'docs/STATUS.md' },
    ],
  ],
])

const markdownHeader =
  '| Component | macOS ARM64 | macOS Intel | Linux ARM64 | Linux x86-64 | Windows x86-64 | Windows ARM64 | Other |'
const markdownSeparator = '| --- | --- | --- | --- | --- | --- | --- | --- |'
const markdownComponents = new Map([
  ['Web demo', 'demo'],
  ['Web browser', 'browser'],
  ['Lite server', 'lite'],
  ['Team server', 'team'],
  ['Blue SOC CLI', 'cli'],
  ['Fleet receiver', 'receiver'],
  ['Endpoint agent', 'agent'],
  ['Rust endpoint', 'rust_endpoint'],
  ['Native package', 'package'],
])
class ValidationError extends Error {}

function fail(message) {
  throw new ValidationError(message)
}

function isObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function requireExactKeys(value, expected, label) {
  if (!isObject(value)) fail(`${label} must be an object`)
  const actual = Object.keys(value).sort()
  const wanted = [...expected].sort()
  if (actual.length !== wanted.length || actual.some((key, index) => key !== wanted[index])) {
    fail(`${label} keys must be exactly: ${wanted.join(', ')}`)
  }
}

function requireString(value, label, maximum = 400) {
  if (
    typeof value !== 'string' ||
    value.length === 0 ||
    value.length > maximum ||
    value !== value.trim() ||
    /[\u0000-\u001f\u007f]/u.test(value)
  ) {
    fail(`${label} must be a trimmed printable string of at most ${maximum} characters`)
  }
}

function validateDate(value, label, today) {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/u.test(value)) {
    fail(`${label} must use YYYY-MM-DD`)
  }
  const parsed = new Date(`${value}T00:00:00.000Z`)
  if (Number.isNaN(parsed.valueOf()) || parsed.toISOString().slice(0, 10) !== value) {
    fail(`${label} is not a calendar date`)
  }
  if (value > today) fail(`${label} must not be in the future`)
}

function targetKey(record) {
  return `${record.component}|${record.os}|${record.architecture}`
}

function requiredTargetKeys() {
  return new Set(
    components.flatMap((component) =>
      platforms.map(([os, architecture]) => `${component}|${os}|${architecture}`),
    ),
  )
}

function allowedClaims(key) {
  if (verifiedLocalTargets.has(key)) {
    return new Set(['PLANNED', 'PARTIAL', 'FIXTURE_ONLY', 'BUILT_ONLY', 'VERIFIED_LOCAL'])
  }
  if (partialChecks.has(key)) {
    return new Set(['PLANNED', 'PARTIAL', 'FIXTURE_ONLY', 'BUILT_ONLY'])
  }
  if (builtOnlyTargets.has(key)) return new Set(['PLANNED', 'BUILT_ONLY'])
  return new Set(['PLANNED'])
}

function validateEvidencePath(relativePath, root, label, checkEvidence) {
  requireString(relativePath, label, 200)
  if (
    relativePath.includes('\\') ||
    path.posix.isAbsolute(relativePath) ||
    path.posix.normalize(relativePath) !== relativePath ||
    relativePath === '..' ||
    relativePath.startsWith('../') ||
    relativePath.startsWith('.work/') ||
    relativePath.startsWith('.git/')
  ) {
    fail(`${label} must be a safe repository-relative public path`)
  }
  if (!checkEvidence) return

  const rootReal = realpathSync(root)
  const candidate = path.resolve(rootReal, relativePath)
  const candidateReal = realpathSync(candidate)
  const prefix = `${rootReal}${path.sep}`
  if (candidateReal !== rootReal && !candidateReal.startsWith(prefix)) {
    fail(`${label} resolves outside the repository`)
  }
  const info = lstatSync(candidate)
  if (!info.isFile() || info.isSymbolicLink() || info.size === 0) {
    fail(`${label} must name a nonempty regular file, not a symlink`)
  }
}

function validateEvidence(items, root, label, checkEvidence) {
  if (!Array.isArray(items) || items.length === 0 || items.length > 10) {
    fail(`${label} must contain one to ten evidence entries`)
  }
  const seen = new Set()
  for (let index = 0; index < items.length; index += 1) {
    const itemLabel = `${label}[${index}]`
    requireExactKeys(items[index], ['kind', 'path'], itemLabel)
    if (!evidenceKinds.has(items[index].kind)) fail(`${itemLabel}.kind is unsupported`)
    validateEvidencePath(items[index].path, root, `${itemLabel}.path`, checkEvidence)
    const key = `${items[index].kind}|${items[index].path}`
    if (seen.has(key)) fail(`${label} contains duplicate evidence ${items[index].path}`)
    seen.add(key)
  }
  return seen
}

function validateLimitations(items, label) {
  if (!Array.isArray(items) || items.length === 0 || items.length > 8) {
    fail(`${label} must contain one to eight limitations`)
  }
  const seen = new Set()
  for (let index = 0; index < items.length; index += 1) {
    requireString(items[index], `${label}[${index}]`)
    if (/^(?:none|n\/a|tbd|todo|unknown)[.!]?$/iu.test(items[index])) {
      fail(`${label}[${index}] must describe a concrete limitation`)
    }
    if (seen.has(items[index])) fail(`${label} contains a duplicate limitation`)
    seen.add(items[index])
  }
}

export function validateMatrix(matrix, options = {}) {
  const root = options.root ?? repository
  const checkEvidence = options.checkEvidence ?? true
  const now = options.now ?? new Date()
  const today = now.toISOString().slice(0, 10)

  requireExactKeys(matrix, ['schema_version', 'as_of', 'maturities', 'records'], 'matrix')
  if (matrix.schema_version !== 1) fail('matrix.schema_version must equal 1')
  validateDate(matrix.as_of, 'matrix.as_of', today)
  if (
    !Array.isArray(matrix.maturities) ||
    matrix.maturities.length !== maturities.length ||
    matrix.maturities.some((value, index) => value !== maturities[index])
  ) {
    fail(`matrix.maturities must be exactly: ${maturities.join(', ')}`)
  }
  if (!Array.isArray(matrix.records)) fail('matrix.records must be an array')

  const required = requiredTargetKeys()
  const seenTargets = new Set()
  let latestDate = ''
  for (let index = 0; index < matrix.records.length; index += 1) {
    const record = matrix.records[index]
    const label = `matrix.records[${index}]`
    requireExactKeys(
      record,
      ['component', 'os', 'architecture', 'target', 'maturity', 'checked_on', 'evidence', 'limitations'],
      label,
    )
    requireString(record.component, `${label}.component`, 40)
    requireString(record.os, `${label}.os`, 20)
    requireString(record.architecture, `${label}.architecture`, 20)
    requireString(record.target, `${label}.target`, 160)
    const key = targetKey(record)
    if (!required.has(key)) fail(`${label} has an unsupported target ${key}`)
    if (seenTargets.has(key)) fail(`matrix.records contains duplicate target ${key}`)
    seenTargets.add(key)

    if (!maturities.includes(record.maturity)) {
      fail(`${label}.maturity is unsupported`)
    }
    if (!allowedClaims(key).has(record.maturity)) {
      fail(`${label}.maturity exceeds the allowlisted evidence for ${key}`)
    }
    validateDate(record.checked_on, `${label}.checked_on`, today)
    if (record.checked_on > matrix.as_of) {
      fail(`${label}.checked_on must not be later than matrix.as_of`)
    }
    if (record.checked_on > latestDate) latestDate = record.checked_on

    const evidence = validateEvidence(record.evidence, root, `${label}.evidence`, checkEvidence)
    validateLimitations(record.limitations, `${label}.limitations`)
    if (record.component === 'lite' && record.os === 'linux' && record.maturity === 'PARTIAL') {
      if (
        !evidence.has('platform_record|docs/PLATFORMS.md') ||
        !evidence.has('status_record|docs/STATUS.md')
      ) {
        fail(`${label} PARTIAL requires a dated Linux server result and platform record`)
      }
    }
    if (record.component === 'package' && record.maturity === 'PARTIAL') {
      const requiredCheck =
        record.os === 'linux' ? 'ops/agent/verify_linux.py' : 'cmd/bluesoc-setup/main_test.go'
      if (
        !evidence.has('platform_record|docs/PLATFORMS.md') ||
        !evidence.has('executable_check|' + requiredCheck)
      ) {
        fail(`${label} PARTIAL requires setup evidence and the dated platform record`)
      }
    }
    if (record.maturity === 'PARTIAL') {
      const checks = partialChecks.get(key)
      if (
        checks?.length &&
        (!evidence.has('platform_record|docs/PLATFORMS.md') ||
          !evidence.has('status_record|docs/STATUS.md'))
      ) {
        fail(label + ' PARTIAL requires the dated RC2 scope and status')
      }
      for (const check of checks ?? []) {
        if (!evidence.has('executable_check|' + check)) {
          fail(label + ' PARTIAL requires executable evidence ' + check)
        }
      }
    }
    if (record.maturity === 'VERIFIED_LOCAL') {
      if (!record.evidence.some((item) => item.kind === 'status_record')) {
        fail(`${label} VERIFIED_LOCAL requires a dated status record`)
      }
      for (const expected of verifiedEvidence.get(key) ?? []) {
        if (!evidence.has(`${expected.kind}|${expected.path}`)) {
          fail(`${label} VERIFIED_LOCAL requires ${expected.kind} evidence ${expected.path}`)
        }
      }
    }
  }

  for (const key of required) {
    if (!seenTargets.has(key)) fail(`matrix.records is missing target ${key}`)
  }
  if (seenTargets.size !== required.size || matrix.records.length !== required.size) {
    fail(`matrix.records must contain exactly ${required.size} unique targets`)
  }
  if (latestDate !== matrix.as_of) {
    fail('matrix.as_of must equal the latest record checked_on date')
  }

  return {
    records: matrix.records.length,
    targets: new Map(matrix.records.map((record) => [targetKey(record), record.maturity])),
    verifiedLocal: matrix.records.filter((record) => record.maturity === 'VERIFIED_LOCAL').length,
    verifiedLive: matrix.records.filter((record) => record.maturity === 'VERIFIED_LIVE').length,
  }
}

function parseMarkdownRow(line) {
  if (!line.startsWith('|') || !line.endsWith('|')) fail('supported-platforms table row is malformed')
  return line
    .slice(1, -1)
    .split('|')
    .map((cell) => cell.trim())
}

export function validateMarkdownCoverage(markdown, matrixTargets) {
  const lines = markdown.replaceAll('\r\n', '\n').split('\n')
  const headerIndexes = lines.flatMap((line, index) => (line === markdownHeader ? [index] : []))
  if (headerIndexes.length !== 1) {
    fail('supported-platforms must contain exactly one recognized component matrix header')
  }
  const header = headerIndexes[0]
  if (lines[header + 1] !== markdownSeparator) {
    fail('supported-platforms component matrix separator changed unexpectedly')
  }

  const seen = new Set()
  for (let offset = 0; offset < markdownComponents.size; offset += 1) {
    const cells = parseMarkdownRow(lines[header + 2 + offset] ?? '')
    if (cells.length !== platforms.length + 1)
      fail('supported-platforms component matrix has the wrong number of columns')
    const component = markdownComponents.get(cells[0])
    if (!component) fail(`supported-platforms has an unrecognized component row ${cells[0]}`)
    if (seen.has(component)) fail(`supported-platforms repeats component row ${cells[0]}`)
    seen.add(component)
    for (let column = 1; column < cells.length; column += 1) {
      if (cells[column].length === 0) {
        fail(`supported-platforms has an empty advertised cell for ${cells[0]}`)
      }
      const [os, architecture] = platforms[column - 1]
      const key = `${component}|${os}|${architecture}`
      if (!matrixTargets.has(key)) {
        fail(`support matrix has no JSON row for advertised combination ${key}`)
      }
      if (!cells[column].startsWith(matrixTargets.get(key) + ' / ')) {
        fail(`supported-platforms label disagrees with support matrix for ${key}`)
      }
    }
  }
  if (seen.size !== markdownComponents.size) {
    fail('supported-platforms is missing a recognized component row')
  }
  const following = lines[header + 2 + markdownComponents.size] ?? ''
  if (following.startsWith('|')) {
    fail('supported-platforms has an extra component matrix row')
  }
  return seen.size * platforms.length
}

function loadJSON(file) {
  try {
    return JSON.parse(readFileSync(file, 'utf8'))
  } catch (error) {
    fail(`cannot parse ${path.relative(repository, file)}: ${error.message}`)
  }
}

function clone(value) {
  return JSON.parse(JSON.stringify(value))
}

function findRecord(matrix, component, os, architecture) {
  const record = matrix.records.find(
    (item) => item.component === component && item.os === os && item.architecture === architecture,
  )
  if (!record) fail(`self-test fixture is missing ${component}|${os}|${architecture}`)
  return record
}

function expectFailure(name, action, pattern) {
  try {
    action()
  } catch (error) {
    if (!(error instanceof ValidationError)) throw error
    if (!pattern.test(error.message)) {
      throw new Error(`self-test ${name} failed with the wrong error: ${error.message}`)
    }
    return
  }
  throw new Error(`self-test ${name} did not fail`)
}

function runSelfTest(matrix, markdown) {
  const fixedNow = new Date(matrix.as_of + 'T23:59:59.000Z')
  const validate = (candidate) =>
    validateMatrix(candidate, { root: repository, checkEvidence: true, now: fixedNow })
  let negativeCases = 0
  const negative = (name, mutate, pattern) => {
    const candidate = clone(matrix)
    mutate(candidate)
    expectFailure(name, () => validate(candidate), pattern)
    negativeCases += 1
  }

  negative(
    'duplicate target',
    (candidate) => candidate.records.push(clone(candidate.records[0])),
    /duplicate target/u,
  )
  negative(
    'invalid maturity',
    (candidate) => {
      candidate.records[0].maturity = 'SUPPORTED'
    },
    /maturity is unsupported/u,
  )
  negative(
    'future date',
    (candidate) => {
      candidate.records[0].checked_on = '2999-01-01'
    },
    /must not be in the future/u,
  )
  negative(
    'missing limitations',
    (candidate) => {
      candidate.records[0].limitations = []
    },
    /must contain one to eight limitations/u,
  )
  negative(
    'missing evidence',
    (candidate) => {
      candidate.records[0].evidence = []
    },
    /must contain one to ten evidence entries/u,
  )
  negative(
    'evidence overclaim',
    (candidate) => {
      findRecord(candidate, 'lite', 'linux', 'arm64').maturity = 'VERIFIED_LOCAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  negative(
    'hosted or translated Linux Lite must not imply full local verification',
    (candidate) => {
      findRecord(candidate, 'lite', 'linux', 'x86_64').maturity = 'VERIFIED_LOCAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  negative(
    'Linux Lite needs both dated status and platform scope',
    (candidate) => {
      findRecord(candidate, 'lite', 'linux', 'x86_64').evidence = [
        { kind: 'status_record', path: 'docs/STATUS.md' },
      ]
    },
    /requires a dated Linux server result/u,
  )
  negative(
    'observer build cannot claim a Linux x64 CLI run',
    (candidate) => {
      const cli = findRecord(candidate, 'cli', 'linux', 'x86_64')
      cli.maturity = 'PARTIAL'
      cli.evidence = cli.evidence.filter((item) => item.path !== 'tests/analytics/regression_test.go')
    },
    /PARTIAL requires executable evidence tests\/analytics/u,
  )
  negative(
    'missing target',
    (candidate) => {
      candidate.records = candidate.records.filter(
        (record) => targetKey(record) !== 'cli|windows|x86_64',
      )
    },
    /is missing target cli\|windows\|x86_64/u,
  )
  negative(
    'unsafe evidence path',
    (candidate) => {
      candidate.records[0].evidence[0].path = '../private.log'
    },
    /safe repository-relative public path/u,
  )
  negative(
    'missing verified evidence',
    (candidate) => {
      findRecord(candidate, 'browser', 'macos', 'arm64').evidence = [
        { kind: 'status_record', path: 'docs/STATUS.md' },
      ]
    },
    /requires executable_check evidence tests\/browser\/journey\.mjs/u,
  )
  negative(
    'unexpected schema field',
    (candidate) => {
      candidate.records[0].support = true
    },
    /keys must be exactly/u,
  )

  negative(
    'synthetic browser feed cannot verify a native macOS endpoint',
    (candidate) => {
      findRecord(candidate, 'rust_endpoint', 'macos', 'arm64').maturity = 'VERIFIED_LOCAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  negative(
    'translated installation cannot certify native packaging',
    (candidate) => {
      findRecord(candidate, 'package', 'linux', 'x86_64').maturity = 'VERIFIED_LOCAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  negative(
    'package credit needs more than the narrative',
    (candidate) => {
      findRecord(candidate, 'package', 'linux', 'x86_64').evidence = [
        { kind: 'platform_record', path: 'docs/PLATFORMS.md' },
      ]
    },
    /PARTIAL requires setup evidence/u,
  )
  negative(
    'team credit must include a Fleet and role check',
    (candidate) => {
      const team = findRecord(candidate, 'team', 'macos', 'arm64')
      team.maturity = 'VERIFIED_LOCAL'
      team.evidence = team.evidence.filter((entry) => entry.path !== 'tests/browser/team-fleet.mjs')
    },
    /requires executable_check evidence tests\/browser\/team-fleet/u,
  )
  for (const [component, os, arch, required] of [
    ['lite', 'windows', 'x86_64', 'tests/windows/lite.ps1'],
    ['package', 'windows', 'x86_64', 'tests/windows/lite.ps1'],
    ['agent', 'windows', 'arm64', 'tests/agentlab/installed_windows_test.go'],
    ['receiver', 'macos', 'x86_64', 'tests/agentlab/desktop.mjs'],
    ['receiver', 'windows', 'x86_64', 'tests/windows/receiver.mjs'],
    ['demo', 'linux', 'arm64', 'tests/browser/static-demo.mjs'],
    ['browser', 'windows', 'x86_64', 'tests/browser/first-run.mjs'],
    ['team', 'linux', 'x86_64', 'tests/browser/team.mjs'],
    ['team', 'linux', 'arm64', '.github/workflows/fleet-release.yml'],
    ['receiver', 'linux', 'x86_64', 'tests/browser/team-fleet.mjs'],
    ['rust_endpoint', 'linux', 'arm64', '.github/workflows/fleet-release.yml'],
  ]) {
    negative(
      component + ' needs ' + required + ' on ' + os + ' ' + arch,
      (candidate) => {
        const row = findRecord(candidate, component, os, arch)
        row.evidence = row.evidence.filter((item) => item.path !== required)
      },
      /PARTIAL requires executable evidence/u,
    )
  }
  negative(
    'setup alone cannot verify a sampled Mac endpoint',
    (candidate) => {
      findRecord(candidate, 'agent', 'macos', 'x86_64').maturity = 'PARTIAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  negative(
    'a Windows agent run cannot certify the Rust collector',
    (candidate) => {
      findRecord(candidate, 'rust_endpoint', 'windows', 'arm64').maturity = 'PARTIAL'
    },
    /exceeds the allowlisted evidence/u,
  )
  const valid = validate(matrix)
  expectFailure(
    'label drift in a single platform column',
    () =>
      validateMarkdownCoverage(
        markdown.replace(/(\| Web browser \| )[^|]+/u, '$1PLANNED / unverified '),
        valid.targets,
      ),
    /label disagrees/u,
  )
  negativeCases += 1
  validateMarkdownCoverage(markdown, valid.targets)
  const missingMarkdownRow = markdown
    .split('\n')
    .filter((line) => !line.startsWith('| Native package |'))
    .join('\n')
  expectFailure(
    'missing Markdown row',
    () => validateMarkdownCoverage(missingMarkdownRow, valid.targets),
    /matrix|component row|malformed/u,
  )
  negativeCases += 1
  return negativeCases
}

function main() {
  const args = process.argv.slice(2)
  if (args.some((argument) => argument !== '--self-test')) {
    fail('usage: node tests/release/support-matrix.mjs [--self-test]')
  }
  const matrix = loadJSON(matrixPath)
  const markdown = readFileSync(markdownPath, 'utf8')
  const result = validateMatrix(matrix)
  const markdownCombinations = validateMarkdownCoverage(markdown, result.targets)
  const negativeCases = args.includes('--self-test') ? runSelfTest(matrix, markdown) : 0
  process.stdout.write(
    `${JSON.stringify({
      valid: true,
      schema_version: matrix.schema_version,
      as_of: matrix.as_of,
      records: result.records,
      verified_local: result.verifiedLocal,
      verified_live: result.verifiedLive,
      markdown_combinations: markdownCombinations,
      negative_cases: negativeCases,
    })}\n`,
  )
}

const invokedDirectly =
  process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)

if (invokedDirectly) {
  try {
    main()
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    process.stderr.write(`invalid support matrix: ${message}\n`)
    process.exitCode = 2
  }
}
