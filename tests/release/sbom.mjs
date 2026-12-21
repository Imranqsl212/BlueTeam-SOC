#!/usr/bin/env node

import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const generator = path.join(root, 'ops/local/sbom.mjs')
const workRoot = path.join(root, '.work')
const digest = `sha256:${'a'.repeat(64)}`
const revision = 'qa-sbom-revision'
const createdAt = '2026-12-18T00:00:00Z'
const expectedDirectDependencies = 13 // Four Go modules, nine npm packages and no Cargo dependencies.
const manifests = [
  'go.mod',
  'go.sum',
  'package.json',
  'package-lock.json',
  'endpoint/Cargo.toml',
  'endpoint/Cargo.lock',
]

function sha256(value) {
  return createHash('sha256').update(value).digest('hex')
}

function purlPath(name) {
  return name
    .split('/')
    .map((part) => encodeURIComponent(part))
    .join('/')
}

function run(output, extra = []) {
  return spawnSync(
    process.execPath,
    [
      generator,
      '--root',
      root,
      '--output',
      output,
      '--created-at',
      createdAt,
      '--candidate-digest',
      digest,
      '--revision',
      revision,
      ...extra,
    ],
    {
      cwd: root,
      encoding: 'utf8',
      env: {
        ...process.env,
        GOENV: 'off',
        GOPROXY: 'off',
        GOSUMDB: 'off',
        GOTOOLCHAIN: 'local',
        GOVCS: '*:off',
      },
      maxBuffer: 2 * 1024 * 1024,
      timeout: 45_000,
    },
  )
}

function readBounded(relative, maximum = 2 * 1024 * 1024) {
  const bytes = readFileSync(path.join(root, relative))
  assert(bytes.length <= maximum, `${relative} exceeds the independent QA bound`)
  return bytes
}

function parseGoDirect(text) {
  const direct = new Map()
  let block = false
  for (const original of text.split(/\r?\n/)) {
    const line = original.trim()
    if (!line || line.startsWith('//')) continue
    if (line === 'require (') {
      block = true
      continue
    }
    if (block && line === ')') {
      block = false
      continue
    }
    const candidate = block ? line : line.startsWith('require ') ? line.slice(8).trim() : ''
    if (!candidate || /\/\/\s*indirect\s*$/.test(candidate)) continue
    const fields = candidate
      .replace(/\/\/.*$/, '')
      .trim()
      .split(/\s+/)
    assert.equal(fields.length, 2, `unsupported direct go.mod requirement: ${candidate}`)
    direct.set(fields[0], fields[1])
  }
  assert.equal(block, false, 'unterminated go.mod require block')
  return direct
}

function parseNpmDirect(lock) {
  assert.equal(lock.lockfileVersion, 3)
  const metadata = lock.packages?.['']
  assert(metadata && typeof metadata === 'object', 'package-lock root metadata is missing')
  const names = new Set()
  for (const field of ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies']) {
    for (const name of Object.keys(metadata[field] ?? {})) names.add(name)
  }
  const direct = new Map()
  for (const name of names) {
    const entry = lock.packages[`node_modules/${name}`]
    assert(entry?.version, `package-lock is missing direct package ${name}`)
    direct.set(name, entry.version)
  }
  return { metadata, direct }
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

function parseCargoManifest(text) {
  let section = ''
  const packageFields = new Map()
  const direct = new Set()
  for (const original of text.split(/\r?\n/)) {
    const line = stripTomlComment(original).trim()
    if (!line) continue
    const heading = /^\[([^\]]+)\]$/.exec(line)
    if (heading) {
      section = heading[1]
      continue
    }
    const assignment = /^([A-Za-z0-9_-]+)\s*=\s*(.+)$/.exec(line)
    if (!assignment) continue
    if (section === 'package' && ['name', 'version'].includes(assignment[1])) {
      const value = /^"([^"]+)"$/.exec(assignment[2])
      assert(value, `unsupported Cargo.toml package value: ${line}`)
      packageFields.set(assignment[1], value[1])
    } else if (section === 'dependencies') {
      direct.add(assignment[1])
    }
  }
  assert(packageFields.has('name') && packageFields.has('version'))
  return { packageFields, direct }
}

function packagePurl(entry) {
  const references = entry.externalRefs ?? []
  assert.equal(references.length, 1, `${entry.SPDXID} must have exactly one package URL`)
  const reference = references[0]
  assert.equal(reference.referenceCategory, 'PACKAGE-MANAGER')
  assert.equal(reference.referenceType, 'purl')
  return reference.referenceLocator
}

function verifyDocument(document, bytes) {
  assert.equal(document.spdxVersion, 'SPDX-2.3')
  assert.equal(document.dataLicense, 'CC0-1.0')
  assert.equal(document.SPDXID, 'SPDXRef-DOCUMENT')
  assert.equal(document.creationInfo?.created, createdAt)
  assert(document.documentNamespace.includes(encodeURIComponent(revision)))
  assert(document.documentNamespace.includes(encodeURIComponent(digest)))

  const identifiers = new Set(['SPDXRef-DOCUMENT'])
  const byPurl = new Map()
  for (const entry of document.packages ?? []) {
    assert(!identifiers.has(entry.SPDXID), `duplicate SPDXID ${entry.SPDXID}`)
    identifiers.add(entry.SPDXID)
    const purl = packagePurl(entry)
    assert(!byPurl.has(purl), `duplicate package URL ${purl}`)
    byPurl.set(purl, entry)
  }
  for (const entry of document.files ?? []) {
    assert(!identifiers.has(entry.SPDXID), `duplicate SPDXID ${entry.SPDXID}`)
    identifiers.add(entry.SPDXID)
  }

  for (const relationship of document.relationships ?? []) {
    assert(
      identifiers.has(relationship.spdxElementId),
      `unknown relationship source ${relationship.spdxElementId}`,
    )
    assert(
      identifiers.has(relationship.relatedSpdxElement),
      `unknown relationship target ${relationship.relatedSpdxElement}`,
    )
  }

  const describes = document.relationships.filter(
    (relationship) =>
      relationship.spdxElementId === 'SPDXRef-DOCUMENT' && relationship.relationshipType === 'DESCRIBES',
  )
  assert.equal(describes.length, 1, 'document must describe exactly one candidate root')
  const candidateID = describes[0].relatedSpdxElement
  assert(identifiers.has(candidateID), 'DESCRIBES target is missing')

  const goDirect = parseGoDirect(readBounded('go.mod').toString('utf8'))
  const sysVersion = 'v0.39.0'
  assert.equal(goDirect.get('golang.org/x/sys'), sysVersion, 'x/sys must be a direct Go dependency')
  const sys = byPurl.get(`pkg:golang/golang.org/x/sys@${sysVersion}`)
  assert.equal(sys?.name, 'golang.org/x/sys')
  assert.equal(sys.versionInfo, sysVersion)
  const packageLock = JSON.parse(readBounded('package-lock.json').toString('utf8'))
  const npm = parseNpmDirect(packageLock)
  const cargo = parseCargoManifest(readBounded('endpoint/Cargo.toml').toString('utf8'))
  const packageJSON = JSON.parse(readBounded('package.json').toString('utf8'))

  const goRootPurl = `pkg:golang/${purlPath('bluesoc')}@${encodeURIComponent(revision)}`
  const npmRootPurl = `pkg:npm/${purlPath(npm.metadata.name)}@${encodeURIComponent(npm.metadata.version)}`
  const cargoRootPurl = `pkg:cargo/${purlPath(cargo.packageFields.get('name'))}@${encodeURIComponent(cargo.packageFields.get('version'))}`
  const roots = [goRootPurl, npmRootPurl, cargoRootPurl].map((purl) => {
    const entry = byPurl.get(purl)
    assert(entry, `manager root is absent: ${purl}`)
    return entry
  })
  for (const entry of roots) {
    assert(
      document.relationships.some(
        (relationship) =>
          relationship.spdxElementId === candidateID &&
          relationship.relationshipType === 'DEPENDS_ON' &&
          relationship.relatedSpdxElement === entry.SPDXID,
      ),
      `candidate does not depend on ${entry.SPDXID}`,
    )
  }

  const expectedByRoot = new Map([
    [
      roots[0].SPDXID,
      [...goDirect].map(
        ([name, version]) => `pkg:golang/${purlPath(name)}@${encodeURIComponent(version)}`,
      ),
    ],
    [
      roots[1].SPDXID,
      [...npm.direct].map(
        ([name, version]) => `pkg:npm/${purlPath(name)}@${encodeURIComponent(version)}`,
      ),
    ],
    [roots[2].SPDXID, [...cargo.direct]],
  ])
  for (const [rootID, expectedPurls] of expectedByRoot) {
    const actual = document.relationships.filter(
      (relationship) =>
        relationship.spdxElementId === rootID && relationship.relationshipType === 'DEPENDS_ON',
    )
    assert.equal(actual.length, expectedPurls.length, `unexpected direct dependency count for ${rootID}`)
    for (const purl of expectedPurls) {
      const dependency = byPurl.get(purl)
      assert(dependency, `direct dependency is absent: ${purl}`)
      assert(
        actual.some((relationship) => relationship.relatedSpdxElement === dependency.SPDXID),
        `direct dependency edge is absent: ${purl}`,
      )
    }
  }
  const directDependencies = goDirect.size + npm.direct.size + cargo.direct.size
  assert.equal(
    directDependencies,
    expectedDirectDependencies,
    'review direct dependency count when manifests change',
  )
  assert.equal(packageJSON.name, npm.metadata.name)
  assert.equal(packageJSON.version, npm.metadata.version)

  const fileByName = new Map((document.files ?? []).map((entry) => [entry.fileName, entry]))
  assert.equal(fileByName.size, manifests.length)
  for (const relative of manifests) {
    const entry = fileByName.get(`./${relative}`)
    assert(entry, `manifest evidence is absent: ${relative}`)
    assert.deepEqual(entry.checksums, [
      { algorithm: 'SHA256', checksumValue: sha256(readBounded(relative)) },
    ])
  }

  const text = bytes.toString('utf8')
  assert.equal(text.includes(root), false, 'SBOM contains the repository path')
  assert.doesNotMatch(text, /\/Users\/[A-Za-z0-9._-]+\//)
  assert.doesNotMatch(text, /\/home\/[A-Za-z0-9._-]+\//)
  assert.doesNotMatch(text, /[A-Za-z]:\\Users\\[^\\\s]+\\/i)
  return {
    packages: document.packages.length,
    relationships: document.relationships.length,
    directDependencies,
  }
}

let qaRoot
let outsideRoot
try {
  mkdirSync(workRoot, { recursive: true, mode: 0o700 })
  qaRoot = mkdtempSync(path.join(workRoot, 'sbom-qa-'))
  const first = path.join(qaRoot, 'first.spdx.json')
  const second = path.join(qaRoot, 'second.spdx.json')
  for (const output of [first, second]) {
    const result = run(output)
    assert.equal(result.status, 0, result.stderr)
    const summary = JSON.parse(result.stdout)
    assert.equal(summary.candidateDigest, digest)
    assert.equal(summary.revision, revision)
    assert.equal(summary.directDependencies, expectedDirectDependencies)
  }
  const firstBytes = readFileSync(first)
  const secondBytes = readFileSync(second)
  assert.deepEqual(secondBytes, firstBytes, 'repeated SBOM bytes differ')
  assert.equal(sha256(secondBytes), sha256(firstBytes), 'repeated SBOM digests differ')
  const observed = verifyDocument(JSON.parse(firstBytes.toString('utf8')), firstBytes)
  if (process.platform !== 'win32') {
    assert.equal(lstatSync(first).mode & 0o777, 0o600)
    assert.equal(lstatSync(second).mode & 0o777, 0o600)
  }
  assert.equal(
    readdirSync(qaRoot).some((name) => name.endsWith('.tmp')),
    false,
    'atomic temporary output remained after success',
  )

  const malformed = path.join(qaRoot, 'malformed.spdx.json')
  const malformedResult = spawnSync(
    process.execPath,
    [
      generator,
      '--root',
      root,
      '--output',
      malformed,
      '--created-at',
      createdAt,
      '--candidate-digest',
      'sha256:ABC',
      '--revision',
      revision,
    ],
    { cwd: root, encoding: 'utf8', timeout: 45_000 },
  )
  assert.equal(malformedResult.status, 1)
  assert.equal(readdirSync(qaRoot).includes(path.basename(malformed)), false)

  const target = path.join(qaRoot, 'symlink-target.json')
  const link = path.join(qaRoot, 'symlink-output.json')
  writeFileSync(target, 'sentinel\n', { mode: 0o600 })
  symlinkSync(path.basename(target), link)
  const symlinkResult = run(link)
  assert.equal(symlinkResult.status, 1)
  assert.equal(readFileSync(target, 'utf8'), 'sentinel\n')
  assert(lstatSync(link).isSymbolicLink())

  const realParent = path.join(qaRoot, 'real-parent')
  const linkedParent = path.join(qaRoot, 'linked-parent')
  mkdirSync(realParent)
  symlinkSync(path.basename(realParent), linkedParent, 'dir')
  const linkedParentResult = run(path.join(linkedParent, 'through-link.spdx.json'))
  assert.equal(linkedParentResult.status, 1)
  assert.equal(readdirSync(realParent).length, 0, 'symlink component received an SBOM output')

  outsideRoot = mkdtempSync(path.join(os.tmpdir(), 'blue-soc-sbom-outside-'))
  const outside = path.join(outsideRoot, 'outside.spdx.json')
  const outsideResult = run(outside)
  assert.equal(
    outsideResult.status,
    1,
    'SBOM generator accepted an output outside the repository .work directory',
  )
  assert.equal(readdirSync(outsideRoot).length, 0, 'outside-.work output was created')

  process.stdout.write(
    `${JSON.stringify({
      status: 'PASS',
      deterministic_sha256: sha256(firstBytes),
      packages: observed.packages,
      relationships: observed.relationships,
      manifests: manifests.length,
      direct_dependencies: observed.directDependencies,
      negative_invocations: 4,
    })}\n`,
  )
} catch (error) {
  const home = os.homedir()
  const message = (error instanceof Error ? error.message : String(error))
    .replaceAll(root, '<repository>')
    .replaceAll(home, '<home>')
  process.stderr.write(`${JSON.stringify({ status: 'FAIL', error: message })}\n`)
  process.exitCode = 1
} finally {
  if (qaRoot) rmSync(qaRoot, { recursive: true, force: true })
  if (outsideRoot) rmSync(outsideRoot, { recursive: true, force: true })
}
