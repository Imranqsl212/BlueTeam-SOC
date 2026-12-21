import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { localProfile } from './local-profile.mjs'

const executable = '/opt/homebrew/Cellar/ollama/0.35.0/libexec/ollama'
const model = 'qwen2.5-coder:1.5b'
const workspace = 'local-heron'
const sample = Buffer.from('Synthetic executable bytes for an offline digest check only.')
const pin = createHash('sha256').update(sample).digest('hex')
const trusted = ['--pin-sha256', pin]

test('static CLI settings stay aligned with the server adapter contract', () => {
  const source = fs.readFileSync(
    new URL('../../internal/providers/adapters/cli.go', import.meta.url),
    'utf8',
  )
  for (const [name, expected] of Object.entries({
    CLIExecutable: executable,
    CLIModel: model,
    CLIOrigin: 'http://127.0.0.1:18434',
  })) {
    const declared = new RegExp('^\\s*' + name + '\\s*=\\s*"([^"]+)"', 'm').exec(source)
    assert.equal(declared?.[1], expected)
  }
})

// In-memory metadata and bytes only. Tests never inspect a real installation,
// invoke an executable or open a socket.
function fixture(change = () => ({})) {
  let offset = 0
  const info = (path) => ({
    uid: process.geteuid(),
    gid: 80,
    mode: path === '/opt/homebrew/Cellar' ? 0o775 : 0o755,
    size: sample.length,
    isFile: () => path === executable,
    isDirectory: () => path !== executable,
    ...change(path),
  })
  return {
    platform: 'darwin',
    files: {
      lstatSync: info,
      openSync(path, flags) {
        assert.equal(path, executable)
        assert.ok(flags & fs.constants.O_NOFOLLOW)
        offset = 0
        return 77
      },
      fstatSync: () => info(executable),
      readSync(fd, buffer) {
        assert.equal(fd, 77)
        const copied = sample.copy(buffer, 0, offset, offset + 11)
        offset += copied
        return copied
      },
      closeSync(fd) {
        assert.equal(fd, 77)
      },
    },
  }
}

function sandbox(t) {
  const dir = fs.mkdtempSync(join(tmpdir(), 'soc-local-profile-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  const file = join(dir, 'local profile.json')
  const params = (mode, ...extra) => ['--file', file, '--workspace', workspace, '--mode', mode, ...extra]
  const run = (action, args, installation = fixture()) => localProfile([action, ...args], installation)
  const read = () => JSON.parse(fs.readFileSync(file, 'utf8')).profiles[0]
  return { dir, file, params, run, read }
}

test('operator help distinguishes an optional offline developer tool from runtime requirements', () => {
  const text = localProfile(['--help'])
  for (const word of [
    'Optional developer tool',
    'without Node',
    '--pin-sha256',
    '0600',
    '-ai-config',
    '-ollama',
    executable,
    model,
    'cloud disabled',
    'Streaming',
  ])
    assert.ok(text.includes(word))
})

test('a new HTTP profile is private, locally bounded, key-free and checked without CLI access', (t) => {
  const { dir, file, params, read } = sandbox(t)
  const args = params('http')
  const noCLI = { platform: 'linux', files: {} }
  assert.match(localProfile(['create', ...args], noCLI), /Created/)
  assert.equal(fs.statSync(file).mode & 0o7777, 0o600)
  assert.equal(fs.statSync(file).nlink, 1)
  assert.deepEqual(read(), {
    workspace,
    local_only: true,
    output_tokens: 4096,
    budget_microusd: 0,
    providers: [
      {
        id: 'ollama-http',
        kind: 'ollama',
        base_url: 'http://127.0.0.1:18434',
        models: [model],
        external: false,
      },
    ],
  })
  assert.match(localProfile(['check', ...args], noCLI), /Verified/)
  const original = fs.readFileSync(file)
  assert.throws(() => localProfile(['create', ...args, '--actor', 'other'], noCLI), /already exists/)
  assert.deepEqual(fs.readFileSync(file), original)
  assert.deepEqual(fs.readdirSync(dir), ['local profile.json'])
})

test('custom port, actor and output allowance must match the operator selection exactly', (t) => {
  const { params, run, read } = sandbox(t)
  const args = params('http', '--port', '11434', '--actor', 'team.heron-1', '--tokens', '288')
  run('create', args)
  const current = read()
  assert.equal(current.actor, 'team.heron-1')
  assert.equal(current.output_tokens, 288)
  assert.equal(current.providers[0].base_url, 'http://127.0.0.1:11434')
  assert.throws(() => run('check', params('http')), /differs/)
  run('check', args)
})

for (const mode of ['cli', 'both'])
  test(mode + ' exports a distinct CLI route with a verified pin only on that route', (t) => {
    const { params, run, read } = sandbox(t)
    const args = params(mode, ...trusted)
    const ok = run('create', args)
    assert(!ok.includes(pin))
    const { providers } = read()
    assert.deepEqual(
      providers.map((p) => p.id),
      mode === 'both' ? ['ollama-http', 'ollama-cli'] : ['ollama-cli'],
    )
    for (const route of providers) {
      assert.equal(route.kind, 'ollama')
      assert.deepEqual(route.models, [model])
      assert.equal(route.base_url, 'http://127.0.0.1:18434')
      assert.equal(route.external, false)
      assert.equal(route.cli_sha256, route.id === 'ollama-cli' ? pin : undefined)
      assert.equal(route.api_key, undefined)
      assert.equal(route.api_key_file, undefined)
    }
    run('check', args)
    assert.throws(
      () =>
        run(
          'check',
          args,
          fixture((p) => (p === executable ? { mode: 0o777 } : {})),
        ),
      /unsafe/,
    )
  })

test('unsafe or unsupported executable layouts, wrong pin and missing binaries fail before publication', (t) => {
  const { params, run, dir } = sandbox(t)
  const args = params('both', ...trusted)
  assert.throws(() => run('create', args, { platform: 'linux', files: {} }), /macOS/)
  assert.throws(() => run('create', args, { platform: 'darwin', files: {} }), /Cannot inspect/)
  assert.throws(() => run('create', params('cli', '--pin-sha256', 'b'.repeat(64))), /does not match/)
  for (const [path, metadata] of [
    [executable, { isFile: () => false }],
    [executable, { uid: process.geteuid() + 1 }],
    [executable, { mode: 0o644 }],
    [executable, { mode: 0o4755 }],
    [executable, { size: 128 * 1024 * 1024 + 1 }],
    [executable, { size: sample.length + 1 }],
    ['/opt/homebrew/Cellar', { gid: 81 }],
    ['/opt/homebrew', { mode: 0o775 }],
    ['/opt', { isDirectory: () => false }],
  ]) {
    assert.throws(() =>
      run(
        'create',
        args,
        fixture((p) => (p === path ? metadata : {})),
      ),
    )
  }
  assert.deepEqual(fs.readdirSync(dir), [])
})

test('arguments cannot introduce credentials, alternate origins, arbitrary CLI paths or ambiguous settings', (t) => {
  const { params, run, dir } = sandbox(t)
  const rejected = [
    params('http', ...trusted),
    params('cli'),
    params('both', '--pin-sha256', 'A'.repeat(64)),
    params('cli', ...trusted, '--port', '11434'),
    params('http', '--mode', 'cli'),
    params('remote'),
    params('http', '--host', 'model.example.invalid'),
    params('http', '--api-key', 'PRIVATE_ARG'),
    params('http', '--model', 'simulator:cloud'),
    params('cli', ...trusted, '--executable', 'PRIVATE_ARG'),
    params('http', '--actor', '../actor'),
    params('http', '--actor', 'broken\nvalue'),
    ...['0', '-1', '001', '65536', '8.1', '8080/v1'].map((v) => params('http', '--port', v)),
    ...['0', '01', '1e4', '3.4', '-1', '9007199254740992'].map((v) => params('http', '--tokens', v)),
  ]
  for (const args of rejected) {
    assert.throws(
      () => run('create', args),
      (error) => !error.message.includes('PRIVATE_ARG'),
    )
  }
  assert.deepEqual(fs.readdirSync(dir), [])
})

test('check refuses aliases, unsafe permissions, duplicate keys, hidden fields and drift without modifying data', (t) => {
  const { dir, file, params, run } = sandbox(t)
  const args = params('http')
  run('create', args)
  const original = fs.readFileSync(file, 'utf8')
  const alias = join(dir, 'alias')
  fs.linkSync(file, alias)
  assert.throws(() => run('check', args), /private regular file/)
  fs.unlinkSync(alias)
  fs.chmodSync(file, 0o640)
  assert.throws(() => run('check', args), /0600/)
  fs.chmodSync(file, 0o600)
  for (const altered of [
    original.replace('127.0.0.1', '127.0.0.2'),
    original.replace('"external": false', '"external": true, "external": false'),
    original.replace('"kind":', '"api_key": "PRIVATE_ARG", "kind":'),
    original + '{}',
    original + ' '.repeat(65536),
  ]) {
    fs.writeFileSync(file, altered)
    assert.throws(() => run('check', args), /differs/)
    assert.equal(fs.readFileSync(file, 'utf8'), altered)
  }
  fs.renameSync(file, alias)
  fs.writeFileSync(alias, original)
  fs.symlinkSync(alias, file)
  assert.throws(() => run('check', args), /Cannot access/)
  assert.throws(() => run('create', args), /already exists/)
  assert.equal(fs.readFileSync(alias, 'utf8'), original)
})
