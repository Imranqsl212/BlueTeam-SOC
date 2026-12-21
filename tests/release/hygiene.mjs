#!/usr/bin/env node

import { spawnSync } from 'node:child_process'
import { lstat, readFile, realpath } from 'node:fs/promises'
import path from 'node:path'

const LIMITS = Object.freeze({
  files: 4096,
  gitOutputBytes: 4 * 1024 * 1024,
  fileBytes: 2 * 1024 * 1024,
  totalBytes: 32 * 1024 * 1024,
  totalLines: 1_000_000,
  issues: 512,
})

const REQUIRED_FILES = Object.freeze([
  'README.md',
  'README.ru.md',
  'LICENSE',
  'NOTICE',
  'CONTRIBUTING.md',
  'SECURITY.md',
  'CODE_OF_CONDUCT.md',
  'CHANGELOG.md',
  'VERSIONING.md',
  'MAINTAINERS.md',
  'docs/KNOWN_LIMITATIONS.md',
  'docs/ROADMAP.md',
  'docs/architecture.md',
  'docs/privacy.md',
  'docs/threat-model.md',
  'docs/release.md',
  'docs/release-gates.json',
  '.github/pull_request_template.md',
  '.github/ISSUE_TEMPLATE/config.yml',
])

const FORBIDDEN_SUFFIXES = Object.freeze([
  '.db',
  '.sqlite',
  '.wal',
  '.shm',
  '.sock',
  '.pid',
  '.dump',
  '.dmp',
  '.trace',
  '.prof',
  '.pem',
  '.key',
  '.p12',
  '.pfx',
  '.jks',
  '.keystore',
  '.token',
  '.secret',
  '.gguf',
  '.ggml',
  '.safetensors',
  '.onnx',
  '.pt',
  '.pth',
])

const ARCHIVE_SUFFIXES = Object.freeze([
  '.zip',
  '.tar',
  '.tar.gz',
  '.tgz',
  '.tar.bz2',
  '.tbz2',
  '.tar.xz',
  '.txz',
  '.7z',
  '.rar',
  '.jar',
  '.war',
])

const GENERATED_PREFIXES = Object.freeze([
  '.work/',
  '.data/',
  'release/',
  'node_modules/',
  'web/dist/',
  'bin/',
  'endpoint/target/',
  'target/',
  'coverage/',
  'playwright-report/',
  'test-results/',
])

const INTERNAL_INSTRUCTION_FILES = new Set(['AGENTS.md', 'MASTER_PROMPT.md'])
const ALLOWED_LOG = 'internal/readers/testdata/auth.log'

class OperationalError extends Error {}

function portable(value) {
  return value.split(path.sep).join('/')
}

function parseArguments(argv) {
  let root = process.cwd()
  let selfTest = false
  for (let index = 0; index < argv.length; index++) {
    const argument = argv[index]
    if (argument === '--self-test') {
      selfTest = true
    } else if (argument === '--root') {
      if (!argv[index + 1]) throw new OperationalError('--root requires a path')
      root = path.resolve(argv[++index])
    } else {
      throw new OperationalError(`unsupported argument: ${argument}`)
    }
  }
  return { root, selfTest }
}

function pushIssue(issues, issue) {
  if (issues.length >= LIMITS.issues) throw new OperationalError('issue limit exceeded')
  issues.push(issue)
}

function lineAt(text, index) {
  let line = 1
  for (let offset = 0; offset < index; offset++) {
    if (text.charCodeAt(offset) === 10) line++
  }
  return line
}

function entropy(value) {
  const frequencies = new Map()
  for (const character of value) frequencies.set(character, (frequencies.get(character) ?? 0) + 1)
  let result = 0
  for (const count of frequencies.values()) {
    const probability = count / value.length
    result -= probability * Math.log2(probability)
  }
  return result
}

function looksLikePlaceholder(value) {
  const normalized = value.toLowerCase()
  return (
    normalized.includes('example') ||
    normalized.includes('placeholder') ||
    normalized.includes('redacted') ||
    normalized.includes('changeme') ||
    normalized.includes('synthetic') ||
    normalized.includes('dummy') ||
    normalized.includes('your_') ||
    normalized.includes('your-') ||
    normalized.startsWith('test') ||
    /[<>{}$]/.test(value)
  )
}

function pathIssues(relative) {
  const issues = []
  const lower = relative.toLowerCase()
  const basename = path.posix.basename(relative)
  if (INTERNAL_INSTRUCTION_FILES.has(relative)) {
    issues.push({
      code: 'internal_instruction_tracked',
      message:
        'Internal agent or execution instructions must not be part of the public repository candidate.',
    })
  }
  if (GENERATED_PREFIXES.some((prefix) => lower.startsWith(prefix.toLowerCase()))) {
    issues.push({
      code: 'generated_or_private_artifact',
      message:
        'Generated, runtime, cache, release-output, or private-state content is present in the candidate.',
    })
  }
  if (basename === '.env' || (basename.startsWith('.env.') && basename !== '.env.example')) {
    issues.push({
      code: 'environment_file',
      message: 'Environment files are not public release source.',
    })
  }
  if (
    lower === 'access.json' ||
    lower.startsWith('access-') ||
    lower === 'credentials.json' ||
    lower.startsWith('credentials-') ||
    lower.includes('/secrets/') ||
    lower.startsWith('secrets/') ||
    lower.includes('/private-data/') ||
    lower.startsWith('private-data/') ||
    lower.includes('/telemetry-data/') ||
    lower.startsWith('telemetry-data/') ||
    lower.includes('/model-cache/') ||
    lower.startsWith('model-cache/')
  ) {
    issues.push({
      code: 'private_filename',
      message: 'Credential, secret, private-data, telemetry, or model-cache path is forbidden.',
    })
  }
  if (lower.endsWith('.log') && relative !== ALLOWED_LOG) {
    issues.push({
      code: 'log_artifact',
      message: 'Log artifacts are forbidden; only the reviewed synthetic auth fixture is allowed.',
    })
  }
  if (FORBIDDEN_SUFFIXES.some((suffix) => lower.endsWith(suffix))) {
    issues.push({
      code: 'private_or_model_suffix',
      message: 'Database, credential, runtime, dump, or model artifact suffix is forbidden.',
    })
  }
  if (ARCHIVE_SUFFIXES.some((suffix) => lower.endsWith(suffix))) {
    issues.push({
      code: 'nested_archive',
      message: 'Nested archives are excluded from the public source candidate.',
    })
  }
  return issues
}

function requiredFileIssues(candidateSet) {
  return REQUIRED_FILES.filter((required) => !candidateSet.has(required)).map((file) => ({
    file,
    line: 1,
    code: 'required_public_file_missing',
    message: 'Required public release file is absent.',
  }))
}

function textIssues(relative, text, root) {
  const issues = []
  const patterns = [
    {
      code: 'private_key_material',
      message: 'Private key material is present.',
      pattern: new RegExp(['-----BEGIN ', '(?:RSA |EC |OPENSSH )?', 'PRIVATE KEY-----'].join(''), 'g'),
    },
    {
      code: 'aws_access_key',
      message: 'An AWS-style access key identifier is present.',
      pattern: new RegExp(['\\b', 'AK', 'IA', '[0-9A-Z]{16}', '\\b'].join(''), 'g'),
    },
    {
      code: 'aws_session_key',
      message: 'An AWS-style session access key identifier is present.',
      pattern: new RegExp(['\\b', 'AS', 'IA', '[0-9A-Z]{16}', '\\b'].join(''), 'g'),
    },
    {
      code: 'github_token',
      message: 'A GitHub-style personal access token is present.',
      pattern: new RegExp(['\\bgh', '[pousr]_', '[A-Za-z0-9]{20,}', '\\b'].join(''), 'g'),
    },
    {
      code: 'slack_token',
      message: 'A Slack-style token is present.',
      pattern: new RegExp(['\\bxox', '[baprs]-', '[A-Za-z0-9-]{20,}', '\\b'].join(''), 'g'),
    },
    {
      code: 'provider_api_key',
      message: 'A provider-style API key is present.',
      pattern: new RegExp(['\\b', 's', 'k-', '(?:proj-)?', '[A-Za-z0-9_-]{24,}', '\\b'].join(''), 'g'),
    },
    {
      code: 'jwt_token',
      message: 'A JWT-shaped token is present.',
      pattern: new RegExp(
        [
          '\\beyJ',
          '[A-Za-z0-9_-]{12,}',
          '\\.',
          '[A-Za-z0-9_-]{12,}',
          '\\.',
          '[A-Za-z0-9_-]{12,}',
          '\\b',
        ].join(''),
        'g',
      ),
    },
    {
      code: 'credential_in_url',
      message: 'A URL contains embedded credentials.',
      pattern: /https?:\/\/[^\s/:@]+:[^\s/@]+@/g,
    },
  ]

  const currentRoot = portable(path.resolve(root))
  const absoluteCandidates = [currentRoot]
  const userPrefix = ['/', 'Users', '/'].join('')
  const userPathPattern = new RegExp(
    `${userPrefix}[A-Za-z0-9._-]+/(?:Documents|Downloads|Desktop|Projects|src|work)(?:/|\\b)`,
    'g',
  )
  patterns.push({
    code: 'developer_absolute_path',
    message: 'A developer-specific absolute path is present.',
    pattern: userPathPattern,
  })

  for (const candidate of absoluteCandidates) {
    if (!candidate || candidate === '/') continue
    let index = text.indexOf(candidate)
    while (index !== -1) {
      issues.push({
        code: 'current_workspace_path',
        message: 'The current absolute workspace path is embedded in public content.',
        line: lineAt(text, index),
      })
      index = text.indexOf(candidate, index + candidate.length)
    }
  }

  for (const { code, message, pattern } of patterns) {
    pattern.lastIndex = 0
    for (const match of text.matchAll(pattern)) {
      if (code === 'provider_api_key' && looksLikePlaceholder(match[0])) continue
      issues.push({ code, message, line: lineAt(text, match.index ?? 0) })
    }
  }

  const assignment =
    /\b(?:api[_-]?key|secret|token|password|passwd|client[_-]?secret|access[_-]?token)\b\s*[=:]\s*["']?([A-Za-z0-9_./+=:@-]{20,})/gi
  for (const match of text.matchAll(assignment)) {
    const value = match[1]
    if (looksLikePlaceholder(value) || entropy(value) < 3.5) continue
    issues.push({
      code: 'high_entropy_credential_assignment',
      message: 'A high-entropy value is assigned to a credential-like field.',
      line: lineAt(text, match.index ?? 0),
    })
  }

  return issues.map((issue) => ({ file: relative, ...issue }))
}

function workflowHasPush(lines) {
  for (let index = 0; index < lines.length; index++) {
    const line = lines[index]
    if (/^["']?on["']?:\s*\[[^\]]*\bpush\b/.test(line)) return true
    if (!/^["']?on["']?:\s*$/.test(line)) continue
    for (let child = index + 1; child < lines.length; child++) {
      if (/^\S/.test(lines[child]) && lines[child].trim()) break
      if (/^\s{2}push\s*:/.test(lines[child])) return true
    }
  }
  return false
}

function workflowIssues(relative, text) {
  const issues = []
  const lines = text.split('\n')
  const hasPush = workflowHasPush(lines)
  const add = (line, code, message) => issues.push({ file: relative, line, code, message })

  if (!/^permissions:\s*$/m.test(text)) {
    add(
      1,
      'workflow_permissions_missing',
      'Workflow must declare top-level least-privilege permissions.',
    )
  }
  if (!/^concurrency:\s*$/m.test(text) || !/^\s+cancel-in-progress:\s*true\s*$/m.test(text)) {
    add(
      1,
      'workflow_concurrency_missing',
      'Workflow must use concurrency with cancel-in-progress enabled.',
    )
  }
  if (/^\s*pull_request_target\s*:/m.test(text)) {
    add(
      1,
      'pull_request_target_forbidden',
      'pull_request_target is not allowed in the verification workflow.',
    )
  }

  for (let index = 0; index < lines.length; index++) {
    const line = lines[index]
    const uses = line.match(/\buses:\s*["']?([^\s#"']+)/)
    if (uses) {
      const reference = uses[1]
      if (reference.startsWith('./')) {
        // Local actions are content-bound by the candidate.
      } else if (reference.startsWith('docker://')) {
        if (!/@sha256:[a-f0-9]{64}$/i.test(reference)) {
          add(index + 1, 'workflow_unpinned_action', 'Container actions must use a sha256 digest.')
        }
      } else if (!/@[a-f0-9]{40}$/i.test(reference)) {
        add(
          index + 1,
          'workflow_unpinned_action',
          'Third-party actions must use an immutable 40-hex commit.',
        )
      }
    }
    if (
      /^\s+(?:contents|actions|checks|deployments|issues|packages|pull-requests|security-events|statuses):\s*write\s*(?:#.*)?$/i.test(
        line,
      )
    ) {
      add(
        index + 1,
        'workflow_write_permission',
        'Write permissions require a separately approved release workflow.',
      )
    }
    if (/^\s+id-token:\s*(?!none\s*$)\S+/i.test(line)) {
      add(
        index + 1,
        'workflow_id_token_permission',
        'OIDC token permission requires an explicitly approved release workflow.',
      )
    }
  }

  const jobsIndex = lines.findIndex((line) => /^jobs:\s*$/.test(line))
  if (jobsIndex < 0) {
    add(1, 'workflow_jobs_missing', 'Workflow has no jobs mapping.')
  } else {
    const jobStarts = []
    for (let index = jobsIndex + 1; index < lines.length; index++) {
      if (/^\S/.test(lines[index]) && lines[index].trim()) break
      if (/^  [A-Za-z0-9_-]+:\s*$/.test(lines[index])) jobStarts.push(index)
    }
    for (let position = 0; position < jobStarts.length; position++) {
      const start = jobStarts[position]
      const end = jobStarts[position + 1] ?? lines.length
      if (
        !lines
          .slice(start + 1, end)
          .some((line) => /^\s{4}timeout-minutes:\s*[1-9][0-9]*\s*$/.test(line))
      ) {
        add(
          start + 1,
          'workflow_timeout_missing',
          'Every job must have a positive timeout-minutes value.',
        )
      }
    }
  }

  if (text.includes('actions/checkout@') && !/^\s+persist-credentials:\s*false\s*$/m.test(text)) {
    add(1, 'checkout_credentials_persist', 'Checkout must disable persisted Git credentials.')
  }

  if (hasPush) {
    const networkCommand =
      /\b(?:make\s+bootstrap|pip\s+install|playwright(?:-core)?\s+install|npm\s+(?:ci|install)|pnpm\s+install|yarn\s+install|go\s+install|cargo\s+install|curl\b|wget\b|apt(?:-get)?\b|brew\s+install|docker\s+pull)\b/i
    const publishCommand =
      /\b(?:npm\s+publish|cargo\s+publish|twine\s+upload|docker\s+push|git\s+push|gh\s+release|gh\s+api\b.*\/releases)\b/i
    for (let index = 0; index < lines.length; index++) {
      if (networkCommand.test(lines[index])) {
        add(
          index + 1,
          'network_command_on_push',
          'Ordinary push verification must not execute an explicit dependency download command.',
        )
      }
      if (publishCommand.test(lines[index])) {
        add(
          index + 1,
          'publish_command_on_push',
          'Ordinary push workflows must never publish artifacts or releases.',
        )
      }
    }
  }
  return issues
}

function listCandidates(root) {
  const result = spawnSync('git', ['-C', root, 'ls-files', '-co', '--exclude-standard', '-z'], {
    encoding: 'buffer',
    maxBuffer: LIMITS.gitOutputBytes,
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  if (result.error) throw new OperationalError(`git inventory failed: ${result.error.message}`)
  if (result.status !== 0) throw new OperationalError('git inventory failed for the selected root')
  const output = result.stdout
  if (output.length > LIMITS.gitOutputBytes)
    throw new OperationalError('git inventory output limit exceeded')
  const entries = output.toString('utf8').split('\0').filter(Boolean)
  if (entries.length > LIMITS.files) throw new OperationalError('candidate file count limit exceeded')
  const seen = new Set()
  for (const entry of entries) {
    if (entry.includes('\\') || entry.startsWith('/') || entry.split('/').includes('..')) {
      throw new OperationalError('git inventory contains an unsafe path')
    }
    if (seen.has(entry)) throw new OperationalError('git inventory contains a duplicate path')
    seen.add(entry)
  }
  return entries.sort((left, right) => left.localeCompare(right))
}

async function scan(root) {
  const canonicalRoot = await realpath(root)
  const candidates = listCandidates(canonicalRoot)
  const candidateSet = new Set(candidates)
  const issues = []
  let scannedBytes = 0
  let scannedLines = 0
  let textFiles = 0
  let binaryFiles = 0
  let workflowFiles = 0

  for (const issue of requiredFileIssues(candidateSet)) pushIssue(issues, issue)

  for (const relative of candidates) {
    for (const issue of pathIssues(relative)) pushIssue(issues, { file: relative, line: 1, ...issue })
    const absolute = path.resolve(canonicalRoot, relative)
    if (absolute !== canonicalRoot && !absolute.startsWith(canonicalRoot + path.sep)) {
      throw new OperationalError('candidate path escaped the selected root')
    }
    let stat
    try {
      stat = await lstat(absolute)
    } catch (error) {
      if (error?.code === 'ENOENT') {
        pushIssue(issues, {
          file: relative,
          line: 1,
          code: 'candidate_file_missing',
          message: 'Tracked or inventoried candidate file is missing.',
        })
        continue
      }
      throw error
    }
    if (!stat.isFile()) {
      pushIssue(issues, {
        file: relative,
        line: 1,
        code: 'non_regular_candidate',
        message: 'Candidate entries must be regular files; symlinks and special files are forbidden.',
      })
      continue
    }
    if (stat.size > LIMITS.fileBytes) throw new OperationalError(`file size limit exceeded: ${relative}`)
    scannedBytes += stat.size
    if (scannedBytes > LIMITS.totalBytes)
      throw new OperationalError('candidate total byte limit exceeded')
    const buffer = await readFile(absolute)
    if (buffer.includes(0)) {
      binaryFiles++
      continue
    }
    const text = buffer.toString('utf8')
    const lines = text.length ? text.split('\n').length : 0
    scannedLines += lines
    if (scannedLines > LIMITS.totalLines)
      throw new OperationalError('candidate text line limit exceeded')
    textFiles++
    for (const issue of textIssues(relative, text, canonicalRoot)) pushIssue(issues, issue)
    if (/^\.github\/workflows\/[^/]+\.ya?ml$/i.test(relative)) {
      workflowFiles++
      for (const issue of workflowIssues(relative, text)) pushIssue(issues, issue)
    }
  }

  if (workflowFiles === 0) {
    pushIssue(issues, {
      file: '.github/workflows',
      line: 1,
      code: 'verification_workflow_missing',
      message: 'No GitHub Actions verification workflow is present.',
    })
  }

  issues.sort(
    (left, right) =>
      left.file.localeCompare(right.file) ||
      left.line - right.line ||
      left.code.localeCompare(right.code),
  )
  return {
    schema_version: 1,
    status: issues.length ? 'FAIL' : 'PASS',
    scanned_files: candidates.length,
    scanned_bytes: scannedBytes,
    scanned_lines: scannedLines,
    text_files: textFiles,
    binary_files: binaryFiles,
    workflow_files: workflowFiles,
    reviewed_synthetic_log_exception: candidateSet.has(ALLOWED_LOG),
    limits: LIMITS,
    errors: issues.length,
    issues,
  }
}

function selfTest() {
  const syntheticSecret = ['s', 'k-', 'abcdefghijklmnopqrstuvwxyz123456'].join('')
  const embedded = new URL('https://provider.example.invalid/v1')
  embedded.username = 'example'
  embedded.password = 'private-fixture-value'
  const secretText = ['OPENAI_API_KEY=' + syntheticSecret, embedded.href].join('\n')
  const secretFindings = textIssues('fixture.txt', secretText, '/tmp/release-hygiene-self-test')
  const workflow = [
    'on:',
    '  push:',
    'permissions:',
    '  contents: write',
    'jobs:',
    '  unsafe:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - uses: actions/checkout@main',
    '      - run: npm publish',
  ].join('\n')
  const workflowFindings = workflowIssues('fixture.yml', workflow)
  const pathFindings = pathIssues('.env.local')
  const requiredFindings = requiredFileIssues(new Set(REQUIRED_FILES.slice(1)))
  const codes = new Set([
    ...secretFindings.map((finding) => finding.code),
    ...workflowFindings.map((finding) => finding.code),
    ...pathFindings.map((finding) => finding.code),
    ...requiredFindings.map((finding) => finding.code),
  ])
  const expected = [
    'provider_api_key',
    'credential_in_url',
    'environment_file',
    'workflow_write_permission',
    'workflow_unpinned_action',
    'workflow_timeout_missing',
    'publish_command_on_push',
    'required_public_file_missing',
  ]
  const missing = expected.filter((code) => !codes.has(code))
  const serialized = JSON.stringify([
    ...secretFindings,
    ...workflowFindings,
    ...pathFindings,
    ...requiredFindings,
  ])
  const leaked = serialized.includes(syntheticSecret) || serialized.includes(embedded.password)
  return {
    schema_version: 1,
    status: missing.length || leaked ? 'FAIL' : 'PASS',
    checks: expected.length + 1,
    missing_codes: missing,
    secret_value_redacted: !leaked,
  }
}

async function main() {
  const { root, selfTest: requestedSelfTest } = parseArguments(process.argv.slice(2))
  if (requestedSelfTest) {
    const result = selfTest()
    console.log(JSON.stringify(result, null, 2))
    if (result.status !== 'PASS') process.exitCode = 2
    return
  }
  const result = await scan(root)
  console.log(JSON.stringify(result, null, 2))
  if (result.status !== 'PASS') process.exitCode = 1
}

try {
  await main()
} catch (error) {
  const message = error instanceof Error ? error.message : 'unknown hygiene checker failure'
  console.log(
    JSON.stringify(
      {
        schema_version: 1,
        status: 'ERROR',
        errors: 1,
        limits: LIMITS,
        issues: [
          {
            code: error instanceof OperationalError ? 'operational_error' : 'checker_error',
            message: message
              .replaceAll(portable(process.cwd()), '<workspace>')
              .replace(/\/Users\/[A-Za-z0-9._-]+/g, '/' + 'Users/<user>'),
          },
        ],
      },
      null,
      2,
    ),
  )
  process.exitCode = 2
}
