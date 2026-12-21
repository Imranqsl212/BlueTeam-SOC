// node tests/agentlab/setup.mjs [directory-containing-linux-amd64-and-linux-arm64]
// Only the installer crosses stdin. Never start an agent or a collector.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { lstatSync, readdirSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { sha256, snapshot, validateInputs } from '../fleetdirect/inputs.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))
const image = 'rust:1.88-slim-bookworm'
const files = [
  'LICENSE',
  'NOTICE',
  'agents.md',
  'bluesoc-agent',
  'bluesoc-endpoint',
  'bluesoc-setup',
  'go.LICENSE',
]

function inputs(base, arch) {
  const folder = join(base, 'linux-' + arch)
  assert(lstatSync(folder).isDirectory())
  assert.deepEqual(readdirSync(folder).sort(), [...files, 'SHA256SUMS'].sort())
  validateInputs(folder, [...files, 'SHA256SUMS'])
  let manifest = ''
  const binaries = {}
  for (const file of files) {
    const b = snapshot(join(folder, file), file.startsWith('bluesoc-') ? 96 << 20 : 1 << 20)
    manifest += sha256(b) + '  ' + file + '\n'
    if (!file.startsWith('bluesoc-')) continue
    assert(
      b.length > 64 &&
        b.readUInt32LE(0) === 0x464c457f &&
        b[4] === 2 &&
        b[5] === 1 &&
        [2, 3].includes(b.readUInt16LE(16)),
    )
    assert.equal(b.readUInt16LE(18), arch === 'arm64' ? 183 : 62, 'wrong Linux architecture')
    binaries[file.slice('bluesoc-'.length)] = b
  }
  assert.equal(
    snapshot(join(folder, 'SHA256SUMS'), 4096).toString(),
    manifest,
    'package checksums do not match',
  )
  const { setup, agent, endpoint } = binaries
  assert(setup.includes('bluesoc/cmd/bluesoc-setup'))
  const embedded = {}
  for (const [name, b] of Object.entries({ agent, endpoint })) {
    const offset = setup.indexOf(b)
    assert(offset > 0, 'missing embedded ' + name)
    embedded[name] = sha256(setup.subarray(offset, offset + b.length))
    assert.equal(embedded[name], sha256(b))
  }
  return { arch, setup, embedded, setupHash: sha256(setup) }
}

function docker(args, input) {
  return execFileSync('docker', ['--context', 'desktop-linux', ...args], {
    input,
    encoding: 'utf8',
    stdio: ['pipe', 'pipe', 'pipe'],
    timeout: 60000,
    maxBuffer: 1 << 20,
  }).trim()
}

const lifecycle = String.raw`
umask 077
test "$(id -u)" = 12000
grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
mkdir fixture
cd fixture
cat > setup
chmod 700 setup
printf '%s  setup\n' "$1" | sha256sum --check --status
old=previous
new=current
printf 'unrelated synthetic state\n' > state
unchanged=$(sha256sum state)
check_pair() {
 test "$(stat -c '%a' "$1")" = 700
 test "$(stat -c '%a' "$1/bluesoc-agent")" = 700
 test "$(stat -c '%a' "$1/bluesoc-endpoint")" = 700
 test "$(stat -c '%a' "$1/bluesoc-agent.manifest.json")" = 600
 sha256sum "$1/bluesoc-agent" "$1/bluesoc-endpoint"
}
reject() {
 if ./setup "$@" > refusal 2>&1; then echo 'Unsafe action unexpectedly succeeded' >&2; exit 1; fi
}
./setup install -dir "$old"
./setup verify -dir "$old"
check_pair "$old"
reject install -dir "$old"
./setup update -from "$old" -dir "$new"
./setup verify -dir "$new"
./setup verify -dir "$old"
check_pair "$new"
check_pair "$old"
printf 'must survive the negative checks\n' > "$new/foreign"
before=$(sha256sum "$new"/*)
reject remove -dir "$new"
reject verify -dir "$new"
reject update -from "$new" -dir rejected
test ! -e rejected
test "$before" = "$(sha256sum "$new"/*)"
rm "$new/foreign"
./setup verify -dir "$new"
./setup remove -dir "$new"
test ! -e "$new"
./setup verify -dir "$old"
./setup remove -dir "$old"
test ! -e "$old"
test "$unchanged" = "$(sha256sum state)"
printf 'isolated-lifecycle-pass\n'
`

function exercise(imageID, imageArch, { arch, setup, embedded, setupHash }) {
  let id
  try {
    id = docker([
      'run',
      '--rm',
      '--detach',
      '--pull',
      'never',
      '--network',
      'none',
      '--user',
      '12000:12000',
      '--cap-drop',
      'ALL',
      '--security-opt',
      'no-new-privileges',
      '--pids-limit',
      '96',
      '--cpus',
      '1',
      '--memory',
      '384m',
      '--memory-swap',
      '384m',
      '--workdir',
      '/tmp',
      '--entrypoint',
      '/bin/sleep',
      imageID,
      '120',
    ])
    assert.match(id, /^[a-f0-9]{64}$/)
    const limits = docker([
      'inspect',
      '--format',
      '{{.HostConfig.NetworkMode}}:{{len .Mounts}}:{{len .NetworkSettings.Ports}}:{{.HostConfig.Privileged}}:{{.Config.User}}:{{.HostConfig.PidMode}}',
      id,
    ])
    assert.match(limits, /^none:0:0:false:12000:12000:(private)?$/)
    const output = docker(
      ['exec', '-i', id, '/bin/sh', '-eu', '-c', lifecycle, 'setup-test', setupHash],
      setup,
    )
    assert(output.endsWith('isolated-lifecycle-pass'))
    const hashes = [
      ...output.matchAll(/^([0-9a-f]{64})  (previous|current)\/bluesoc-(agent|endpoint)$/gm),
    ].map(([, hash, dir, role]) => [dir, role, hash])
    assert.deepEqual(
      hashes,
      ['previous', 'current', 'previous'].flatMap((dir) =>
        ['agent', 'endpoint'].map((role) => [dir, role, embedded[role]]),
      ),
    )
    return {
      platform: 'linux-' + arch,
      execution:
        arch === imageArch
          ? 'same-architecture container'
          : 'translated binary in ' + imageArch + ' container',
      setup_sha256: setupHash,
      verified_payload_sha256: embedded,
      install: 'PASS',
      verify: 'PASS',
      side_by_side_same_bundle: 'PASS',
      foreign_file_preserved: true,
      remove: 'PASS',
      separate_state_unchanged: true,
    }
  } finally {
    if (id && /^[a-f0-9]{64}$/.test(id)) docker(['stop', '--time', '1', id])
  }
}

assert(process.argv.length <= 3, 'Pass one build root or use .work/current-agents')
const source = process.argv[2] || snapshot(join(root, '.work/current-agents'), 512).toString().trim()
assert(source && !source.startsWith('-'))
const base = process.argv[2] ? resolve(source) : resolve(root, source)
assert(lstatSync(base).isDirectory())
const builds = ['arm64', 'amd64'].map((arch) => inputs(base, arch))
assert(
  docker(['context', 'inspect', 'desktop-linux', '--format', '{{.Endpoints.docker.Host}}']).startsWith(
    'unix:///',
  ),
  'local Docker Desktop required',
)
const [imageID, os, imageArch, config] = docker([
  'image',
  'inspect',
  image,
  '--format',
  '{{.Id}}\n{{.Os}}\n{{.Architecture}}\n{{json .Config}}',
]).split(/\r?\n/)
assert.match(imageID, /^sha256:[0-9a-f]{64}$/)
assert(os === 'linux' && ['arm64', 'amd64'].includes(imageArch))
const metadata = JSON.parse(config)
assert(metadata && typeof metadata === 'object' && !Array.isArray(metadata))
assert.deepEqual(metadata.Volumes ?? {}, {}, 'image must not declare mounts')
const results = builds.map((build) => exercise(imageID, imageArch, build))
console.log(
  JSON.stringify(
    {
      status: 'PASS',
      image,
      image_arch: imageArch,
      network: 'none',
      mounts: 0,
      agent_started: false,
      collector_started: false,
      results,
    },
    null,
    2,
  ),
)
