#!/usr/bin/env node

import { createHash } from 'node:crypto'
import { lstatSync, mkdirSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { pathToFileURL } from 'node:url'

const MAX_FILE_BYTES = 64 * 1024 * 1024
const MAX_TOTAL_BYTES = 512 * 1024 * 1024
const GENERATED_FILES = new Set(['manifest.json', 'verification.json', 'OWNER_CHECKLIST.md'])

export const DEFAULT_PREVIEW_FILES = Object.freeze([
  'README.md',
  'README.ru.md',
  'LICENSE',
  'NOTICE',
  'CHANGELOG.md',
  'SECURITY.md',
  'CONTRIBUTING.md',
  'CODE_OF_CONDUCT.md',
  'MAINTAINERS.md',
  'VERSIONING.md',
  'docs/KNOWN_LIMITATIONS.md',
  'docs/ROADMAP.md',
  'docs/architecture.md',
  'docs/privacy.md',
  'docs/release.md',
  'docs/release-gates.json',
  'docs/supported-platforms.md',
  'docs/threat-model.md',
  'docs/troubleshooting.md',
  'docs/upgrades.md',
  'docs/screenshots/investigation.png',
])

const BLOCKED_PATH_SEGMENTS = [
  /^\.(?:work|data|git|env|cache|ssh|aws|npm|cargo|rustup)(?:[_.-]|$)/i,
  /^(?:private|credentials?|secrets?|tokens?|private[-_]?keys?|api[-_]?key)(?:[_.-]|$)/i,
  /^(?:id_rsa|id_ed25519|models|uploads|telemetry-data|endpoint-state)(?:[_.-]|$)/i,
  /^(?:node_modules|target|dist|release-output|__pycache__|cache|model-cache)(?:[_.-]|$)/i,
]

const BLOCKED_FILE_NAMES = [
  /\.(?:db|sqlite|sqlite3|wal|shm|sock|pid|log|trace|prof|dump|dmp)$/i,
  /\.(?:pem|key|p12|pfx|jks|keystore|token|secret)$/i,
  /^(?:access|credentials?|secrets?)(?:[-_.].*)?\.json$/i,
  /^(?:identity|grant|enroll-.*)\.json$/i,
  /^(?:spool\.jsonl|device\.conf|ack|sequence|(?:agent|collector|control)\.lock)$/i,
  /^endpoint-live-.*\.png$/i,
]

const CONTENT_MARKERS = [
  { code: 'private_key', pattern: /-----BEGIN (?:[A-Z ]+ )?PRIVATE KEY-----/ },
  { code: 'aws_access_key', pattern: /\bAKIA[0-9A-Z]{16}\b/ },
  { code: 'github_token', pattern: /\bgh[pousr]_[A-Za-z0-9]{30,}\b/ },
  { code: 'openai_key', pattern: /\bsk-[A-Za-z0-9_-]{20,}\b/ },
  {
    code: 'assigned_secret',
    pattern:
      /(?:^|\n)\s*(?:OPENAI_API_KEY|ANTHROPIC_API_KEY|AWS_SECRET_ACCESS_KEY|PASSWORD|ACCESS_TOKEN|AUTH_TOKEN|CLIENT_SECRET)\s*[=:]\s*["']?(?!example|placeholder|unknown|unset|redacted|\$\{)[^\s"']{8,}/i,
  },
  { code: 'file_uri', pattern: /file:\/\//i },
  { code: 'mac_home_path', pattern: /\/Users\/[A-Za-z0-9._-]+\// },
  { code: 'linux_home_path', pattern: /\/home\/[A-Za-z0-9._-]+\// },
  { code: 'windows_home_path', pattern: /[A-Za-z]:\\Users\\[^\\\s]+\\/i },
]

function fail(message) {
  const error = new Error(message)
  error.code = 'PREVIEW_REJECTED'
  throw error
}

function normalizeRelative(candidate, label) {
  if (typeof candidate !== 'string' || candidate.length === 0 || candidate.includes('\0')) {
    fail(`${label} must be a nonempty relative path`)
  }
  const unix = candidate.replaceAll('\\', '/')
  if (path.posix.isAbsolute(unix) || /^[A-Za-z]:\//.test(unix)) {
    fail(`${label} must not be absolute: ${candidate}`)
  }
  const normalized = path.posix.normalize(unix)
  if (normalized === '.' || normalized === '..' || normalized.startsWith('../')) {
    fail(`${label} escapes its root: ${candidate}`)
  }
  if (unix.split('/').includes('..')) fail(`${label} contains parent traversal`)
  return normalized
}

function rejectSensitivePath(relative, label) {
  const segments = relative.split('/')
  const name = segments.at(-1)
  if (BLOCKED_FILE_NAMES.some((pattern) => pattern.test(name))) {
    fail(`${label} has a blocked private-data filename`)
  }
  for (const segment of segments) {
    if (BLOCKED_PATH_SEGMENTS.some((pattern) => pattern.test(segment))) {
      fail(`${label} contains a private or generated path segment`)
    }
  }
}

function checkSourceRoot(root) {
  // On macOS the system aliases /tmp and /var resolve under /private.
  const parts = root.slice(path.parse(root).root.length).split(path.sep)
  if (process.platform === 'darwin' && parts[0] === 'private' && ['tmp', 'var'].includes(parts[1])) {
    parts.shift()
  }
  rejectSensitivePath(parts.join('/'), 'source root')
}

function assertRegularSource(root, relative) {
  const pieces = relative.split('/')
  let current = root
  for (const [index, piece] of pieces.entries()) {
    const final = index === pieces.length - 1
    current = path.join(current, piece)
    let info
    try {
      info = lstatSync(current)
    } catch (error) {
      fail(`Missing preview source ${relative}: ${error.code ?? error.message}`)
    }
    if (info.isSymbolicLink()) fail(`Preview source must not contain a symlink: ${relative}`)
    if (!final && !info.isDirectory()) {
      fail(`Preview source parent is not a directory: ${relative}`)
    }
    if (final) {
      if (!info.isFile() || info.nlink !== 1) {
        fail(`Preview source must be a single-link regular file: ${relative}`)
      }
      if (info.size === 0) fail(`Preview source is empty: ${relative}`)
      if (info.size > MAX_FILE_BYTES) fail(`Preview source exceeds ${MAX_FILE_BYTES} bytes: ${relative}`)
      return info
    }
  }
  fail(`Invalid preview source: ${relative}`)
}

function inspectContent(relative, content) {
  const searchable = content.toString('latin1')
  for (const marker of CONTENT_MARKERS) {
    if (marker.pattern.test(searchable)) {
      fail(`Preview source ${relative} contains blocked content marker ${marker.code}`)
    }
  }
}

function prepareOutput(output) {
  const absolute = path.resolve(output)
  let info
  try {
    info = lstatSync(absolute)
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
    mkdirSync(absolute, { recursive: false, mode: 0o700 })
    return absolute
  }
  if (info.isSymbolicLink() || !info.isDirectory()) {
    fail('Preview output must be a real directory, not a file or symlink')
  }
  if (readdirSync(absolute).length !== 0) {
    fail('Preview output already contains files; choose a new or empty directory')
  }
  return absolute
}

function sha256(content) {
  return createHash('sha256').update(content).digest('hex')
}

function stableJSON(value) {
  return JSON.stringify(value, null, 2) + '\n'
}

function ownerChecklist(generatedAt) {
  return `# Blue SOC owner publication checklist

Generated for a local **PREVIEW ONLY** candidate at ${generatedAt}.

- [ ] Set and verify the canonical public repository path in repository settings and release links.
- [ ] Confirm an actually monitored private security-reporting channel in \`SECURITY.md\`.
- [ ] Confirm the initial maintainer list, copyright owner, Apache-2.0 choice, and third-party redistribution review.
- [ ] Run every mandatory release gate against the exact candidate digest; a skipped or stale check is not PASS.
- [ ] Reproduce installation, demo, import, investigation, regression export, restore, upgrade, rollback, and removal from the exact archive on each claimed platform.
- [ ] Review the source archive, nested artifacts, screenshots, SBOM, checksums, and provenance for private data and absolute developer paths.
- [ ] Configure real signing, macOS notarization, Windows signing, and an independently trusted checksum channel before making those claims.
- [ ] Review the support matrix, provider matrix, benchmark environment, known defects, privacy limits, and release notes for unsupported claims.
- [ ] Approve the tag, repository visibility, packages, images, release page, issues, and launch message as separate owner actions.

This assembler does not publish, sign, contact a network service, validate a nested archive, or turn unresolved gates into PASS.
`
}

export function assemblePreview({
  root = process.cwd(),
  output,
  entries = [],
  includeDefaults = true,
  generatedAt = new Date().toISOString(),
} = {}) {
  if (!output) fail('Pass an explicit --output directory')
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(generatedAt)) {
    fail('generatedAt must be an RFC3339 UTC timestamp')
  }

  const requestedRoot = path.resolve(root)
  checkSourceRoot(requestedRoot)
  const rootInfo = lstatSync(requestedRoot)
  if (rootInfo.isSymbolicLink()) fail('Source root must not be a symlink')
  if (!rootInfo.isDirectory()) fail('Source root must be a real directory')
  const sourceRoot = realpathSync(requestedRoot)
  checkSourceRoot(sourceRoot)

  const requested = []
  if (includeDefaults) {
    for (const source of DEFAULT_PREVIEW_FILES) requested.push({ source, destination: source })
  }
  for (const entry of entries) {
    if (!entry || typeof entry !== 'object') fail('Each preview entry must be an object')
    requested.push({ source: entry.source, destination: entry.destination ?? entry.source })
  }
  if (requested.length === 0) fail('Preview has no allowlisted files')

  const destinations = new Set()
  const foldedDestinations = new Set()
  const prepared = []
  let totalBytes = 0
  for (const entry of requested) {
    const source = normalizeRelative(entry.source, 'source')
    const destination = normalizeRelative(entry.destination, 'destination')
    rejectSensitivePath(source, 'source')
    rejectSensitivePath(destination, 'destination')
    if (GENERATED_FILES.has(destination)) fail(`Destination is reserved: ${destination}`)
    if (destinations.has(destination)) fail(`Duplicate preview destination: ${destination}`)
    const foldedDestination = destination.normalize('NFC').toLowerCase()
    if (foldedDestinations.has(foldedDestination)) {
      fail(`Case-colliding preview destination: ${destination}`)
    }
    destinations.add(destination)
    foldedDestinations.add(foldedDestination)
    const info = assertRegularSource(sourceRoot, source)
    totalBytes += info.size
    if (totalBytes > MAX_TOTAL_BYTES) fail(`Preview inputs exceed ${MAX_TOTAL_BYTES} bytes`)
    const content = readFileSync(path.join(sourceRoot, ...source.split('/')))
    if (content.length !== info.size) fail(`Preview source changed while reading: ${source}`)
    inspectContent(source, content)
    prepared.push({ source, destination, content, size: content.length, sha256: sha256(content) })
  }

  prepared.sort((left, right) =>
    Buffer.compare(Buffer.from(left.destination, 'utf8'), Buffer.from(right.destination, 'utf8')),
  )
  const outputPath = path.resolve(output)
  if (outputPath === sourceRoot) fail('Preview output must not replace the source root')
  const previewRoot = prepareOutput(outputPath)

  for (const file of prepared) {
    const destination = path.join(previewRoot, ...file.destination.split('/'))
    mkdirSync(path.dirname(destination), { recursive: true, mode: 0o755 })
    writeFileSync(destination, file.content, { flag: 'wx', mode: 0o644 })
    const copiedInfo = lstatSync(destination)
    const copied = readFileSync(destination)
    if (
      !copiedInfo.isFile() ||
      copiedInfo.isSymbolicLink() ||
      copiedInfo.size !== file.size ||
      sha256(copied) !== file.sha256
    ) {
      fail(`Copied preview file failed verification: ${file.destination}`)
    }
  }

  const manifest = {
    schema: 1,
    product: 'Blue SOC',
    status: 'PREVIEW_ONLY',
    generated_at_utc: generatedAt,
    files: prepared.map(({ destination, sha256: digest, size, source }) => ({
      path: destination,
      sha256: digest,
      size,
      source,
    })),
  }
  const verification = {
    schema: 1,
    status: 'PREVIEW_ONLY',
    generated_at_utc: generatedAt,
    observed: {
      allowlisted_regular_files: prepared.length,
      copied_bytes: totalBytes,
      symlinks_followed: 0,
      network_requests: 0,
      publications: 0,
      signatures_created: 0,
    },
    checks: [
      'source paths are relative and remain inside the selected root',
      'sources are nonempty, single-link regular files with no symlink component',
      'destinations are unique and exclude private-data filename patterns',
      'outer file bytes contain no recognized secret or developer-home marker',
      'SHA-256 was calculated from the exact copied bytes',
    ],
    unresolved: [
      'required release gates must be rerun against an exact source revision and candidate digest',
      'nested archives require a separate member and content inspection',
      'signing, notarization, hosted CI, and provenance are not established',
      'private security reporting and public repository identifiers require owner confirmation',
    ],
  }
  writeFileSync(path.join(previewRoot, 'manifest.json'), stableJSON(manifest), {
    flag: 'wx',
    mode: 0o644,
  })
  writeFileSync(path.join(previewRoot, 'verification.json'), stableJSON(verification), {
    flag: 'wx',
    mode: 0o644,
  })
  writeFileSync(path.join(previewRoot, 'OWNER_CHECKLIST.md'), ownerChecklist(generatedAt), {
    flag: 'wx',
    mode: 0o644,
  })
  return { manifest, verification, output: previewRoot }
}

export function parsePreviewArgs(argv) {
  const options = { entries: [], includeDefaults: true }
  for (let index = 0; index < argv.length; index += 1) {
    const argument = argv[index]
    if (argument === '--no-defaults') {
      options.includeDefaults = false
      continue
    }
    if (!['--root', '--output', '--generated-at', '--add'].includes(argument)) {
      fail(`Unknown argument: ${argument}`)
    }
    const value = argv[(index += 1)]
    if (!value) fail(`Missing value for ${argument}`)
    if (argument === '--root') options.root = value
    else if (argument === '--output') options.output = value
    else if (argument === '--generated-at') options.generatedAt = value
    else {
      const equals = value.indexOf('=')
      options.entries.push({
        source: equals === -1 ? value : value.slice(0, equals),
        destination: equals === -1 ? value : value.slice(equals + 1),
      })
    }
  }
  return options
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  try {
    const result = assemblePreview(parsePreviewArgs(process.argv.slice(2)))
    process.stdout.write(stableJSON(result.verification))
  } catch (error) {
    process.stderr.write(
      stableJSON({ status: 'BLOCKED', error: error instanceof Error ? error.message : String(error) }),
    )
    process.exitCode = error?.code === 'PREVIEW_REJECTED' ? 1 : 2
  }
}
