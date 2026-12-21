import test from 'node:test'
import assert from 'node:assert/strict'
import { failureText, label } from './labels.ts'
import {
  buildSetup,
  catalogSupported,
  connection,
  isLocal,
  keyPathDraft,
  modelChoices,
  offeredKinds,
  profile,
  sensitive,
  setupErrors,
} from './setup-config.ts'

test('manual model choices exclude only proven incompatibilities and never expand the configured list', () => {
  const route = {
    kind: 'vllm',
    external: false,
    models: ['voice', 'unknown-model', 'not-in-page', 'unknown-model'],
    blocked_models: ['voice'],
    catalog: {
      models: [
        { id: 'unknown-model', text_output: 'unknown' },
        { id: 'other', text_output: 'supported' },
      ],
    },
  }
  assert.deepEqual(modelChoices(route), {
    selectable: ['unknown-model', 'not-in-page'],
    blocked: ['voice'],
    autoCheck: true,
  })
  const fixed = { ...route, models: ['voice'] }
  assert.deepEqual(modelChoices(fixed), { selectable: [], blocked: ['voice'], autoCheck: false })
  assert.equal(catalogSupported(fixed), true)
  const refreshed = {
    ...fixed,
    blocked_models: [],
    catalog: { models: [{ id: 'voice', text_output: 'supported' }] },
  }
  assert.deepEqual(modelChoices(refreshed), { selectable: ['voice'], blocked: [], autoCheck: true })
  assert.equal(modelChoices({ ...refreshed, external: true }).autoCheck, false)
  assert.equal(modelChoices({ ...route, catalog_supported: false }).autoCheck, false)
  assert.match(label('models_excluded', false), /text output.*remote processing/)
  assert.match(label('models_excluded', true), /текстовый ответ.*удалённой обработки/)
})

test('dynamic catalogs keep unknown capabilities and filter stale or explicitly unsupported entries', () => {
  const route = {
    kind: 'ollama',
    external: false,
    models: null,
    blocked_models: ['remote-alias'],
    catalog: {
      models: [
        { id: 'remote-alias', text_output: 'supported' },
        { id: 'voice', text_output: 'unsupported' },
        { id: 'lab', text_output: 'unknown' },
        { id: 'legacy' },
      ],
    },
  }
  assert.deepEqual(modelChoices(route), {
    selectable: ['lab', 'legacy'],
    blocked: ['remote-alias', 'voice'],
    autoCheck: true,
  })
  assert.deepEqual(modelChoices({ ...route, models: [] }), modelChoices(route))
  const empty = { kind: 'vllm', external: false, models: [] }
  assert.deepEqual(modelChoices(empty), { selectable: [], blocked: [], autoCheck: true })
  assert.equal(modelChoices({ ...empty, catalog: { models: null } }).autoCheck, true)
  assert.deepEqual(modelChoices({ ...route, models: ['voice'], blocked_models: null }).selectable, [])
})

test('catalog availability follows the redacted capability and preserves fixed model choices', () => {
  const route = { kind: 'bedrock', models: ['lab-model'], catalog_supported: false }
  assert.equal(catalogSupported(route), false)
  assert.deepEqual(route.models, ['lab-model'])
  assert.equal(catalogSupported({ ...route, catalog_supported: true }), true)
  assert.equal(catalogSupported({ kind: 'vertex', catalog_supported: false }), false)
  assert.equal(catalogSupported({ kind: 'vertex' }), false)
  assert.equal(catalogSupported({ kind: 'ollama' }), true)
  assert.equal(catalogSupported({ kind: 'ollama', catalog_supported: false }), false)
  assert.match(failureText('noDiscovery', false), /no model catalog.*synthetic test/)
  assert.match(failureText('noDiscovery', true), /каталогу.*синтетического теста/)
})

const workspace = 'atlas-lab'
const kinds = ['ollama', 'lmstudio', 'llamacpp', 'vllm', 'openai', 'custom', 'gemini', 'litellm']
const local = () => ({ ...profile(kinds), privacy: 'local' })
const remote = () => ({
  ...profile(kinds),
  privacy: 'external',
  budget: '0,200001',
  providers: [
    {
      ...connection('custom'),
      base: 'https://models.example.invalid/v1',
      models: 'cove-2, ridge/7\nvale',
      region: 'lab-2',
      maxCost: '0.000001',
      file: '/etc/blue-soc/keys/lab',
      responses: true,
    },
  ],
})
function exported(...drafts) {
  const result = buildSetup(workspace, kinds, drafts)
  assert.equal(result.issue, undefined)
  return JSON.parse(result.json).profiles
}
function blocked(code, ...drafts) {
  const result = buildSetup(workspace, kinds, drafts)
  assert.equal(result.json, '')
  assert.equal(result.issue.code, code)
  assert.ok(setupErrors[code].every(Boolean))
}

test('No AI is the default and omits all dormant model, key, token and budget fields', () => {
  assert.deepEqual(exported(profile([])), [{ workspace, disabled: true }])
  const disabled = { ...remote(), privacy: 'off', actor: 'hidden' }
  assert.deepEqual(exported(disabled), [{ workspace, disabled: true }])
  assert.deepEqual(exported(local(), { ...disabled, scope: 'personal', actor: 'lab.north' })[1], {
    workspace,
    actor: 'lab.north',
    disabled: true,
  })
  assert.equal(buildSetup(' ', kinds, [disabled]).issue.code, 'workspace')
})

test('personal profiles cannot override a disabled or local-only workspace in either order', () => {
  const personal = { ...remote(), scope: 'personal', actor: 'lab.west-1' }
  blocked('privacy', personal, local())
  blocked('disabled', profile(kinds), personal)
  blocked('owner', local(), local())
  blocked('owner', personal, personal)
  for (const actor of ['', 'a/b', 'guest@lab', '-lead', 'a'.repeat(129)])
    blocked('actor', { ...personal, actor })
  const profiles = exported(remote(), { ...personal, privacy: 'local', providers: local().providers })
  assert.equal(profiles[1].actor, 'lab.west-1')
  assert.equal(profiles[1].budget_microusd, 0)
  assert.equal(profiles[1].local_only, true)
})

test('server kinds are intersected with supported local adapters and repeated IDs stay unique', () => {
  assert.deepEqual(offeredKinds([...kinds, 'unknown', 'ollama'], 'local'), kinds.slice(0, 4))
  assert.deepEqual(offeredKinds([...kinds, 'unknown'], 'external'), kinds)
  const draft = local()
  draft.providers.push(connection('ollama', draft.providers))
  draft.providers.push({
    ...connection('lmstudio'),
    base: 'https://[::1]:8080/v1',
    catalog: 'fixed',
    models: 'cove, ridge/two',
  })
  const [config] = exported(draft)
  assert.deepEqual(config, {
    workspace,
    local_only: true,
    budget_microusd: 0,
    output_tokens: 4096,
    providers: [
      { id: 'ollama', kind: 'ollama', base_url: 'http://127.0.0.1:11434', models: [], external: false },
      {
        id: 'ollama-2',
        kind: 'ollama',
        base_url: 'http://127.0.0.1:11434',
        models: [],
        external: false,
      },
      {
        id: 'lmstudio',
        kind: 'lmstudio',
        base_url: 'https://[::1]:8080/v1',
        models: ['cove', 'ridge/two'],
        external: false,
      },
    ],
  })
  draft.providers[1].id = 'ollama'
  const result = buildSetup(workspace, kinds, [draft])
  assert.deepEqual(result.issue, { code: 'id', profile: 0, provider: 1 })
  blocked('kind', { ...local(), providers: [connection('litellm')] })
  blocked('kind', { ...local(), providers: [{ ...connection('ollama'), responses: true }] })
  blocked('kind', { ...remote(), providers: [connection('vertex')] })
})

test('loopback proxies stay external and require an explicit allowlist, region and budget', () => {
  const draft = remote()
  const proxy = { ...connection('litellm'), region: 'local-gateway', maxCost: '0.20' }
  assert.equal(isLocal(proxy), false)
  blocked('models', { ...draft, providers: [proxy] })
  blocked('region', { ...draft, providers: [{ ...proxy, models: 'north', region: '' }] })
  draft.providers.push({ ...proxy, models: 'north' }, connection('ollama'))
  const [config] = exported(draft)
  assert.deepEqual(
    config.providers.map((p) => p.external),
    [true, true, false],
  )
  assert.equal(config.providers[1].max_cost_microusd, 200000)
  assert.equal(config.providers[2].max_cost_microusd, undefined)
  assert.deepEqual(config.providers[2].models, [])
  const remoteOllama = { ...connection('ollama'), base: 'https://inference.example.invalid' }
  blocked('local', { ...local(), providers: [remoteOllama] })
  blocked('models', { ...remote(), providers: [remoteOllama] })
})

test('URLs must be canonical, credential-free and explicitly scoped', () => {
  const draft = remote()
  const invalid = new URL('https://models.example.invalid/v1')
  invalid.username = 'example'
  const userOnly = invalid.href
  invalid.password = 'fixture-only'
  for (const base of [
    'http://models.example.invalid',
    'http://127.1:7000',
    'http://127.0.0.1',
    'https://[::1]',
    'http://127.0.0.1:00',
    'http://127.0.0.1:65536',
    'http://[::1]:07',
    'https://localhost:11434',
    userOnly,
    invalid.href,
    'https://lab.invalid/a/../b',
    'https://lab.invalid/%2e',
    'https://lab.invalid/v1?x=1',
    'https://lab.invalid/#ref',
    'https://lab.invalid//v1',
    'https://10.0.0.2',
  ]) {
    draft.providers[0].base = base
    blocked('url', draft)
  }
})

test('only a key file reference can cross the export boundary', () => {
  const draft = remote()
  draft.providers[0].api_key = 'synthetic-inline'
  draft.providers[0].cli_sha256 = 'unrecognized'
  const [config] = exported(draft)
  assert.deepEqual(config.providers, [
    {
      kind: 'custom',
      id: 'custom',
      base_url: 'https://models.example.invalid/v1',
      models: ['cove-2', 'ridge/7', 'vale'],
      responses: true,
      api_key_file: '/etc/blue-soc/keys/lab',
      external: true,
      region: 'lab-2',
      max_cost_microusd: 1,
    },
  ])
  for (const file of [
    'key',
    '~/key',
    '/tmp/../key',
    '/tmp//key',
    '/tmp/',
    '/tmp/./key',
    '/tmp/\nkey',
    '/keys/sk-synthetic-fixture',
  ]) {
    draft.providers[0].file = file
    blocked('file', draft)
  }
  for (const text of [
    'sk-synthetic-fixture',
    'Bearer simulated',
    'api_key=simulated',
    'https://token@example.invalid',
  ]) {
    assert.ok(sensitive(text))
  }
})

test('limits retain whole microdollars and reject precision loss and unspendable profiles', () => {
  const draft = remote()
  const [config] = exported(draft)
  assert.equal(config.budget_microusd, 200001)
  assert.equal(config.providers[0].max_cost_microusd, 1)
  for (const budget of ['', '0', '0.0000001', '1e3', '-1', '9999999999', '1,000.00'])
    blocked('money', { ...draft, budget })
  for (const tokens of ['', '0', '-1', '1.4', '3e4', '9007199254740992'])
    blocked('tokens', { ...draft, tokens })
  draft.providers[0].maxCost = '0.200002'
  blocked('money', draft)
})

test('drive-rooted key references round-trip as file names and partial paths cannot be exported', () => {
  const draft = remote()
  for (const file of [
    'C:\\BlueSOC\\keys\\provider.key',
    'd:\\AI Service\\ключи\\провайдер',
    'E:/BlueSOC/keys/local',
    'D:\\keys\\.private',
    'F:\\hosts\\computing\\concurrent.key',
    '/etc/blue-soc/keys/provider',
  ]) {
    for (let end = 0; end <= file.length; end++) {
      assert.equal(keyPathDraft(file.slice(0, end)), true)
    }
    draft.providers[0].file = file
    const [config] = exported(draft)
    assert.equal(config.providers[0].api_key_file, file)
    assert.equal(config.providers[0].api_key, undefined)
  }
  for (const file of ['C', 'C:', 'C:\\', 'D:/', 'D:\\keys\\']) {
    assert.equal(keyPathDraft(file), true)
    draft.providers[0].file = file
    blocked('file', draft)
  }
  for (const input of ['relative', 'D:file', '\\\\host\\key', '//host/key', 'sk-synthetic-fixture']) {
    assert.equal(keyPathDraft(input), false)
  }
})

test('network, device, stream and ambiguous Windows paths never reach JSON', () => {
  const draft = remote()
  for (const file of [
    '\\\\host\\share\\secret',
    '//host/share/key',
    '\\\\?\\C:\\keys\\provider',
    '\\\\.\\PhysicalDrive0',
    '\\keys\\relative',
    'D:relative',
    '1:\\invalid',
    'file:///D:/keys/provider',
    'D:\\keys\\file:secret',
    'D:\\keys\\file::$DATA',
    'D:\\keys\\..\\key',
    'D:/keys/./key',
    'D:\\\\keys\\key',
    'D:/folder\\key',
    'D:\\keys.\\key',
    'D:\\keys \\key',
    'D:\\keys\\key.',
    'D:\\keys\\key ',
    'D:\\keys\\NUL.txt',
    'D:\\keys\\con .file',
    'D:\\aux\\local',
    'D:\\keys\\CoNin$',
    'D:\\keys\\lPt9.secret',
    'D:\\keys\\COM¹.txt',
    'D:\\keys\\' + 'x'.repeat(256),
    'D:\\keys\\key\u0000',
    'D:\\keys\\key\u202e',
    'D:\\keys\\sk-synthetic-fixture',
    'D:\\keys\\token=simulation',
    ...Array.from('?*#<>"|', (char) => 'D:\\keys\\k' + char + 'ey'),
  ]) {
    draft.providers[0].file = file
    blocked('file', draft)
  }
})

test('provider-specific model rules agree with the Go ValidModelFor fixtures', () => {
  for (const [kind, models, accepted] of [
    ['ollama', 'registry.ollama.ai/library/delta:latest', true],
    ['ollama', 'delta:4b-cloud', false],
    ['ollama', 'registry.ollama.ai/library/delta-cloud:latest', false],
    ['ollama', 'lab/delta@Cloud:stable', false],
    ['ollama', 'lab/delta:CLOUD', false],
    ['ollama', 'registry.lab:443/lab/delta-CLOUD:4b', false],
    ['ollama', 'private-cloud/delta:4b', true],
    ['ollama', 'registry.lab:443/library/delta:4b', true],
    ['ollama', 'delta:latest, lab/remote@Cloud:stable', false],
    ['gemini', 'models/delta', false],
    ['gemini', 'delta:streamGenerateContent', false],
    ['gemini', 'delta-2.1', true],
    ['openrouter', 'lab/delta:free', true],
    ['custom', 'team/delta:latest', true],
    ['custom', 'team/delta-cloud:latest', true],
  ]) {
    const c = { ...connection(kind), catalog: 'fixed', models, region: 'test', maxCost: '0.01' }
    if (!c.base) c.base = 'https://models.example.invalid/v1'
    const draft = { ...remote(), providers: [c] }
    const result = buildSetup(workspace, [kind], [draft])
    if (accepted) {
      assert.equal(result.issue, undefined)
      assert.deepEqual(JSON.parse(result.json).profiles[0].providers[0].models, [models])
    } else {
      assert.deepEqual(result.issue, { code: 'models', profile: 0, provider: 0 })
      assert.equal(result.json, '')
    }
  }
})

test('all advertised HTTP adapters keep their routing, static model and protocol constraints', () => {
  const supported = [
    'ollama',
    'lmstudio',
    'llamacpp',
    'vllm',
    'openai',
    'openrouter',
    'anthropic',
    'gemini',
    'deepseek',
    'litellm',
    'custom',
    'qwen',
    'mistral',
    'xai',
    'groq',
    'azure',
    'bedrock',
    'vertex',
  ]
  const localAdapters = supported.slice(0, 4)
  assert.deepEqual(offeredKinds([...supported, 'unknown'], 'external'), supported)
  assert.deepEqual(offeredKinds(supported, 'local'), localAdapters)
  for (const kind of supported) {
    const c = { ...connection(kind), catalog: 'fixed', models: 'lab-2', region: 'lab', maxCost: '0.01' }
    if (!c.base) c.base = 'https://tenant.example.invalid/v1'
    const draft = { ...remote(), providers: [c] }
    const serialize = () => buildSetup(workspace, supported, [draft])
    const result = serialize()
    assert.equal(result.issue, undefined, kind)
    const [item] = JSON.parse(result.json).profiles[0].providers
    assert.equal(item.external, !localAdapters.includes(kind))
    assert.deepEqual(item.models, ['lab-2'])
    assert.equal(item.responses === true, kind === 'xai')
    c.responses = true
    if (['openai', 'custom', 'azure', 'xai'].includes(kind)) {
      assert.equal(JSON.parse(serialize().json).profiles[0].providers[0].responses, true)
    } else {
      assert.equal(serialize().issue.code, 'kind')
    }
    c.responses = false
    c.models = ''
    c.catalog = 'dynamic'
    if (!localAdapters.includes(kind)) assert.equal(serialize().issue.code, 'models')
    else assert.deepEqual(JSON.parse(serialize().json).profiles[0].providers[0].models, [])
  }
})

test('fixed catalogs reject ambiguous, unsupported or excessive model selections', () => {
  const item = { ...connection('ollama'), catalog: 'fixed' }
  const draft = { ...local(), providers: [item] }
  for (const models of [
    '',
    'north,north',
    'north:cloud',
    'north-cloud',
    'north@cloud',
    '../x',
    'x//y',
    'x/',
    'a'.repeat(257),
    'sk-synthetic-fixture',
    Array.from({ length: 101 }, (_, n) => 'm' + n).join(','),
  ]) {
    item.models = models
    blocked('models', draft)
  }
  item.models = Array.from({ length: 100 }, (_, n) => 'm' + n).join(',')
  assert.equal(exported(draft)[0].providers[0].models.length, 100)
  const other = remote()
  Object.assign(other.providers[0], { kind: 'gemini', responses: false, models: 'models/north' })
  blocked('models', other)
})

test('profile and connection limits and the 64 KiB byte cap are enforced before export', () => {
  blocked('count')
  blocked('count', ...Array(129).fill(local()))
  blocked('count', { ...local(), providers: [] })
  blocked('count', { ...local(), providers: Array(33).fill(connection('ollama')) })
  const item = { ...connection('ollama'), file: '/keys/' + 'б'.repeat(1800) }
  const draft = {
    ...local(),
    providers: Array.from({ length: 20 }, (_, n) => ({ ...item, id: 'lab-' + n })),
  }
  blocked('size', draft)
})
