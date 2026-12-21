#!/usr/bin/env node

import { createHash } from 'node:crypto'
import { spawnSync } from 'node:child_process'
import {
  closeSync,
  existsSync,
  fsyncSync,
  lstatSync,
  openSync,
  readFileSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const TOOL_VERSION = '1.0.0'
const REQUIRED_MANIFESTS = [
  'go.mod',
  'go.sum',
  'package.json',
  'package-lock.json',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
]

function fail(message) {
  throw new Error(message)
}

function isPlainObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function requireSafeText(value, label, maximum = 512) {
  if (typeof value !== 'string' || value.length === 0 || value.length > maximum) {
    fail(`${label} must be a non-empty string no longer than ${maximum} characters`)
  }
  if (/\p{Cc}/u.test(value)) fail(`${label} must not contain control characters`)
  return value
}

function validateCreatedAt(value) {
  requireSafeText(value, '--created-at', 32)
  const match = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(\.\d{1,3})?Z$/.exec(value)
  if (!match) fail('--created-at must be an RFC 3339 UTC timestamp with at most millisecond precision')
  const normalized = `${match[1]}${(match[2] ?? '.000').padEnd(4, '0')}Z`
  const parsed = new Date(value)
  if (!Number.isFinite(parsed.getTime()) || parsed.toISOString() !== normalized) {
    fail('--created-at is not a valid calendar timestamp')
  }
  return value
}

function validateCandidateDigest(value) {
  if (typeof value !== 'string' || !/^sha256:[0-9a-f]{64}$/.test(value)) {
    fail('--candidate-digest must be exactly sha256:<64 lowercase hexadecimal characters>')
  }
  return value
}

function parseArguments(argv) {
  const options = {}
  const allowed = new Set(['--output', '--created-at', '--candidate-digest', '--revision', '--root'])
  for (let index = 0; index < argv.length; index += 1) {
    const key = argv[index]
    if (key === '--help') return { help: true }
    if (!allowed.has(key)) fail(`unknown argument: ${key}`)
    if (Object.hasOwn(options, key)) fail(`duplicate argument: ${key}`)
    const value = argv[index + 1]
    if (value === undefined || value.startsWith('--')) fail(`missing value for ${key}`)
    options[key] = value
    index += 1
  }

  for (const required of ['--output', '--created-at', '--candidate-digest', '--revision']) {
    if (!Object.hasOwn(options, required)) fail(`missing required argument: ${required}`)
  }
  validateCreatedAt(options['--created-at'])
  validateCandidateDigest(options['--candidate-digest'])
  requireSafeText(options['--revision'], '--revision', 200)
  requireSafeText(options['--output'], '--output', 4096)
  if (options['--root'] !== undefined) requireSafeText(options['--root'], '--root', 4096)
  return {
    output: options['--output'],
    createdAt: options['--created-at'],
    candidateDigest: options['--candidate-digest'],
    revision: options['--revision'],
    root: options['--root'] ?? process.cwd(),
  }
}

function assertRegularRoot(rootInput) {
  const root = path.resolve(rootInput)
  const metadata = lstatSync(root)
  if (metadata.isSymbolicLink() || !metadata.isDirectory()) {
    fail('--root must identify a real directory, not a symlink')
  }
  return root
}

function readRequiredManifest(root, relativePath) {
  const absolutePath = path.resolve(root, relativePath)
  const rootPrefix = `${root}${path.sep}`
  if (!absolutePath.startsWith(rootPrefix)) fail(`unsafe manifest path: ${relativePath}`)
  const metadata = lstatSync(absolutePath)
  if (metadata.isSymbolicLink() || !metadata.isFile()) {
    fail(`required manifest must be a regular file: ${relativePath}`)
  }
  return { absolutePath, bytes: readFileSync(absolutePath), relativePath }
}

function parseJSONObject(bytes, label) {
  let value
  try {
    value = JSON.parse(bytes.toString('utf8'))
  } catch (error) {
    fail(`${label} is malformed JSON: ${error.message}`)
  }
  if (!isPlainObject(value)) fail(`${label} must contain a JSON object`)
  return value
}

export function parseJSONSequence(text, label = 'JSON sequence') {
  const values = []
  let start = -1
  let depth = 0
  let inString = false
  let escaped = false

  for (let index = 0; index < text.length; index += 1) {
    const character = text[index]
    if (start === -1) {
      if (/\s/.test(character)) continue
      if (character !== '{') fail(`${label} contains data outside a JSON object`)
      start = index
      depth = 1
      continue
    }
    if (inString) {
      if (escaped) escaped = false
      else if (character === '\\') escaped = true
      else if (character === '"') inString = false
      continue
    }
    if (character === '"') inString = true
    else if (character === '{') depth += 1
    else if (character === '}') {
      depth -= 1
      if (depth === 0) {
        let value
        try {
          value = JSON.parse(text.slice(start, index + 1))
        } catch (error) {
          fail(`${label} contains malformed JSON: ${error.message}`)
        }
        if (!isPlainObject(value)) fail(`${label} entries must be JSON objects`)
        values.push(value)
        start = -1
      }
    }
  }
  if (start !== -1 || inString || depth !== 0) fail(`${label} ended inside a JSON object`)
  if (values.length === 0) fail(`${label} is empty`)
  return values
}

function collectGoModules(root) {
  const result = spawnSync('go', ['list', '-m', '-json', 'all'], {
    cwd: root,
    encoding: 'utf8',
    env: {
      ...process.env,
      GOENV: 'off',
      GOFLAGS: '',
      GONOPROXY: 'none',
      GONOSUMDB: 'none',
      GOPRIVATE: '',
      GOPROXY: 'off',
      GOSUMDB: 'off',
      GOTOOLCHAIN: 'local',
      GOVCS: '*:off',
    },
    maxBuffer: 32 * 1024 * 1024,
    timeout: 30_000,
  })
  if (result.error) fail(`offline go list failed: ${result.error.message.replaceAll(root, '<root>')}`)
  if (result.status !== 0) {
    const detail = (result.stderr || '').trim().replaceAll(root, '<root>')
    fail(`offline go list failed with status ${result.status}${detail ? `: ${detail}` : ''}`)
  }
  const modules = parseJSONSequence(result.stdout, 'go list output')
  const main = modules.filter((module) => module.Main === true)
  if (main.length !== 1) fail(`go list must return exactly one main module; received ${main.length}`)
  for (const module of modules) {
    requireSafeText(module.Path, 'Go module path')
    if (!module.Main) requireSafeText(module.Version, `Go module version for ${module.Path}`)
  }
  return { main: main[0], modules: modules.filter((module) => !module.Main) }
}

function stripTomlComment(line) {
  let quoted = false
  let escaped = false
  for (let index = 0; index < line.length; index += 1) {
    const character = line[index]
    if (quoted) {
      if (escaped) escaped = false
      else if (character === '\\') escaped = true
      else if (character === '"') quoted = false
    } else if (character === '"') quoted = true
    else if (character === '#') return line.slice(0, index)
  }
  return line
}

function bracketBalance(value) {
  let balance = 0
  let quoted = false
  let escaped = false
  for (const character of value) {
    if (quoted) {
      if (escaped) escaped = false
      else if (character === '\\') escaped = true
      else if (character === '"') quoted = false
    } else if (character === '"') quoted = true
    else if (character === '[') balance += 1
    else if (character === ']') balance -= 1
  }
  return balance
}

function readTomlAssignment(lines, startingIndex, label) {
  const first = stripTomlComment(lines[startingIndex]).trim()
  const match = /^([A-Za-z0-9_-]+)\s*=\s*(.*)$/.exec(first)
  if (!match) fail(`${label} has an invalid assignment on line ${startingIndex + 1}`)
  let value = match[2]
  let balance = bracketBalance(value)
  let index = startingIndex
  while (balance > 0) {
    index += 1
    if (index >= lines.length) fail(`${label} has an unterminated array`)
    const addition = stripTomlComment(lines[index]).trim()
    value += `\n${addition}`
    balance += bracketBalance(addition)
  }
  if (balance !== 0) fail(`${label} has unbalanced array brackets`)
  return { key: match[1], value: value.trim(), endingIndex: index }
}

function parseTomlString(value, label) {
  if (!/^"/.test(value)) fail(`${label} must be a basic TOML string`)
  let parsed
  try {
    parsed = JSON.parse(value)
  } catch (error) {
    fail(`${label} is malformed: ${error.message}`)
  }
  return requireSafeText(parsed, label)
}

function parseTomlStringArray(value, label) {
  if (!value.startsWith('[') || !value.endsWith(']')) fail(`${label} must be an array`)
  const inner = value.slice(1, -1)
  const entries = []
  let index = 0
  while (index < inner.length) {
    while (index < inner.length && /\s/.test(inner[index])) index += 1
    if (index >= inner.length) break
    if (inner[index] !== '"') fail(`${label} may contain only basic TOML strings`)
    const start = index
    index += 1
    let escaped = false
    for (; index < inner.length; index += 1) {
      const character = inner[index]
      if (escaped) escaped = false
      else if (character === '\\') escaped = true
      else if (character === '"') break
    }
    if (index >= inner.length) fail(`${label} contains an unterminated string`)
    entries.push(parseTomlString(inner.slice(start, index + 1), label))
    index += 1
    while (index < inner.length && /\s/.test(inner[index])) index += 1
    if (index < inner.length && inner[index] !== ',') fail(`${label} entries must be comma separated`)
    if (index < inner.length) index += 1
  }
  return entries
}

export function parseCargoLock(text) {
  if (typeof text !== 'string' || text.includes('\0')) fail('Cargo.lock contains invalid data')
  const lines = text.replaceAll('\r\n', '\n').split('\n')
  const packages = []
  let lockVersion
  let current
  let metadata = false

  const finish = () => {
    if (!current) return
    if (!current.name || !current.version) fail('Cargo.lock package entries require name and version')
    current.dependencies ??= []
    packages.push(current)
    current = undefined
  }

  for (let index = 0; index < lines.length; index += 1) {
    const line = stripTomlComment(lines[index]).trim()
    if (!line) continue
    if (line === '[[package]]') {
      finish()
      metadata = false
      current = {}
      continue
    }
    if (/^\[[^[]/.test(line)) {
      finish()
      if (line !== '[metadata]') fail(`Cargo.lock contains unsupported table ${line}`)
      metadata = true
      continue
    }
    const assignment = readTomlAssignment(lines, index, 'Cargo.lock')
    index = assignment.endingIndex
    if (metadata) continue
    if (!current) {
      if (assignment.key !== 'version' || !/^\d+$/.test(assignment.value)) {
        fail('Cargo.lock must declare its format version before package entries')
      }
      if (lockVersion !== undefined) fail('Cargo.lock declares its format version more than once')
      lockVersion = Number(assignment.value)
      continue
    }
    if (Object.hasOwn(current, assignment.key)) {
      fail(`Cargo.lock package repeats field ${assignment.key}`)
    }
    if (['name', 'version', 'source', 'checksum'].includes(assignment.key)) {
      current[assignment.key] = parseTomlString(assignment.value, `Cargo.lock ${assignment.key}`)
    } else if (assignment.key === 'dependencies') {
      current.dependencies = parseTomlStringArray(assignment.value, 'Cargo.lock dependencies')
    } else {
      fail(`Cargo.lock package contains unsupported field ${assignment.key}`)
    }
  }
  finish()
  if (lockVersion !== 3) fail(`Cargo.lock format must be version 3; received ${String(lockVersion)}`)
  if (packages.length === 0) fail('Cargo.lock contains no packages')
  const identities = new Set()
  for (const packageEntry of packages) {
    const identity = `${packageEntry.name}\0${packageEntry.version}\0${packageEntry.source ?? ''}`
    if (identities.has(identity))
      fail(`Cargo.lock repeats package ${packageEntry.name}@${packageEntry.version}`)
    identities.add(identity)
  }
  return packages
}

function parseCargoManifest(text) {
  const lines = text.replaceAll('\r\n', '\n').split('\n')
  const packageFields = {}
  let inPackage = false
  for (let index = 0; index < lines.length; index += 1) {
    const line = stripTomlComment(lines[index]).trim()
    if (!line) continue
    if (/^\[.*\]$/.test(line)) {
      inPackage = line === '[package]'
      continue
    }
    if (!inPackage) continue
    const assignment = readTomlAssignment(lines, index, 'Cargo.toml')
    index = assignment.endingIndex
    if (['name', 'version', 'license'].includes(assignment.key)) {
      packageFields[assignment.key] = parseTomlString(
        assignment.value,
        `Cargo.toml package ${assignment.key}`,
      )
    }
  }
  if (!packageFields.name || !packageFields.version) {
    fail('Cargo.toml [package] must contain name and version')
  }
  return packageFields
}

function validateNpmPackagePath(packagePath) {
  if (
    typeof packagePath !== 'string' ||
    packagePath.includes('\\') ||
    path.posix.isAbsolute(packagePath) ||
    packagePath.split('/').some((segment) => segment === '.' || segment === '..')
  ) {
    fail(`package-lock.json contains an unsafe package path: ${String(packagePath)}`)
  }
  if (!packagePath.startsWith('node_modules/')) {
    fail(`package-lock.json contains unsupported non-node_modules package path: ${packagePath}`)
  }
}

function npmNameFromPath(packagePath) {
  const parts = packagePath.split('/')
  let index = 0
  let name
  while (index < parts.length) {
    if (parts[index] !== 'node_modules') {
      fail(`package-lock.json contains an invalid npm package path: ${packagePath}`)
    }
    index += 1
    const first = parts[index]
    if (!first || first === 'node_modules') {
      fail(`package-lock.json contains an invalid npm package path: ${packagePath}`)
    }
    if (first.startsWith('@')) {
      const second = parts[index + 1]
      if (!second || second === 'node_modules') {
        fail(`package-lock.json contains an invalid npm package path: ${packagePath}`)
      }
      name = `${first}/${second}`
      index += 2
    } else {
      name = first
      index += 1
    }
  }
  return name
}

function validateDependencyMap(value, label) {
  if (value === undefined) return {}
  if (!isPlainObject(value)) fail(`${label} must be an object`)
  for (const [name, constraint] of Object.entries(value)) {
    requireSafeText(name, `${label} package name`)
    requireSafeText(constraint, `${label} constraint`)
  }
  return value
}

export function parsePackageLock(value) {
  if (!isPlainObject(value)) fail('package-lock.json must contain an object')
  if (value.lockfileVersion !== 3) {
    fail(`package-lock.json lockfileVersion must be 3; received ${String(value.lockfileVersion)}`)
  }
  if (!isPlainObject(value.packages) || !isPlainObject(value.packages[''])) {
    fail('package-lock.json must contain packages[""] root metadata')
  }
  const root = value.packages['']
  requireSafeText(root.name, 'npm root package name')
  requireSafeText(root.version, 'npm root package version')
  const directNames = new Set()
  for (const field of ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies']) {
    for (const name of Object.keys(validateDependencyMap(root[field], `npm root ${field}`))) {
      directNames.add(name)
    }
  }

  const packages = []
  const byPath = new Map()
  for (const [packagePath, entry] of Object.entries(value.packages)) {
    if (packagePath === '') continue
    validateNpmPackagePath(packagePath)
    if (!isPlainObject(entry)) fail(`package-lock.json package ${packagePath} must be an object`)
    const pathName = npmNameFromPath(packagePath)
    const name = entry.name === undefined ? pathName : entry.name
    requireSafeText(name, `npm package name at ${packagePath}`)
    requireSafeText(entry.version, `npm package version for ${name}`)
    validateDependencyMap(entry.dependencies, `npm package ${name} dependencies`)
    const parsed = {
      name,
      version: entry.version,
      license: typeof entry.license === 'string' && entry.license.length > 0 ? entry.license : undefined,
      packagePath,
    }
    packages.push(parsed)
    byPath.set(packagePath, parsed)
  }
  const direct = []
  for (const name of [...directNames].sort()) {
    const packageEntry = byPath.get(`node_modules/${name}`)
    if (!packageEntry) fail(`package-lock.json is missing direct package node_modules/${name}`)
    direct.push(packageEntry)
  }
  return { root, packages, direct }
}

function purlPath(name) {
  return name
    .split('/')
    .map((part) => encodeURIComponent(part))
    .join('/')
}

function packageURL(manager, name, version) {
  return `pkg:${manager}/${purlPath(name)}@${encodeURIComponent(version)}`
}

function slug(value) {
  const result = value
    .replace(/[^A-Za-z0-9.-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48)
  return result || 'component'
}

function compareText(left, right) {
  if (left < right) return -1
  if (left > right) return 1
  return 0
}

function stableID(kind, identity) {
  const digest = createHash('sha256').update(identity).digest('hex').slice(0, 16)
  return `SPDXRef-${kind}-${slug(identity)}-${digest}`
}

function declaredLicense(value) {
  return typeof value === 'string' && value.length > 0 ? value : 'NOASSERTION'
}

function makePackage({ id, name, version, manager, license, purpose = 'LIBRARY', sourceInfo }) {
  return {
    name,
    SPDXID: id,
    versionInfo: version,
    downloadLocation: 'NOASSERTION',
    filesAnalyzed: false,
    licenseConcluded: 'NOASSERTION',
    licenseDeclared: declaredLicense(license),
    copyrightText: 'NOASSERTION',
    primaryPackagePurpose: purpose,
    sourceInfo,
    externalRefs: [
      {
        referenceCategory: 'PACKAGE-MANAGER',
        referenceType: 'purl',
        referenceLocator: packageURL(manager, name, version),
      },
    ],
  }
}

function componentKey(manager, name, version, discriminator = '') {
  return `${manager}\0${name}\0${version}\0${discriminator}`
}

function addComponent(components, manager, entry, purpose = 'LIBRARY', sourceInfo, discriminator = '') {
  const name = requireSafeText(entry.name, `${manager} package name`)
  const version = requireSafeText(entry.version, `${manager} package version`)
  const key = componentKey(manager, name, version, discriminator)
  const existing = components.get(key)
  if (existing) {
    if (entry.license !== undefined) existing.licenseClaims.add(entry.license)
    existing.license = existing.licenseClaims.size === 1 ? [...existing.licenseClaims][0] : undefined
    return existing
  }
  const licenseClaims = new Set(entry.license === undefined ? [] : [entry.license])
  const discriminatorSuffix = discriminator
    ? `#${createHash('sha256').update(discriminator).digest('hex').slice(0, 12)}`
    : ''
  const component = {
    key,
    id: stableID(`Package-${manager}`, `${manager}:${name}@${version}${discriminatorSuffix}`),
    manager,
    name,
    version,
    license: licenseClaims.size === 1 ? entry.license : undefined,
    licenseClaims,
    purpose,
    sourceInfo,
  }
  components.set(key, component)
  return component
}

function resolveCargoDependency(reference, packages) {
  const match = /^(\S+?)(?:\s+(\S+?))?(?:\s+\((.+)\))?$/.exec(reference)
  if (!match) fail(`Cargo.lock has an invalid dependency reference: ${reference}`)
  const [, name, version, source] = match
  const candidates = packages.filter(
    (entry) =>
      entry.name === name &&
      (version === undefined || entry.version === version) &&
      (source === undefined || entry.source === source),
  )
  if (candidates.length !== 1) {
    fail(`Cargo.lock dependency ${reference} resolves to ${candidates.length} packages`)
  }
  return candidates[0]
}

function relationshipKey(relationship) {
  return `${relationship.spdxElementId}\0${relationship.relationshipType}\0${relationship.relatedSpdxElement}`
}

function addRelationship(relationships, relationship) {
  relationships.set(relationshipKey(relationship), relationship)
}

function makeFile(manifest) {
  const checksum = createHash('sha256').update(manifest.bytes).digest('hex')
  return {
    fileName: `./${manifest.relativePath}`,
    SPDXID: stableID('File', manifest.relativePath),
    checksums: [{ algorithm: 'SHA256', checksumValue: checksum }],
    fileTypes: ['SOURCE'],
    licenseConcluded: 'NOASSERTION',
    copyrightText: 'NOASSERTION',
  }
}

export function buildDocument({ root: rootInput, createdAt, candidateDigest, revision }) {
  validateCreatedAt(createdAt)
  validateCandidateDigest(candidateDigest)
  requireSafeText(revision, 'revision', 200)
  const root = assertRegularRoot(rootInput)
  const manifests = new Map(
    REQUIRED_MANIFESTS.map((relativePath) => [relativePath, readRequiredManifest(root, relativePath)]),
  )
  const packageJSON = parseJSONObject(manifests.get('package.json').bytes, 'package.json')
  requireSafeText(packageJSON.name, 'package.json name')
  requireSafeText(packageJSON.version, 'package.json version')
  const packageLock = parsePackageLock(
    parseJSONObject(manifests.get('package-lock.json').bytes, 'package-lock.json'),
  )
  if (packageLock.root.name !== packageJSON.name || packageLock.root.version !== packageJSON.version) {
    fail('package.json and package-lock.json root name/version do not match')
  }
  const cargoManifest = parseCargoManifest(manifests.get('endpoint/Cargo.toml').bytes.toString('utf8'))
  const cargoPackages = parseCargoLock(manifests.get('endpoint/Cargo.lock').bytes.toString('utf8'))
  const cargoRootCandidates = cargoPackages.filter(
    (entry) =>
      entry.name === cargoManifest.name &&
      entry.version === cargoManifest.version &&
      entry.source === undefined,
  )
  if (cargoRootCandidates.length !== 1) {
    fail(
      `Cargo.lock must contain exactly one local ${cargoManifest.name}@${cargoManifest.version} package`,
    )
  }
  const cargoRootEntry = cargoRootCandidates[0]
  const go = collectGoModules(root)

  const candidateID = 'SPDXRef-Package-Blue-SOC-Candidate'
  const candidatePackage = makePackage({
    id: candidateID,
    name: packageJSON.name,
    version: packageJSON.version,
    manager: 'generic',
    license: typeof packageJSON.license === 'string' ? packageJSON.license : undefined,
    purpose: 'APPLICATION',
    sourceInfo: `Exact candidate metadata: revision ${revision}; digest ${candidateDigest}.`,
  })
  const components = new Map()
  const goRoot = addComponent(
    components,
    'golang',
    { name: go.main.Path, version: revision },
    'APPLICATION',
    'Main Go module from offline go list; candidate revision supplies its version.',
    'root',
  )
  const npmRoot = addComponent(
    components,
    'npm',
    {
      name: packageLock.root.name,
      version: packageLock.root.version,
      license: packageLock.root.license,
    },
    'APPLICATION',
    'Root npm package from package-lock.json lockfileVersion 3.',
    'root',
  )
  const cargoRoot = addComponent(
    components,
    'cargo',
    { name: cargoRootEntry.name, version: cargoRootEntry.version, license: cargoManifest.license },
    'APPLICATION',
    'Local Rust package from endpoint/Cargo.lock format 3 and endpoint/Cargo.toml.',
    'root',
  )

  const goByIdentity = new Map()
  for (const entry of go.modules) {
    const component = addComponent(
      components,
      'golang',
      { name: entry.Path, version: entry.Version },
      'LIBRARY',
      'Go module reported by go list -m -json all with all network and VCS resolution disabled.',
    )
    goByIdentity.set(componentKey('golang', entry.Path, entry.Version), component)
  }
  const npmByEntry = new Map()
  for (const entry of packageLock.packages) {
    npmByEntry.set(
      entry,
      addComponent(
        components,
        'npm',
        entry,
        'LIBRARY',
        'npm package recorded in package-lock.json lockfileVersion 3.',
      ),
    )
  }
  const cargoByEntry = new Map([[cargoRootEntry, cargoRoot]])
  for (const entry of cargoPackages) {
    if (entry === cargoRootEntry) continue
    cargoByEntry.set(
      entry,
      addComponent(
        components,
        'cargo',
        entry,
        'LIBRARY',
        'Rust package recorded in endpoint/Cargo.lock format 3; no registry metadata was queried.',
        entry.source ?? 'local-dependency',
      ),
    )
  }

  const relationships = new Map()
  addRelationship(relationships, {
    spdxElementId: 'SPDXRef-DOCUMENT',
    relationshipType: 'DESCRIBES',
    relatedSpdxElement: candidateID,
  })
  for (const managerRoot of [goRoot, npmRoot, cargoRoot]) {
    addRelationship(relationships, {
      spdxElementId: candidateID,
      relationshipType: 'DEPENDS_ON',
      relatedSpdxElement: managerRoot.id,
    })
  }

  const directComponents = []
  for (const entry of go.modules.filter((module) => module.Indirect !== true)) {
    directComponents.push({
      owner: goRoot,
      component: goByIdentity.get(componentKey('golang', entry.Path, entry.Version)),
    })
  }
  for (const entry of packageLock.direct)
    directComponents.push({ owner: npmRoot, component: npmByEntry.get(entry) })
  for (const reference of cargoRootEntry.dependencies) {
    const entry = resolveCargoDependency(reference, cargoPackages)
    directComponents.push({ owner: cargoRoot, component: cargoByEntry.get(entry) })
  }
  for (const { owner, component } of directComponents) {
    if (!component) fail('internal error resolving a direct package dependency')
    addRelationship(relationships, {
      spdxElementId: owner.id,
      relationshipType: 'DEPENDS_ON',
      relatedSpdxElement: component.id,
    })
    addRelationship(relationships, {
      spdxElementId: candidateID,
      relationshipType: 'DEPENDS_ON',
      relatedSpdxElement: component.id,
    })
  }

  const files = [...manifests.values()]
    .map(makeFile)
    .sort((left, right) => compareText(left.fileName, right.fileName))
  for (const file of files) {
    addRelationship(relationships, {
      spdxElementId: candidateID,
      relationshipType: 'CONTAINS',
      relatedSpdxElement: file.SPDXID,
    })
  }
  const packages = [
    candidatePackage,
    ...[...components.values()]
      .sort((left, right) => compareText(left.id, right.id))
      .map((component) =>
        makePackage({
          id: component.id,
          name: component.name,
          version: component.version,
          manager: component.manager,
          license: component.license,
          purpose: component.purpose,
          sourceInfo: component.sourceInfo,
        }),
      ),
  ]
  const identifiers = new Set(['SPDXRef-DOCUMENT'])
  for (const element of [...packages, ...files]) {
    if (identifiers.has(element.SPDXID)) fail(`duplicate SPDX identifier: ${element.SPDXID}`)
    identifiers.add(element.SPDXID)
  }
  for (const relationship of relationships.values()) {
    if (!identifiers.has(relationship.spdxElementId)) {
      fail(`relationship references unknown source identifier ${relationship.spdxElementId}`)
    }
    if (!identifiers.has(relationship.relatedSpdxElement)) {
      fail(`relationship references unknown target identifier ${relationship.relatedSpdxElement}`)
    }
  }

  const documentNamespace = `https://blue-soc.invalid/spdxdocs/${encodeURIComponent(packageJSON.name)}/${encodeURIComponent(revision)}/${encodeURIComponent(candidateDigest)}`
  const document = {
    spdxVersion: 'SPDX-2.3',
    dataLicense: 'CC0-1.0',
    SPDXID: 'SPDXRef-DOCUMENT',
    name: `${packageJSON.name}-${revision}`,
    documentNamespace,
    comment: `Candidate revision: ${revision}. Candidate digest: ${candidateDigest}. Generated without network access.`,
    creationInfo: {
      created: createdAt,
      creators: [`Tool: Blue-SOC-Offline-SBOM-${TOOL_VERSION}`],
    },
    packages,
    files,
    relationships: [...relationships.values()].sort((left, right) =>
      compareText(relationshipKey(left), relationshipKey(right)),
    ),
  }
  const serialized = `${JSON.stringify(document, null, 2)}\n`
  if (serialized.includes(root)) fail('generated document contains the private repository path')
  return {
    document,
    serialized,
    inputPaths: [...manifests.values()].map((manifest) => manifest.absolutePath),
    directDependencyCount: new Set(directComponents.map(({ component }) => component.id)).size,
  }
}

function hasTraversal(pathValue) {
  return pathValue.split(/[\\/]+/).includes('..')
}

function validateWorkOutput(output, rootInput) {
  const root = path.resolve(rootInput)
  const work = path.join(root, '.work')
  const relative = path.relative(work, output)
  if (
    relative === '' ||
    relative === '..' ||
    relative.startsWith(`..${path.sep}`) ||
    path.isAbsolute(relative)
  ) {
    fail('output must be a file below the repository .work directory')
  }
  const parent = path.dirname(output)
  const components = path.relative(root, parent).split(path.sep)
  let current = root
  for (const component of components) {
    current = path.join(current, component)
    const metadata = lstatSync(current)
    if (metadata.isSymbolicLink() || !metadata.isDirectory()) {
      fail('output path components must be existing real directories, not symlinks')
    }
  }
}

export function validateOutputPath(outputInput, forbiddenPaths = [], rootInput) {
  requireSafeText(outputInput, 'output path', 4096)
  if (outputInput.includes('\0') || hasTraversal(outputInput)) {
    fail('output path must not contain traversal segments')
  }
  const output = path.resolve(outputInput)
  if (rootInput !== undefined) validateWorkOutput(output, rootInput)
  const parent = path.dirname(output)
  const parentMetadata = lstatSync(parent)
  if (parentMetadata.isSymbolicLink() || !parentMetadata.isDirectory()) {
    fail('output parent must be an existing real directory, not a symlink')
  }
  if (forbiddenPaths.map((value) => path.resolve(value)).includes(output)) {
    fail('output must not overwrite an input manifest')
  }
  if (existsSync(output)) {
    const metadata = lstatSync(output)
    if (metadata.isSymbolicLink() || !metadata.isFile()) {
      fail('existing output must be a regular file, not a symlink')
    }
  }
  return output
}

export function writeDocumentAtomic(outputInput, serialized, forbiddenPaths = [], rootInput) {
  const output = validateOutputPath(outputInput, forbiddenPaths, rootInput)
  const parent = path.dirname(output)
  const basename = path.basename(output)
  let temporary
  let descriptor
  for (let attempt = 0; attempt < 32; attempt += 1) {
    const candidate = path.join(parent, `.${basename}.${process.pid}.${attempt}.tmp`)
    try {
      descriptor = openSync(candidate, 'wx', 0o600)
      temporary = candidate
      break
    } catch (error) {
      if (error.code !== 'EEXIST') throw error
    }
  }
  if (descriptor === undefined || temporary === undefined)
    fail('could not reserve an atomic output file')
  try {
    writeFileSync(descriptor, serialized, 'utf8')
    fsyncSync(descriptor)
    closeSync(descriptor)
    descriptor = undefined
    renameSync(temporary, output)
    temporary = undefined
    try {
      const parentDescriptor = openSync(parent, 'r')
      try {
        fsyncSync(parentDescriptor)
      } finally {
        closeSync(parentDescriptor)
      }
    } catch (error) {
      if (!['EINVAL', 'ENOTSUP', 'EBADF'].includes(error.code)) throw error
    }
  } finally {
    if (descriptor !== undefined) closeSync(descriptor)
    if (temporary !== undefined && existsSync(temporary)) unlinkSync(temporary)
  }
  return output
}

export function run(argv) {
  const options = parseArguments(argv)
  if (options.help) {
    console.log(
      'Usage: node ops/local/sbom.mjs --output PATH --created-at RFC3339 --candidate-digest sha256:HEX --revision REVISION [--root PATH]',
    )
    return
  }
  const result = buildDocument(options)
  const output = writeDocumentAtomic(options.output, result.serialized, result.inputPaths, options.root)
  console.log(
    JSON.stringify({
      output: path.basename(output),
      packages: result.document.packages.length,
      files: result.document.files.length,
      relationships: result.document.relationships.length,
      directDependencies: result.directDependencyCount,
      candidateDigest: options.candidateDigest,
      revision: options.revision,
    }),
  )
}

const invokedPath = process.argv[1] === undefined ? undefined : path.resolve(process.argv[1])
if (invokedPath === fileURLToPath(import.meta.url)) {
  try {
    run(process.argv.slice(2))
  } catch (error) {
    console.error(`SBOM generation failed: ${error.message}`)
    process.exitCode = 1
  }
}
