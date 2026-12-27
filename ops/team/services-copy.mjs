// Cold copies of the dedicated Team Services layout only. No database
// server, device listener, configuration hook or inbox is started here.
import {
  closeSync,
  constants,
  copyFileSync,
  existsSync,
  fsyncSync,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  readSync,
  readdirSync,
  realpathSync,
  statfsSync,
} from 'node:fs'
import { createHash } from 'node:crypto'
import { spawnSync } from 'node:child_process'
import { basename, dirname, isAbsolute, join, resolve } from 'node:path'
import {
  createJSON,
  defaultConfig,
  exclusive,
  privateEntry,
  readJSON,
  readLayout,
  verifyConfig,
} from './services.mjs'

process.umask(0o077)
const descriptor = 'services-layout.json'
const config = 'service-inputs.json'
const pending = 'evidence.db.review-required'
const reviewed = 'evidence.db.reviewed'
const lock = '.team-services-busy'
const manifest = 'manifest.json'
const layoutVersion = 'blue-team-services-cold/1'
const copyRoots = new Set([
  'pgdata',
  'access.json',
  'credentials',
  'evidence.db',
  'service-inputs.json',
  'services-layout.json',
  'exports',
  'socket',
  'receiver',
  'inbox-shop',
  'inbox-orders',
  'ready.json',
  reviewed,
])
const required = [
  'pgdata/PG_VERSION',
  'pgdata/global/pg_control',
  'receiver/authority.pem',
  'receiver/registry.db',
  'receiver/registry.json',
  'inbox-shop/inbox.json',
  'inbox-orders/inbox.json',
  'evidence.db',
  'access.json',
  descriptor,
  config,
]
function ensure(
  cond,
  message = 'Incomplete or changed Team Services set. Preserve it and verify the stopped original.',
) {
  if (!cond) throw Error(message)
}

function stopped(root) {
  for (const f of [
    'app.sock',
    'pgdata/postmaster.pid',
    'receiver/registry.db-wal',
    'receiver/registry.db-shm',
    'receiver/registry.db-journal',
    pending,
  ]) {
    ensure(!existsSync(join(root, f)), 'Stop all services and complete any pending access review first.')
  }
  for (const f of required) ensure(privateEntry(join(root, f)).size > 0)
  for (const folder of [
    'credentials',
    'socket',
    'exports',
    'receiver',
    'pgdata',
    'inbox-shop',
    'inbox-orders',
  ])
    privateEntry(join(root, folder), true)
  ensure(readdirSync(join(root, 'socket')).length === 0)
  const status = spawnSync('pg_controldata', ['-D', join(root, 'pgdata')], {
    env: { PATH: process.env.PATH, LC_ALL: 'C' },
    encoding: 'utf8',
    timeout: 15000,
  })
  ensure(
    !status.error &&
      status.status === 0 &&
      /^Database cluster state:\s+shut down\r?$/m.test(status.stdout),
    'Need a cleanly stopped private PostgreSQL cluster and matching pg_controldata.',
  )
}

function hashFile(path) {
  const fd = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    const h = createHash('sha256')
    const block = Buffer.alloc(65536)
    for (let n; (n = readSync(fd, block, 0, block.length, null)) > 0; ) h.update(block.subarray(0, n))
    return h.digest('hex')
  } finally {
    closeSync(fd)
  }
}

function inventory(root) {
  const entries = []
  function visit(rel, depth) {
    ensure(depth <= 20)
    for (const leaf of readdirSync(join(root, rel)).sort()) {
      if (!rel && leaf === lock) continue
      ensure(leaf !== '.' && leaf !== '..' && /^[a-zA-Z0-9_.-]+$/.test(leaf) && entries.length < 50000)
      if (!rel)
        ensure(
          copyRoots.has(leaf),
          'Unexpected file in the private Team Services root. Keep unrelated files outside it.',
        )
      const name = join(rel, leaf)
      const file = join(root, name)
      const folder = lstatSync(file).isDirectory()
      const info = privateEntry(file, folder)
      if (folder) {
        entries.push([name, 'dir'])
        visit(name, depth + 1)
      } else {
        ensure(Number.isSafeInteger(info.size))
        entries.push([name, 'file', info.size, hashFile(file)])
      }
    }
  }
  visit('', 0)
  return entries
}

function equal(a, b) {
  return JSON.stringify(a) === JSON.stringify(b)
}

function newDirectory(input, outer, total, original) {
  ensure(isAbsolute(input) && input === resolve(input), 'Select a fresh absolute destination.')
  const parent = realpathSync(dirname(input))
  privateEntry(parent, true)
  const dst = join(parent, basename(input))
  ensure(dst !== outer && !dst.startsWith(outer + '/'), 'Keep the copy outside the source.')
  ensure(dst !== original, 'Never restore in place.')
  const space = statfsSync(parent, { bigint: true })
  ensure(
    space.bavail * space.bsize > BigInt(total) + 512n * 1024n * 1024n,
    'Insufficient space for a complete copy with a 512 MiB reserve.',
  )
  mkdirSync(dst, { mode: 0o700 })
  return dst
}

function sync(path) {
  const fd = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    fsyncSync(fd)
  } finally {
    closeSync(fd)
  }
}

function copy(src, dst, entries, skip = new Set()) {
  for (const [rel, kind, size, digest] of entries) {
    if (skip.has(rel)) continue
    const out = join(dst, rel)
    if (kind === 'dir') mkdirSync(out, { mode: 0o700 })
    else {
      copyFileSync(join(src, rel), out, constants.COPYFILE_EXCL)
      sync(out)
      ensure(privateEntry(out).size === size && hashFile(out) === digest)
    }
  }
}

function inputSettings(data, settings) {
  const layout = readLayout(data, settings.root)
  const defaults = defaultConfig(settings.root, layout.ports)
  const file = verifyConfig(data, layout.ports, settings.root)
  for (const src of defaults.inputs) privateEntry(join(data, 'exports', basename(src.path)))
  return { file, ports: layout.ports }
}

function sizeOf(entries) {
  const size = entries.reduce((n, x) => n + (x[2] ?? 0), 0)
  ensure(Number.isSafeInteger(size))
  return size
}

function backup(destination) {
  const path = resolve(process.env.BLUE_TEAM_SERVICES_ROOT || '.data/team-services')
  privateEntry(path, true)
  const root = realpathSync(path)
  const release = exclusive(root)
  try {
    stopped(root)
    readLayout(root)
    inputSettings(root, readJSON(join(root, descriptor)))
    const entries = inventory(root)
    const total = sizeOf(entries)
    const dir = newDirectory(destination, root, total)
    const data = join(dir, 'data')
    mkdirSync(data, { mode: 0o700 })
    copy(root, data, entries)
    stopped(root)
    ensure(equal(inventory(root), entries))
    ensure(equal(inventory(data), entries))
    const target = join(dir, manifest)
    createJSON(target, { format: layoutVersion, created: new Date().toISOString(), entries })
    sync(target)
    return { mode: 'backup', manifest_sha256: hashFile(target), entries: entries.length, bytes: total }
  } finally {
    release()
  }
}

function restore(input, destination, expected) {
  ensure(
    /^[a-f0-9]{64}$/.test(expected),
    'Use the separately retained lowercase SHA-256 of the manifest.',
  )
  ensure(isAbsolute(input))
  privateEntry(input, true)
  const root = realpathSync(input)
  const data = join(root, 'data')
  privateEntry(data, true)
  const manifestFile = join(root, manifest)
  ensure(
    privateEntry(manifestFile).size <= 16 * 1024 * 1024 && hashFile(manifestFile) === expected,
    'The private manifest differs from the independently saved checksum.',
  )
  const spec = JSON.parse(readFileSync(manifestFile, 'utf8'))
  ensure(spec.format === layoutVersion)
  // Inventory names come only from the verified local directory walk.
  // Never derive a read or write path from an entry in the manifest.
  const entries = inventory(data)
  ensure(equal(entries, spec.entries))
  stopped(data)
  const settings = readJSON(join(data, descriptor))
  const { file, ports } = inputSettings(data, settings)
  const dst = newDirectory(destination, root, sizeOf(entries), settings.root)
  const release = exclusive(dst)
  let ready = false
  try {
    createJSON(join(dst, pending), { database: 'bluesoc', manifest_sha256: expected })
    sync(join(dst, pending))
    copy(data, dst, entries, new Set([config, descriptor, reviewed, 'ready.json']))
    // The file checkpoint remains bound to the original identity. A
    // copied reader has to be reviewed in Infrastructure before replay.
    const mapped = defaultConfig(dst, ports).inputs
    createJSON(join(dst, config), { ...file, inputs: [...mapped, ...file.inputs.slice(mapped.length)] })
    sync(join(dst, config))
    ensure(hashFile(manifestFile) === expected && equal(inventory(data), entries))
    createJSON(join(dst, 'ready.json'), { manifest_sha256: expected })
    sync(join(dst, 'ready.json'))
    createJSON(join(dst, descriptor), { ...settings, root: dst })
    sync(join(dst, descriptor))
    ready = true
    return { mode: 'restore', entries: entries.length, review_required: true, started: false }
  } finally {
    // Never make partial output eligible for normal startup.
    if (ready) release()
  }
}

try {
  ensure(process.getuid() !== 0, 'Use the private unprivileged Team Services account.')
  const [command, ...args] = process.argv.slice(2)
  if (command === 'backup' && args.length === 1) console.log(JSON.stringify(backup(...args)))
  else if (command === 'restore' && args.length === 3) console.log(JSON.stringify(restore(...args)))
  else
    throw Error(
      'Use services-copy.mjs backup NEW_ABSOLUTE or restore BACKUP NEW_ABSOLUTE MANIFEST_SHA256.',
    )
} catch (error) {
  console.error(
    error?.constructor === Error
      ? error.message
      : 'Cannot copy the stopped Team Services set. Check path, ownership, space and permissions.',
  )
  process.exitCode = 1
}
