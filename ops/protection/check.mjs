// Inspect only fixed, local dependencies. No collection, image pull, database
// initialization or bind occurs here. The actual guest repeats every check.
import { spawnSync } from 'node:child_process'
import { statfsSync } from 'node:fs'
import { checkLinuxGuest } from '../service-input/linux-guest.mjs'
import { environment } from './processes.mjs'
import { binaries } from './runtime.mjs'

export function checkCapacity(blocks, size) {
  const bytes = BigInt(blocks) * BigInt(size)
  if (bytes <= 512n * 1024n * 1024n)
    throw new Error(
      'The private temporary volume is at the 512 MiB service reserve. Free space before starting.',
    )
  return Number(bytes / (1024n * 1024n))
}

export function checkPostgres(run = spawnSync) {
  const versions = new Set()
  for (const name of ['initdb', 'postgres', 'pg_isready']) {
    const result = run(name, ['--version'], {
      encoding: 'utf8',
      env: environment(),
      stdio: ['ignore', 'pipe', 'pipe'],
      timeout: 4000,
      maxBuffer: 1024,
    })
    const match = result.status === 0 && /PostgreSQL\) (\d+)\./.exec(result.stdout)
    if (!match) throw new Error('Team requires local PostgreSQL tools. Check ' + name + ' on PATH.')
    versions.add(match[1])
  }
  if (versions.size !== 1)
    throw new Error('Use initdb, postgres and pg_isready from one PostgreSQL installation.')
  return [...versions][0]
}

export function checkLab(team = false) {
  if (typeof process.getuid !== 'function' || process.getuid() === 0)
    throw new Error('Use a regular local account on macOS or Linux.')
  if (Number(process.versions.node.split('.')[0]) < 22) throw new Error('Use Node.js 22 or newer.')
  let tools
  try {
    tools = binaries()
  } catch {
    throw new Error(
      'Missing or invalid private lab programs. Verify the kit or run make protection-build from source.',
    )
  }
  const disk = statfsSync('/tmp', { bigint: true })
  const available = checkCapacity(disk.bavail, disk.bsize)
  const major = team ? checkPostgres() : null
  const { arch } = checkLinuxGuest(tools.collector)
  return { tools, available, arch, major }
}
