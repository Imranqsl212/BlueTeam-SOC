import { createHash } from 'node:crypto'
import path from 'node:path'
import {
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import { fileURLToPath } from 'node:url'

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const maximumFileBytes = 1024 * 1024
const maximumTotalBytes = 8 * 1024 * 1024

const goLicenses = new Map([
  ['golang.org/x/sys', ['third_party/go.LICENSE']],
  ['github.com/lib/pq', ['third_party/lib-pq.LICENSE']],
  ['github.com/mattn/go-sqlite3', ['third_party/go-sqlite3.LICENSE']],
  ['go.yaml.in/yaml/v3', ['third_party/yaml.LICENSE', 'third_party/yaml.NOTICE']],
])
const npmRuntimeLicenses = new Map([
  ['lucide-react', ['third_party/lucide-react.LICENSE']],
  ['react', ['third_party/react.LICENSE']],
  ['react-dom', ['third_party/react-dom.LICENSE']],
  ['scheduler', ['third_party/scheduler.LICENSE']],
])
const packageLicenseNames = [
  'go',
  'go-sqlite3',
  'lib-pq',
  'react',
  'react-dom',
  'scheduler',
  'lucide-react',
  'yaml',
]

class ValidationError extends Error {}

function fail(message) {
  throw new ValidationError(message)
}

function safeRelative(relative, label) {
  if (
    typeof relative !== 'string' ||
    relative.length === 0 ||
    relative.length > 240 ||
    relative.includes('\\') ||
    path.posix.isAbsolute(relative) ||
    path.posix.normalize(relative) !== relative ||
    relative === '.' ||
    relative === '..' ||
    relative.startsWith('../')
  ) {
    fail(`${label} must be a safe repository-relative path`)
  }
}

function boundedFile(root, relative, budget, label = relative) {
  safeRelative(relative, label)
  const rootReal = realpathSync(root)
  let current = rootReal
  const parts = relative.split('/')
  for (const part of parts) {
    current = path.join(current, part)
    let info
    try {
      info = lstatSync(current)
    } catch {
      fail(`${label} is missing`)
    }
    if (info.isSymbolicLink()) fail(`${label} must not contain a symbolic link`)
  }
  const resolved = path.resolve(current)
  if (resolved !== rootReal && !resolved.startsWith(`${rootReal}${path.sep}`)) {
    fail(`${label} resolves outside the repository`)
  }
  const info = lstatSync(current)
  if (!info.isFile() || info.size === 0) fail(`${label} must be a nonempty regular file`)
  if (info.size > maximumFileBytes) fail(`${label} exceeds ${maximumFileBytes} bytes`)
  budget.bytes += info.size
  if (budget.bytes > maximumTotalBytes) fail(`license inputs exceed ${maximumTotalBytes} bytes`)
  return readFileSync(current, 'utf8')
}

function parseGoDirect(text) {
  const block = text.match(/(?:^|\n)require\s*\(([\s\S]*?)\n\)/u)
  if (!block) fail('go.mod must contain one direct require block')
  const dependencies = []
  for (const rawLine of block[1].split('\n')) {
    const line = rawLine.trim()
    if (line === '' || line.startsWith('//')) continue
    const fields = line.split(/\s+/u)
    if (fields.length !== 2 || !fields[1].startsWith('v')) fail('go.mod direct require is malformed')
    dependencies.push({ name: fields[0], version: fields[1].slice(1) })
  }
  if (new Set(dependencies.map(({ name }) => name)).size !== dependencies.length) {
    fail('go.mod repeats a direct dependency')
  }
  return dependencies
}

function parseCargoDependencies(text) {
  const lines = text.replaceAll('\r\n', '\n').split('\n')
  const dependencies = []
  let inDependencies = false
  for (const rawLine of lines) {
    const line = rawLine.replace(/\s+#.*$/u, '').trim()
    if (/^\[[^[]/u.test(line)) {
      inDependencies = line === '[dependencies]'
      continue
    }
    if (!inDependencies || line === '') continue
    const match = line.match(/^([A-Za-z0-9_-]+)\s*=/u)
    if (!match) fail('endpoint/Cargo.toml dependency entry is malformed')
    dependencies.push(match[1])
  }
  if (new Set(dependencies).size !== dependencies.length) {
    fail('endpoint/Cargo.toml repeats a direct dependency')
  }
  return dependencies
}

function parsePackageJSON(text, label) {
  try {
    const value = JSON.parse(text)
    if (value === null || typeof value !== 'object' || Array.isArray(value))
      fail(`${label} is not an object`)
    return value
  } catch (error) {
    if (error instanceof ValidationError) throw error
    fail(`${label} is invalid JSON`)
  }
}

function uniqueStrings(values, label) {
  if (values.some((value) => typeof value !== 'string' || value.length === 0)) {
    fail(`${label} contains an invalid name`)
  }
  if (new Set(values).size !== values.length) fail(`${label} contains a duplicate`)
  return values
}

function validateLicenseFiles(root, relatives, budget) {
  uniqueStrings(relatives, 'license paths')
  return new Map(relatives.map((file) => [file, boundedFile(root, file, budget, file)]))
}

function parsePackageLicenseNames(source) {
  const expansion = source.match(
    /\.\.\.\[([\s\S]*?)\]\.map\(\s*\((\w+)\)\s*=>\s*'third_party\/'\s*\+\s*\2\s*\+\s*'\.LICENSE'\s*,?\s*\)/u,
  )
  if (!expansion) fail('package.mjs license allowlist expansion is missing or unrecognized')
  const names = [...expansion[1].matchAll(/'([^']+)'/gu)].map((match) => match[1])
  uniqueStrings(names, 'package.mjs license names')
  return names
}

function equalSet(actual, expected, label) {
  const actualSet = new Set(actual)
  const expectedSet = new Set(expected)
  if (actualSet.size !== expectedSet.size || [...expectedSet].some((value) => !actualSet.has(value))) {
    fail(`${label} must be exactly: ${[...expectedSet].sort().join(', ')}`)
  }
}

function requireNoticeVersions(notice, dependencies, npmLock) {
  const expected = [
    ['golang.org/x/sys', 'golang.org/x/sys'],
    ['github.com/lib/pq', 'lib/pq'],
    ['github.com/mattn/go-sqlite3', 'go-sqlite3'],
    ['go.yaml.in/yaml/v3', 'Go YAML'],
  ]
  for (const [module, label] of expected) {
    const dependency = dependencies.find((item) => item.name === module)
    const version = module === 'go.yaml.in/yaml/v3' ? `v${dependency?.version}` : dependency?.version
    if (!dependency || !notice.includes(`${label} ${version}`)) {
      fail(`NOTICE is missing the exact ${module} version`)
    }
  }
  for (const [name, label] of [
    ['react', 'React and React DOM'],
    ['scheduler', 'scheduler'],
    ['lucide-react', 'lucide-react'],
  ]) {
    const version = npmLock.packages?.[`node_modules/${name}`]?.version
    if (typeof version !== 'string' || !notice.includes(`${label} ${version}`)) {
      fail(`NOTICE is missing the exact ${name} version`)
    }
  }
}

// The endpoint archive carries NOTICE and go.LICENSE without the Lite
// third_party directory. Keep the non-CGO SQLite stub's license with it.
// Review these rendered notices when the target toolchain changes. Their
// presence alone cannot establish which objects an individual binary links.
const runtimeNotices = new Map([
  ['MinGW-w64', '8cf9580e38caf10bef699107591f9790b1642fc999f55d8f6a1602132b48a751'],
  ['Zig', '5c537d6853e005298a285d508cff9ac7192cea23576c840d485b2b586a7ff177'],
  ['Rust standard library', '4d8071ebad555af60f972290396fbfffe450b3a7b5f37d1f088e06234f5f69ee'],
  ['musl libc', 'f9bc4423732350eb0b3f7ed7e91d530298476f8fec0c6c427a1c04ade22655af'],
  ['LLVM libunwind', 'b5efebcaca80879234098e52d1725e6d9eb8fb96a19fce625d39184b705f7b6d'],
])

function requireRuntimeNotices(notice, sqliteLicense) {
  const text = notice.replaceAll('\r\n', '\n')
  for (const label of ['go-sqlite3', ...runtimeNotices.keys()]) {
    const begin = '----- BEGIN ' + label + ' -----\n'
    const end = '----- END ' + label + ' -----\n'
    const open = text.indexOf(begin)
    const close = text.indexOf(end)
    if (
      open < 0 ||
      close <= open + begin.length ||
      text.lastIndexOf(begin) !== open ||
      text.lastIndexOf(end) !== close
    )
      fail(`NOTICE needs exactly one complete ${label} section`)
    const section = text.slice(open + begin.length, close)
    if (label === 'go-sqlite3') {
      if (section !== sqliteLicense.replaceAll('\r\n', '\n'))
        fail('NOTICE must include the full go-sqlite3 license')
    } else if (createHash('sha256').update(section).digest('hex') !== runtimeNotices.get(label)) {
      fail(`NOTICE ${label} differs from the reviewed attribution`)
    }
  }
}

export function validateReleaseLicenses(root = repository) {
  const budget = { bytes: 0 }
  const goMod = boundedFile(root, 'go.mod', budget)
  const cargoToml = boundedFile(root, 'endpoint/Cargo.toml', budget)
  const cargoLock = boundedFile(root, 'endpoint/Cargo.lock', budget)
  const packageJSON = parsePackageJSON(boundedFile(root, 'package.json', budget), 'package.json')
  const packageLock = parsePackageJSON(
    boundedFile(root, 'package-lock.json', budget),
    'package-lock.json',
  )
  const packageSource = boundedFile(root, 'ops/local/package.mjs', budget)
  const license = boundedFile(root, 'LICENSE', budget)
  const notice = boundedFile(root, 'NOTICE', budget)

  if (!license.includes('Apache License') || !license.includes('Version 2.0, January 2004')) {
    fail('LICENSE is not the complete Apache-2.0 text')
  }
  for (const statement of [
    'No third-party rule feeds, model weights, captured traffic or real customer logs are included.',
    'No third-party Python distributions, browser binaries or build tools are redistributed',
  ]) {
    if (!notice.includes(statement)) fail(`NOTICE is missing redistribution boundary: ${statement}`)
  }

  const goDirect = parseGoDirect(goMod)
  equalSet(
    goDirect.map(({ name }) => name),
    [...goLicenses.keys()],
    'mapped direct Go dependencies',
  )

  const rustDirect = parseCargoDependencies(cargoToml)
  const lockedCargoPackages = [...cargoLock.matchAll(/^name = "([^"]+)"$/gmu)].map((match) => match[1])
  for (const dependency of rustDirect) {
    if (!lockedCargoPackages.includes(dependency))
      fail(`Cargo.lock is missing direct crate ${dependency}`)
  }
  if (!/license\s*=\s*"Apache-2\.0"/u.test(cargoToml)) {
    fail('endpoint/Cargo.toml must declare Apache-2.0')
  }

  const runtime = packageJSON.dependencies ?? {}
  const development = packageJSON.devDependencies ?? {}
  const rootLock = packageLock.packages?.['']
  if (rootLock === undefined) fail('package-lock.json is missing its root package')
  for (const [group, dependencies] of [
    ['runtime', runtime],
    ['development', development],
  ]) {
    if (dependencies === null || typeof dependencies !== 'object' || Array.isArray(dependencies)) {
      fail(`package.json ${group} dependencies must be an object`)
    }
    for (const [name, version] of Object.entries(dependencies)) {
      const lockedRoot =
        group === 'runtime' ? rootLock.dependencies?.[name] : rootLock.devDependencies?.[name]
      const lockedPackage = packageLock.packages?.[`node_modules/${name}`]
      if (lockedRoot !== version || lockedPackage?.version !== version) {
        fail(`package-lock.json does not pin direct ${group} dependency ${name}@${version}`)
      }
      if (typeof lockedPackage.license !== 'string' || lockedPackage.license.trim() === '') {
        fail(`package-lock.json lacks license metadata for ${name}@${version}`)
      }
    }
  }
  equalSet(Object.keys(runtime), ['lucide-react', 'react', 'react-dom'], 'npm runtime dependencies')
  const scheduler = packageLock.packages?.['node_modules/scheduler']
  if (scheduler?.version !== '0.27.0' || scheduler.license !== 'MIT') {
    fail('package-lock.json must pin the packaged scheduler runtime')
  }

  const licensePaths = [...[...goLicenses.values()].flat(), ...[...npmRuntimeLicenses.values()].flat()]
  const licenses = validateLicenseFiles(root, licensePaths, budget)
  const actualThirdParty = readdirSync(path.join(root, 'third_party')).map(
    (name) => `third_party/${name}`,
  )
  equalSet(actualThirdParty, licensePaths, 'third_party license inventory')

  const packagedNames = parsePackageLicenseNames(packageSource)
  equalSet(packagedNames, packageLicenseNames, 'package.mjs license names')
  for (const literal of ["'LICENSE'", "'NOTICE'", "'third_party/yaml.NOTICE'"]) {
    if (!packageSource.includes(literal)) fail(`package.mjs is missing required artifact ${literal}`)
  }
  if (/node_modules|models?\/|feeds?\/|\.gguf|\.onnx/iu.test(packageSource)) {
    fail('package.mjs attempts to redistribute a model, feed, or dependency tree')
  }

  requireNoticeVersions(notice, goDirect, packageLock)
  requireRuntimeNotices(notice, licenses.get('third_party/go-sqlite3.LICENSE'))
  return {
    go_direct: goDirect.length,
    rust_direct: rustDirect.length,
    npm_runtime_direct: Object.keys(runtime).length,
    npm_development_direct: Object.keys(development).length,
    packaged_license_files: licensePaths.filter((item) => item.endsWith('.LICENSE')).length,
    packaged_notice_files: licensePaths.filter((item) => item.endsWith('.NOTICE')).length,
    scanned_bytes: budget.bytes,
  }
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

function runSelfTest() {
  const scratch = mkdtempSync(path.join(os.tmpdir(), 'bluesoc-license-self-test-'))
  try {
    mkdirSync(path.join(scratch, 'third_party'), { mode: 0o700 })
    writeFileSync(path.join(scratch, 'third_party', 'one.LICENSE'), 'one\n', { mode: 0o600 })
    writeFileSync(path.join(scratch, 'outside.LICENSE'), 'outside\n', { mode: 0o600 })
    symlinkSync(
      path.join(scratch, 'outside.LICENSE'),
      path.join(scratch, 'third_party', 'linked.LICENSE'),
    )

    let negativeCases = 0
    const negative = (name, paths, pattern) => {
      expectFailure(name, () => validateLicenseFiles(scratch, paths, { bytes: 0 }), pattern)
      negativeCases += 1
    }
    negative(
      'duplicate license path',
      ['third_party/one.LICENSE', 'third_party/one.LICENSE'],
      /duplicate/u,
    )
    negative('traversal', ['../outside.LICENSE'], /safe repository-relative/u)
    negative('symlink', ['third_party/linked.LICENSE'], /symbolic link/u)
    negative('missing file', ['third_party/missing.LICENSE'], /missing/u)
    writeFileSync(path.join(scratch, 'third_party', 'empty.LICENSE'), '', { mode: 0o600 })
    negative('empty file', ['third_party/empty.LICENSE'], /nonempty regular file/u)
    const budget = { bytes: 0 }
    const notice = boundedFile(repository, 'NOTICE', budget)
    const sqlite = boundedFile(repository, 'third_party/go-sqlite3.LICENSE', budget)
    const reject = (name, changed, pattern) => {
      expectFailure(name, () => requireRuntimeNotices(changed, sqlite), pattern)
      negativeCases += 1
    }
    reject('SQLite omitted', notice.replace(sqlite, ''), /go-sqlite3/u)
    reject('SQLite altered', notice.replace(sqlite, 'short\n'), /full go-sqlite3/u)
    for (const label of runtimeNotices.keys()) {
      const end = '----- END ' + label + ' -----'
      reject(label + ' altered', notice.replace(end, 'changed\n' + end), /reviewed attribution/u)
      reject(label + ' duplicate', notice + end + '\n', /exactly one complete/u)
    }
    return negativeCases
  } finally {
    rmSync(scratch, { recursive: true, force: true })
  }
}

function main() {
  const args = process.argv.slice(2)
  if (args.some((argument) => argument !== '--self-test')) {
    fail('usage: node tests/release/licenses.mjs [--self-test]')
  }
  const result = validateReleaseLicenses()
  const negativeCases = args.includes('--self-test') ? runSelfTest() : 0
  process.stdout.write(`${JSON.stringify({ valid: true, ...result, negative_cases: negativeCases })}\n`)
}

const invokedDirectly =
  process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)

if (invokedDirectly) {
  try {
    main()
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    process.stderr.write(`invalid release licenses: ${message}\n`)
    process.exitCode = 2
  }
}
