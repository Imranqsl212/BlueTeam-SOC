import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import {
  cpSync,
  mkdtempSync,
  mkdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { after, test } from 'node:test'
import { fileURLToPath } from 'node:url'

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const scratch = mkdtempSync(path.join(os.tmpdir(), 'bluesoc-release-check-'))
const binary = path.join(scratch, 'release-check')
const sentinel = 'PRIVATE_EVIDENCE_SENTINEL_SHOULD_NOT_PRINT'
const revision = 'revision-qa-1'
const digest = 'a'.repeat(64)
const maxOutputBytes = 2 * 1024 * 1024

after(() => rmSync(scratch, { recursive: true, force: true }))

test('the documentation check distinguishes a workspace from longer path components', () => {
  const root = path.join(realpathSync(scratch), 'work')
  const script = path.join(root, 'tests/release/docs-links.mjs')
  mkdirSync(path.dirname(script), { recursive: true })
  cpSync(path.join(repository, 'tests/release/docs-links.mjs'), script)
  function check(text, exit) {
    writeFileSync(path.join(root, 'README.md'), text)
    const run = spawnSync(process.execPath, [script], { cwd: root, encoding: 'utf8', timeout: 10_000 })
    assert.equal(run.status, exit, run.stderr)
    return JSON.parse(run.stdout)
  }
  const examples = [root + 'flows/verify.yml', root + 'spaces/current', root + 'load.go']
  assert.equal(check(examples.join('\n'), 0).status, 'PASS')
  const leaked = check([...examples, root + '/docs', '(' + root + ')', root].join('\n'), 1)
  assert.equal(leaked.errors, 3)
  assert.deepEqual(
    leaked.issues.map((issue) => issue.line),
    [4, 5, 6],
  )
  for (const issue of leaked.issues) {
    assert.equal(issue.code, 'absolute_developer_path')
    assert.equal(issue.target, '<current-workspace>')
  }
})

const build = spawnSync('go', ['build', '-trimpath', '-o', binary, './cmd/release-check'], {
  cwd: repository,
  encoding: 'utf8',
  timeout: 60_000,
  maxBuffer: maxOutputBytes,
  env: {
    ...process.env,
    GOCACHE: path.join(repository, '.work/go-cache'),
    GOPROXY: 'off',
    GOSUMDB: 'off',
    GOTOOLCHAIN: 'local',
  },
})
assert.equal(build.status, 0, `release-check build failed: ${build.stderr}`)

function gateID(number) {
  return `G${String(number).padStart(2, '0')}`
}

function gate(number, status, checkedAt) {
  const id = gateID(number)
  if (status !== 'PASS') {
    return {
      gate_id: id,
      target: `Synthetic black-box target ${id}`,
      status,
      source_revision: null,
      candidate_digest: null,
      environment: null,
      command: null,
      observed: null,
      evidence_paths: [],
      checked_at_utc: null,
      limitation: 'Awaiting independent execution.',
    }
  }
  return {
    gate_id: id,
    target: `Synthetic black-box target ${id}`,
    status,
    source_revision: revision,
    candidate_digest: `sha256:${digest}`,
    environment: 'isolated temporary black-box test',
    command: 'release-check synthetic fixture',
    observed: 'Synthetic evidence accepted for CLI contract verification.',
    evidence_paths: [`evidence/${id}.json`],
    checked_at_utc: checkedAt,
    limitation: 'Synthetic CLI contract evidence only.',
  }
}

function fixture({
  coreStatus = 'PASS',
  scopeStatus = 'NOT_RUN',
  checkedAt = new Date().toISOString(),
} = {}) {
  const root = mkdtempSync(path.join(scratch, 'fixture-'))
  const evidence = path.join(root, 'evidence')
  mkdirSync(evidence, { mode: 0o700 })
  const gates = []
  for (let number = 1; number <= 25; number += 1) {
    const status = number <= 15 ? coreStatus : scopeStatus
    gates.push(gate(number, status, checkedAt))
    if (status === 'PASS') {
      writeFileSync(path.join(evidence, `${gateID(number)}.json`), `${sentinel}\n`, {
        mode: 0o600,
      })
    }
  }
  const register = path.join(root, 'gates.json')
  writeFileSync(register, JSON.stringify({ gates }, null, 2) + '\n', { mode: 0o600 })
  return { root, evidence, gates, register }
}

function save(candidate) {
  const envelope = { gates: candidate.gates }
  if (Object.hasOwn(candidate, 'requiredScopeGates')) {
    envelope.required_scope_gates = candidate.requiredScopeGates
  }
  writeFileSync(candidate.register, JSON.stringify(envelope, null, 2) + '\n', {
    mode: 0o600,
  })
}

function passScope(candidate, number, checkedAt = new Date().toISOString()) {
  candidate.gates[number - 1] = gate(number, 'PASS', checkedAt)
  writeFileSync(path.join(candidate.evidence, `${gateID(number)}.json`), `${sentinel}\n`, {
    mode: 0o600,
  })
}

function run(candidate, extra = []) {
  const result = spawnSync(binary, ['-file', candidate.register, '-root', candidate.root, ...extra], {
    cwd: repository,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: maxOutputBytes,
  })
  assert.equal(result.signal, null, `release-check terminated by ${result.signal}`)
  assert(!result.stdout.includes(sentinel), 'release-check exposed private evidence content on stdout')
  assert(!result.stderr.includes(sentinel), 'release-check exposed private evidence content on stderr')
  return result
}

function parsed(result) {
  assert(result.stdout.trim(), `expected JSON stdout, stderr=${result.stderr}`)
  return JSON.parse(result.stdout)
}

test('complete G01-G15 evidence is ready while unadvertised G16-G25 scopes remain unresolved', () => {
  const candidate = fixture()
  const result = run(candidate, ['-source-revision', revision, '-max-age', '168h'])
  assert.equal(result.status, 0, result.stderr)
  assert.equal(result.stderr, '')
  assert.deepEqual(parsed(result), {
    valid: true,
    ready: true,
    total: 25,
    passed: 15,
    core_unresolved: [],
    scope_unresolved: Array.from({ length: 10 }, (_, index) => gateID(index + 16)),
    stale: [],
  })
})

test('an unresolved core gate is valid evidence but exits 1 and never counts as PASS', () => {
  const candidate = fixture()
  candidate.gates[2] = gate(3, 'BLOCKED', new Date().toISOString())
  save(candidate)
  const result = run(candidate)
  assert.equal(result.status, 1, result.stderr)
  const report = parsed(result)
  assert.equal(report.ready, false)
  assert.equal(report.passed, 14)
  assert.deepEqual(report.core_unresolved, ['G03'])
})

test('advertised scope gates block readiness until their exact evidence passes', () => {
  const candidate = fixture()
  candidate.requiredScopeGates = ['G16', 'G20']
  save(candidate)

  let result = run(candidate)
  assert.equal(result.status, 1, result.stderr)
  let report = parsed(result)
  assert.equal(report.ready, false)
  assert.deepEqual(report.core_unresolved, [])
  assert(report.scope_unresolved.includes('G16'))
  assert(report.scope_unresolved.includes('G20'))

  passScope(candidate, 16)
  passScope(candidate, 20)
  save(candidate)
  result = run(candidate)
  assert.equal(result.status, 0, result.stderr)
  report = parsed(result)
  assert.equal(report.ready, true)
  assert.equal(report.passed, 17)
  assert(!report.scope_unresolved.includes('G16'))
  assert(!report.scope_unresolved.includes('G20'))
})

test('duplicate, core and unknown advertised scope gate IDs exit 2', () => {
  const cases = [
    { name: 'duplicate', ids: ['G16', 'G16'], message: /duplicate required scope gate/ },
    { name: 'core', ids: ['G15'], message: /scope gate must be G16-G25/ },
    { name: 'unknown', ids: ['G26'], message: /unknown required scope gate/ },
  ]
  for (const item of cases) {
    const candidate = fixture()
    candidate.requiredScopeGates = item.ids
    save(candidate)
    const result = run(candidate)
    assert.equal(result.status, 2, `${item.name}: ${result.stderr}`)
    assert.equal(result.stdout, '', `${item.name} unexpectedly emitted a result`)
    assert.match(result.stderr, item.message, item.name)
  }
})

test('advertised scope gate field must be a string array when present', () => {
  for (const value of [null, 'G16', { gate: 'G16' }]) {
    const candidate = fixture()
    candidate.requiredScopeGates = value
    save(candidate)
    const result = run(candidate)
    assert.equal(result.status, 2, `value=${JSON.stringify(value)}: ${result.stderr}`)
    assert.equal(result.stdout, '')
    assert.match(result.stderr, /required_scope_gates|array of strings/)
  }
})

test('the preview cannot drop a shipped capability from the release criteria', () => {
  const { required_scope_gates: required } = JSON.parse(
    readFileSync(path.join(repository, 'docs/release-gates.json'), 'utf8'),
  )
  // Platforms, inputs, inference, CLI, Team, simulation, evaluation and the local API.
  const advertised = ['G16', 'G17', 'G18', 'G19', 'G20', 'G21', 'G22', 'G24']
  for (const id of advertised) assert(required.includes(id), `${id} must block release until verified`)

  const candidate = fixture()
  candidate.requiredScopeGates = required
  for (const id of required) passScope(candidate, Number(id.slice(1)))
  save(candidate)
  assert.equal(run(candidate).status, 0)
  for (const id of advertised) {
    const index = Number(id.slice(1)) - 1
    const verified = candidate.gates[index]
    candidate.gates[index] = gate(index + 1, 'BLOCKED')
    save(candidate)
    const result = run(candidate)
    assert.equal(result.status, 1, id)
    assert.equal(parsed(result).ready, false, id)
    candidate.gates[index] = verified
  }
})

test('the repository register is complete but intentionally unresolved', () => {
  const root = mkdtempSync(path.join(scratch, 'repository-register-'))
  const register = path.join(root, 'release-gates.json')
  cpSync(path.join(repository, 'docs/release-gates.json'), register)
  const result = run({ root, register })
  assert.equal(result.status, 1, result.stderr)
  const report = parsed(result)
  assert.equal(report.valid, true)
  assert.equal(report.ready, false)
  assert.equal(report.total, 25)
  assert(report.core_unresolved.length > 0)
})

test('stale PASS evidence exits 1 rather than becoming malformed evidence', () => {
  const stale = new Date(Date.now() - 8 * 24 * 60 * 60 * 1000).toISOString()
  const candidate = fixture({ checkedAt: stale })
  const result = run(candidate, ['-max-age', '168h'])
  assert.equal(result.status, 1, result.stderr)
  const report = parsed(result)
  assert.equal(report.valid, true)
  assert.equal(report.ready, false)
  assert.deepEqual(
    report.stale,
    Array.from({ length: 15 }, (_, index) => gateID(index + 1)),
  )
})

test('malformed, missing, duplicate and skipped gates exit 2', () => {
  const cases = [
    {
      name: 'missing gate',
      edit(candidate) {
        candidate.gates.pop()
      },
    },
    {
      name: 'duplicate gate id',
      edit(candidate) {
        candidate.gates[1].gate_id = 'G01'
      },
    },
    {
      name: 'skipped status',
      edit(candidate) {
        candidate.gates[0].status = 'SKIPPED'
      },
    },
    {
      name: 'unsafe evidence path',
      edit(candidate) {
        candidate.gates[0].evidence_paths = ['../private.json']
      },
    },
  ]
  for (const item of cases) {
    const candidate = fixture()
    item.edit(candidate)
    save(candidate)
    const result = run(candidate)
    assert.equal(result.status, 2, `${item.name}: ${result.stderr}`)
    assert.equal(result.stdout, '', `${item.name} unexpectedly emitted a result`)
    assert.match(result.stderr, /^invalid gate register:/, item.name)
  }
})

test('missing, empty and symlink evidence exit 2', () => {
  const cases = [
    {
      name: 'missing',
      edit(candidate) {
        rmSync(path.join(candidate.evidence, 'G01.json'))
      },
    },
    {
      name: 'empty',
      edit(candidate) {
        writeFileSync(path.join(candidate.evidence, 'G01.json'), '', { mode: 0o600 })
      },
    },
    {
      name: 'symlink',
      edit(candidate) {
        const evidencePath = path.join(candidate.evidence, 'G01.json')
        const target = path.join(candidate.root, 'outside.json')
        writeFileSync(target, `${sentinel}\n`, { mode: 0o600 })
        rmSync(evidencePath)
        symlinkSync(target, evidencePath)
      },
    },
  ]
  for (const item of cases) {
    const candidate = fixture()
    item.edit(candidate)
    const result = run(candidate)
    assert.equal(result.status, 2, `${item.name}: ${result.stderr}`)
    assert.equal(result.stdout, '', `${item.name} unexpectedly emitted a result`)
  }
})

test('contradictory and explicitly mismatched source revisions exit 2', () => {
  const contradictory = fixture()
  contradictory.gates[4].source_revision = 'revision-qa-2'
  save(contradictory)
  let result = run(contradictory)
  assert.equal(result.status, 2, result.stderr)
  assert.match(result.stderr, /source_revision contradicts/)

  const expectedMismatch = fixture()
  result = run(expectedMismatch, ['-source-revision', 'different-revision'])
  assert.equal(result.status, 2, result.stderr)
  assert.match(result.stderr, /does not match expected revision/)
})

test('invalid and contradictory candidate digests exit 2', () => {
  const invalid = fixture()
  invalid.gates[0].candidate_digest = 'SHA256:not-a-digest'
  save(invalid)
  let result = run(invalid)
  assert.equal(result.status, 2, result.stderr)
  assert.equal(result.stdout, '')
  assert.match(result.stderr, /candidate_digest must be sha256/)

  const contradictory = fixture()
  contradictory.gates[1].candidate_digest = `sha256:${'b'.repeat(64)}`
  save(contradictory)
  result = run(contradictory)
  assert.equal(result.status, 2, result.stderr)
  assert.equal(result.stdout, '')
  assert.match(result.stderr, /candidate_digest contradicts/)
})

test('invalid JSON and duplicate JSON keys exit 2', () => {
  for (const contents of ['{', '{"gates":[],"gates":[]}']) {
    const root = mkdtempSync(path.join(scratch, 'invalid-json-'))
    const register = path.join(root, 'gates.json')
    writeFileSync(register, contents, { mode: 0o600 })
    const result = run({ root, register })
    assert.equal(result.status, 2, result.stderr)
    assert.equal(result.stdout, '')
    assert.match(result.stderr, /^invalid gate register:/)
  }
})

test('negative max age and a missing required file flag exit 2', () => {
  const candidate = fixture()
  let result = run(candidate, ['-max-age', '-1s'])
  assert.equal(result.status, 2)
  assert.match(result.stderr, /cannot be negative/)

  result = spawnSync(binary, [], {
    cwd: repository,
    encoding: 'utf8',
    timeout: 15_000,
    maxBuffer: maxOutputBytes,
  })
  assert.equal(result.status, 2)
  assert.match(result.stderr, /provide -file PATH\.json/)
})

test('the black-box fixture never embeds repository-private evidence', () => {
  const source = readFileSync(new URL(import.meta.url), 'utf8')
  assert(!source.includes(['BEGIN', 'PRIVATE', 'KEY'].join(' ')))
  assert(!source.includes(['', 'Users', ''].join('/')))
  assert(!source.includes(['', 'home', ''].join('/')))
})
