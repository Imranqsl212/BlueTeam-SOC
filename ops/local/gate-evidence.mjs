// Run on a public, clean checkout after make candidate-sbom. This records
// observations for a reviewer. It never grants acceptance or changes a gate.
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { lstatSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { release } from 'node:os'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../..', import.meta.url))
const digest = (bytes) => 'sha256:' + createHash('sha256').update(bytes).digest('hex')

// Inspect in memory, never extract into a workspace. The checksum alone does
// not establish that the archive contains the checkout's reviewed file bytes.
const check = String.raw`
import gzip, hashlib, io, json, os, stat, subprocess, tarfile
def git(*args):
    return subprocess.check_output(['git', *args])
def require(ok):
    if not ok:
        raise ValueError()
def regular(path, limit):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as f:
        s = os.fstat(f.fileno())
        require(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and 0 < s.st_size <= limit)
        data = f.read(limit+1)
        require(len(data)==s.st_size)
        return data
require(not git('status','--porcelain','--untracked-files=normal'))
head = git('rev-parse','--verify','HEAD').strip()
require(stat.S_ISDIR(os.lstat('release').st_mode))
path = 'release/blue-soc-source.tar.gz'
archive = regular(path, 64<<20)
sha = hashlib.sha256(archive).hexdigest()
require(regular(path+'.sha256', 1024) == (sha+'  '+path+'\n').encode())
entries = {}
for line in git('ls-tree','-rz',head).split(b'\0')[:-1]:
    info, name = line.split(b'\t',1)
    mode, kind, oid = info.split()
    require(mode in (b'100644',b'100755') and kind==b'blob')
    entries[os.fsdecode(name)] = (int(mode,8) & 0o777,oid.decode())
require('SOURCE_REVISION' not in entries)
entries['SOURCE_REVISION'] = (0o644,None)
with gzip.GzipFile(fileobj=io.BytesIO(archive)) as stream:
    data = stream.read((128<<20)+1)
require(len(data)<=128<<20 and len(data)%512==0)
with tarfile.open(fileobj=io.BytesIO(data),mode='r:') as t:
    for item in t:
        mode, oid = entries.pop(item.name)
        require(item.type==tarfile.REGTYPE and item.mode == mode and 0<=item.size<=32<<20)
        require(not item.pax_headers and item.offset_data == item.offset+512)
        body = t.extractfile(item).read()
        if oid is None:
            require(body==head+b'\n')
        else:
            blob = b'blob '+str(len(body)).encode()+b'\0'+body
            require(hashlib.new('sha1' if len(oid)==40 else 'sha256',blob).hexdigest()==oid)
    require(not entries and len(data)-t.offset>=1024 and not any(data[t.offset:]))
print(json.dumps({'candidate_digest':'sha256:'+sha, 'source_revision':head.decode()}))
`

export function candidate(cwd) {
  return JSON.parse(
    execFileSync('python3', ['-I', '-B', '-c', check], {
      cwd,
      stdio: ['ignore', 'pipe', 'ignore'],
      timeout: 30000,
    }),
  )
}

const profiles = new Map([
  ['archive', ['node tests/distribution/public-export.mjs', /"result":"PASS"/]],
  [
    'playbooks',
    [
      'go test -count=1 -v -run TestAssist|TestLocalSimulation ./internal/app',
      /--- PASS: TestAssistSimulationCrashRecovery\b/,
    ],
  ],
  [
    'access',
    [
      'go test -count=1 -v -run ^TestWorkspaceRouteAdmission$ ./internal/app',
      /--- PASS: TestWorkspaceRouteAdmission\b/,
    ],
  ],
  [
    'providers',
    [
      'go test -count=1 -p 2 -v ./internal/providers/catalog ./internal/providers/router',
      /--- PASS: TestIndependentCatalogHasNoDefaultNetworkOrInferenceSideEffects\b/,
    ],
  ],
  [
    'investigation',
    [
      'go test -count=1 -v -run TestInvestigation|TestPortableCaseAPI .',
      /--- PASS: TestPortableCaseAPI\b/,
    ],
  ],
  [
    'adapters',
    ['go test -count=1 -p 2 -v ./internal/providers/adapters', /--- PASS: TestPoolStreamLocalOllama\b/],
  ],
  [
    'ollama-cli',
    [
      'go test -p 1 -count=1 -v -timeout 100s -run ^TestFleetLocalOllama$ ./internal/analyst',
      /--- PASS: TestFleetLocalOllama\/cli\b/,
    ],
  ],
  [
    'local-model',
    ['go test -count=1 -v -run ^TestLiveOllama$ ./internal/localmodel', /--- PASS: TestLiveOllama\b/],
  ],
  ['verify', ['make verify', /Offline pair review passed/]],
  [
    'verify-team',
    [
      'make verify-team',
      /an analyst submits a shop monitor and a second reviewer controls future matches/,
    ],
  ],
  ['verify-profiles', ['make verify-profiles', /--- PASS: TestHeldOutLocalModel\b/]],
  ['verify-team-fleet', ['make verify-team-fleet', /^PASS \{/m]],
  ['team-fleet', ['node tests/browser/team-fleet.mjs', /^PASS \{/m]],
  ['verify-fleet-recovery', ['make verify-fleet-recovery', /"status":\s*"PASS"/]],
  ['integrity', ['node tests/release/hygiene.mjs', /"status":\s*"PASS"/]],
  [
    'demo',
    ['node ops/local/smoke.mjs', /Extracted release serves its embedded client, 8 events and 3 alerts/],
  ],
  ['first-run', ['node tests/browser/first-run.mjs bin/bluesoc', /missed e06, restore, restart/]],
  ['journey', ['node tests/browser/journey.mjs', /PASS Chromium/]],
  ['rules', ['node tests/rules/check.mjs bin/bluesoc', /PASS\s+Two local suites/]],
  ['bench', ['make bench', /"Events":100000,/]],
  ['team-load-probe', ['make team-load-probe', /"all_criteria_status":\s*"PASS"/]],
  ['hundred-soak', ['make verify-team-hundred-soak', /"users":100,/]],
  ['hundred', ['make verify-team-hundred', /"users":100,/]],
  ['protection', ['make verify-protection', /"cleaned":\s*true/]],
  ['protection-full', ['make verify-protection-full', /"cleaned":\s*true/]],
  [
    'held-out',
    [
      'go test -count=1 -v -run ^TestHeldOutLocalModel$ ./tests/evaluation',
      /--- PASS: TestHeldOutLocalModel\b/,
    ],
  ],
])

function numbers(record, keys) {
  if (!keys.every((key) => Number.isFinite(record?.[key]) && record[key] >= 0)) throw new Error()
  return Object.fromEntries(keys.map((key) => [key, record[key]]))
}

// Do not carry arbitrary JSON keys, strings or raw reports into a receipt.
function measurements(name, output) {
  if (name === 'hundred' || name === 'hundred-soak') {
    const row = JSON.parse(output.trimEnd().split('\n').at(-1))
    if (
      row.status !== 'PASS' ||
      row.users !== 100 ||
      row.workspaces !== 10 ||
      row.errors !== 0 ||
      row.concurrent_ms < (name === 'hundred-soak' ? 600000 : 30000) ||
      row.frames !== 10000 ||
      !/^[0-9a-f]{64}$/.test(row.server_sha256)
    )
      throw new Error()
    const metrics = {}
    for (const key of [
      'state',
      'stream_replay',
      'edit',
      'conflict',
      'session',
      'events',
      'events/detail',
      'history',
      'lite_read',
      'team_read',
      'peer_read',
      'lite_unchanged',
    ]) {
      metrics[key] = numbers(row.metrics[key], ['n', 'p50_ms', 'p95_ms', 'max_ms'])
      const { n, p50_ms, p95_ms, max_ms } = metrics[key]
      if (!Number.isSafeInteger(n) || n <= 0 || p50_ms > p95_ms || p95_ms > max_ms) throw new Error()
    }
    return {
      ...numbers(row, ['users', 'workspaces', 'frames', 'concurrent_ms', 'errors', 'total_ms']),
      server_sha256: row.server_sha256,
      latency: metrics,
    }
  }
  if (name === 'bench') {
    const rows = output
      .split('\n')
      .filter((line) => line.startsWith('{"Events":'))
      .map((line) => JSON.parse(line))
    if (
      rows.length !== 2 ||
      rows[0].Events !== 10000 ||
      rows[1].Events !== 100000 ||
      rows.some((row) => row.Failure !== '' || row.Accepted !== row.Events || row.Queries !== 100)
    )
      throw new Error()
    return rows.map((row) =>
      numbers(row, [
        'Events',
        'Workspaces',
        'RowsPerSecond',
        'Queries',
        'P50MS',
        'P95MS',
        'DatabaseBytes',
      ]),
    )
  }
  if (name === 'held-out') {
    const counts = output.match(
      /correct=(\d+)\/(\d+) request_errors=0 invalid_answers=0 citations_valid=(\d+) cited=(\d+) expected=(\d+) gap_abstentions=(\d+)\/(\d+) contrast=(\d+)\/(\d+) unsupported=0 unsupported_transfer=0\b/,
    )
    if (!counts || counts.slice(1).join(',') !== '24,24,48,48,48,6,6,1,1') throw new Error()
    return { correct: 24, citations: 48, abstentions: 6, unsupported: 0 }
  }
}

// Retain only counts and digests. A test can print a local path, credential,
// model prompt or customer record even on success. Never mirror its output.
export function observe(name, result) {
  const [command, marker] = profiles.get(name)
  const stdout = result.stdout || Buffer.alloc(0)
  const stderr = result.stderr || Buffer.alloc(0)
  const output = stdout.toString()
  const lines = (output + '\n' + stderr.toString()).split(/\r?\n/)
  const skipped = lines.filter((line) =>
    /^\s*(SKIP\b|--- SKIP:|# SKIP\b)|# SKIP\b|(?:^|\s)(?:skipped|todo|cancelled)\s+[1-9]|\bskipped=[1-9]|\[no tests to run\]|^testing: warning: no tests to run|\(cached\)$|"(?:status|result)":\s*"(?:SKIP(?:PED)?|BLOCKED|NOT_RUN|INCOMPLETE)"/i.test(
      line,
    ),
  ).length
  let observed = marker.test(output)
  if (name === 'ollama-cli') observed &&= /--- PASS: TestFleetLocalOllama\/sleep\b/.test(output)
  let metrics
  if (observed) {
    try {
      metrics = measurements(name, output)
    } catch {
      observed = false
    }
  }
  const failed =
    result.error ||
    result.status !== 0 ||
    result.signal ||
    lines.some((line) =>
      /^\s*(--- FAIL:|FAIL\b|not ok\b|(?:ℹ |# )fail [1-9])|"(?:status|all_criteria_status)":\s*"FAIL"/.test(
        line,
      ),
    )
  return {
    command: command.replace(/-run (\S+)/, "-run '$1'"),
    metrics,
    outcome: failed ? 'FAILED' : skipped || !observed ? 'INCOMPLETE' : 'COMPLETED',
    exit_code: result.status ?? null,
    expected_output_seen: observed,
    skip_or_cache_lines: skipped,
    stdout_digest: digest(stdout),
    stderr_digest: digest(stderr),
  }
}

function environment() {
  const env = {
    ...process.env,
    LC_ALL: 'C',
    LANG: 'C',
    LC_CTYPE: 'C',
    GOFLAGS: '-count=1 -v',
    GOPROXY: 'off',
    GOTOOLCHAIN: 'local',
    GOWORK: 'off',
  }
  for (const key of [
    'MAKEFLAGS',
    'MFLAGS',
    'MAKEFILES',
    'GNUMAKEFLAGS',
    'MAKEOVERRIDES',
    'CORE_ONLY',
    'TEAMLOAD_DRIVER',
    'NODE_OPTIONS',
    'NODE_TEST_CONTEXT',
  ])
    delete env[key]
  return env
}

// Linked worktrees nested inside another checkout can stamp the outer Git
// revision into Go binaries. Refuse that mismatch even on a green browser run.
function program(revision, env) {
  const path = resolve(root, 'bin/bluesoc')
  const info = lstatSync(path)
  if (!info.isFile() || info.size > 128 << 20) throw new Error()
  const build = JSON.parse(
    execFileSync('go', ['version', '-m', '-json', path], {
      cwd: root,
      env,
      stdio: ['ignore', 'pipe', 'ignore'],
    }),
  )
  const settings = Object.fromEntries(build.Settings.map(({ Key, Value }) => [Key, Value]))
  if (
    build.Path !== 'bluesoc' ||
    settings['vcs.revision'] !== revision ||
    settings['vcs.modified'] !== 'false' ||
    settings['-trimpath'] !== 'true'
  )
    throw new Error()
  return digest(readFileSync(path))
}

function capture(name) {
  const env = environment()
  const before = candidate(root)
  const dir = privateDirectory()
  const prebuilt = ['first-run', 'rules', 'journey', 'team-fleet'].includes(name)
  const binary = prebuilt ? program(before.source_revision, env) : undefined
  const [command] = profiles.get(name)
  const [tool, ...args] = command.split(' ')
  if (tool === 'make' && env.GOCACHE) {
    // Command-line variable overrides are inherited by recursive Makefiles.
    const cache = realpathSync(env.GOCACHE)
    if (!/^\/[A-Za-z0-9_./-]+$/.test(cache)) throw new Error()
    args.push('GOCACHE=' + cache)
  }
  const start = Date.now()
  const child = spawnSync(tool === 'node' ? process.execPath : tool, args, {
    cwd: root,
    env,
    stdio: ['ignore', 'pipe', 'pipe'],
    maxBuffer: 32 << 20,
  })
  const observation = observe(name, child)
  const end = Date.now()
  const after = candidate(root)
  if (
    before.source_revision !== after.source_revision ||
    before.candidate_digest !== after.candidate_digest
  )
    throw new Error()
  if (prebuilt && binary !== program(after.source_revision, env)) throw new Error()
  if (
    observation.outcome === 'COMPLETED' &&
    (name === 'hundred' || name === 'hundred-soak') &&
    'sha256:' + observation.metrics.server_sha256 !== program(after.source_revision, env)
  )
    throw new Error()
  const receipt = {
    binary_digest: binary,
    schema_version: 1,
    profile: name,
    ...before,
    environment: [process.platform, process.arch, release(), process.version].join(' '),
    started_at_utc: new Date(start).toISOString(),
    checked_at_utc: new Date(end).toISOString(),
    elapsed_ms: end - start,
    ...observation,
  }
  privateDirectory()
  const file = name + '-' + randomUUID() + '.json'
  writeFileSync(resolve(dir, file), JSON.stringify(receipt, null, 2) + '\n', { flag: 'wx', mode: 0o600 })
  console.log(JSON.stringify({ file, ...receipt }))
  return { COMPLETED: 0, FAILED: 1, INCOMPLETE: 3 }[observation.outcome]
}

function privateDirectory() {
  const dir = resolve(root, '.work/evidence')
  for (const entry of [resolve(root, '.work'), dir]) {
    try {
      mkdirSync(entry, { mode: 0o700 })
    } catch (error) {
      if (error.code !== 'EEXIST') throw error
    }
    const stat = lstatSync(entry)
    if (
      !stat.isDirectory() ||
      stat.uid !== process.getuid() ||
      stat.mode & (entry === dir ? 0o077 : 0o022)
    )
      throw new Error()
  }
  return dir
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2)
  if (args.length !== 1 || !profiles.has(args[0])) {
    console.error('Usage: node ops/local/gate-evidence.mjs <' + [...profiles.keys()].join('|') + '>')
    process.exitCode = 2
  } else {
    try {
      process.exitCode = capture(args[0])
    } catch {
      console.error(
        'No receipt. Check the clean public checkout, frozen source archive, checksum, program revision, tools and private evidence directory.',
      )
      process.exitCode = 2
    }
  }
}
