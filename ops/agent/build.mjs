// Build an offline, native setup program from two already-built, trusted
// Blue SOC binaries. This helper never starts the agent or collector.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  closeSync,
  constants,
  fstatSync,
  lstatSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'

const root = fileURLToPath(new URL('../../', import.meta.url))
const digest = (bytes) => createHash('sha256').update(bytes).digest('hex')

function snapshot(file) {
  const input = lstatSync(file)
  assert(
    input.isFile() && input.nlink === 1 && input.size >= 256 && input.size <= 64 << 20,
    'Use two regular binaries of at most 64 MiB without links',
  )
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const current = fstatSync(fd)
    assert(
      current.dev === input.dev && current.ino === input.ino && current.size === input.size,
      'Build input was replaced',
    )
    const bytes = Buffer.alloc(input.size)
    for (let offset = 0; offset < bytes.length; ) {
      const read = readSync(fd, bytes, offset, bytes.length - offset)
      assert(read > 0, 'Truncated build input')
      offset += read
    }
    assert.equal(fstatSync(fd).size, input.size, 'Build input changed size')
    return bytes
  } finally {
    closeSync(fd)
  }
}

// Reject wrong architecture or product swaps before bundling. These checks
// catch mistakes, they do not establish the provenance of unsigned inputs.
function validate(bytes, os, arch, role) {
  const x64 = arch === 'amd64'
  const wrong = 'Wrong executable type or architecture for ' + role
  if (os === 'linux') {
    assert(
      bytes.readUInt32LE() === 0x464c457f &&
        bytes[4] === 2 &&
        bytes[5] === 1 &&
        [2, 3].includes(bytes.readUInt16LE(16)) &&
        bytes.readUInt16LE(18) === (x64 ? 62 : 183),
      wrong,
    )
  } else if (os === 'darwin') {
    assert(
      bytes.readUInt32LE() === 0xfeedfacf &&
        bytes.readUInt32LE(4) === (x64 ? 0x01000007 : 0x0100000c) &&
        bytes.readUInt32LE(12) === 2,
      wrong,
    )
  } else {
    const offset = bytes.readUInt32LE(0x3c)
    assert(
      bytes.readUInt16LE() === 0x5a4d &&
        offset + 26 <= bytes.length &&
        bytes.readUInt32LE(offset) === 0x4550 &&
        bytes.readUInt16LE(offset + 4) === (x64 ? 0x8664 : 0xaa64) &&
        bytes.readUInt16LE(offset + 24) === 0x20b &&
        (bytes.readUInt16LE(offset + 22) & 0x2002) === 2,
      wrong,
    )
  }
  if (role !== 'setup') assert(!bytes.includes('bluesoc/cmd/bluesoc-setup'), 'Do not nest installers')
  if (role === 'endpoint' && os !== 'windows') {
    assert(
      bytes.includes('--device-id') &&
        bytes.includes('--process-scope') &&
        !bytes.includes('bluesoc/cmd/bluesoc-agent'),
      'Expected the Rust endpoint',
    )
  } else {
    assert(bytes.includes('bluesoc/cmd/bluesoc-' + role), 'Expected the Blue SOC ' + role)
  }
}

function build() {
  const options = Object.fromEntries(
    ['os', 'arch', 'agent', 'endpoint', 'out'].map((name) => [name, { type: 'string' }]),
  )
  const { values, tokens } = parseArgs({ options, tokens: true })
  const { os, arch, out } = values
  assert(
    tokens.length === 5 &&
      Object.keys(values).length === 5 &&
      ['darwin', 'windows', 'linux'].includes(os) &&
      ['arm64', 'amd64'].includes(arch) &&
      values.agent &&
      values.endpoint &&
      out,
    'Use --os darwin|windows|linux --arch amd64|arm64 --agent FILE --endpoint FILE --out NEW_FILE',
  )
  assert(!lstatSync(out, { throwIfNoEntry: false }), 'Choose a fresh setup output path')
  const files = { agent: snapshot(values.agent), endpoint: snapshot(values.endpoint) }
  for (const [role, bytes] of Object.entries(files)) validate(bytes, os, arch, role)
  const stage = mkdtempSync(join(tmpdir(), 'bluesoc-setup-'))
  try {
    const Replace = {}
    for (const [role, bytes] of Object.entries(files)) {
      const asset = join(stage, role)
      writeFileSync(asset, bytes, { flag: 'wx', mode: 0o600 })
      Replace[resolve(root, 'cmd/bluesoc-setup/payload-' + role)] = asset
    }
    const overlay = join(stage, 'overlay.json')
    writeFileSync(overlay, JSON.stringify({ Replace }), { flag: 'wx', mode: 0o600 })
    const result = join(stage, 'bluesoc-setup' + (os === 'windows' ? '.exe' : ''))
    const linker =
      '-s -w -X main.agentSHA=' + digest(files.agent) + ' -X main.endpointSHA=' + digest(files.endpoint)
    execFileSync(
      'go',
      [
        'build',
        '-mod=readonly',
        '-trimpath',
        '-buildvcs=false',
        '-tags=bluesoc_bundle',
        '-overlay',
        overlay,
        '-ldflags',
        linker,
        '-o',
        result,
        './cmd/bluesoc-setup',
      ],
      {
        cwd: root,
        env: {
          ...process.env,
          GOOS: os,
          GOARCH: arch,
          CGO_ENABLED: '0',
          GOPROXY: 'off',
          GOSUMDB: 'off',
          GOTOOLCHAIN: 'local',
          GOWORK: 'off',
          GOFLAGS: '',
        },
        stdio: 'inherit',
      },
    )
    const setup = readFileSync(result)
    validate(setup, os, arch, 'setup')
    assert(
      setup.includes(files.agent) && setup.includes(files.endpoint),
      'Both input files must be embedded unchanged',
    )
    writeFileSync(out, setup, { flag: 'wx', mode: 0o700 })
    console.log(
      JSON.stringify({
        os,
        arch,
        setup_sha256: digest(setup),
        agent_sha256: digest(files.agent),
        endpoint_sha256: digest(files.endpoint),
      }),
    )
  } finally {
    rmSync(stage, { recursive: true, force: true })
  }
}

build()
