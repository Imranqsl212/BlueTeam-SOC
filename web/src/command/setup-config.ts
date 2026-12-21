// Drafts stay in memory. The serializer explicitly lists every permitted
// wire field, including the file reference. It never exports an inline key.
export type Connection = {
  kind: string
  id: string
  base: string
  catalog: 'dynamic' | 'fixed'
  models: string
  file: string
  region: string
  maxCost: string
  responses: boolean
}
export type Profile = {
  scope: 'workspace' | 'personal'
  actor: string
  privacy: 'off' | 'local' | 'external'
  tokens: string
  budget: string
  providers: Connection[]
}

// These are defaults for the API roots accepted by the Go adapters. A
// tenant- or region-specific deployment must supply its own root.
const endpoints = new Map([
  ['ollama', 'http://127.0.0.1:11434'],
  ['lmstudio', 'http://127.0.0.1:1234/v1'],
  ['llamacpp', 'http://127.0.0.1:8080/v1'],
  ['vllm', 'http://127.0.0.1:8000/v1'],
  ['openai', 'https://api.openai.com/v1'],
  ['openrouter', 'https://openrouter.ai/api/v1'],
  ['anthropic', 'https://api.anthropic.com/v1'],
  ['gemini', 'https://generativelanguage.googleapis.com/v1beta'],
  ['deepseek', 'https://api.deepseek.com'],
  ['litellm', 'http://127.0.0.1:4000/v1'],
  ['mistral', 'https://api.mistral.ai/v1'],
  ['xai', 'https://api.x.ai/v1'],
  ['groq', 'https://api.groq.com/openai/v1'],
  ['qwen', ''],
  ['custom', ''],
  ['azure', ''],
  ['bedrock', ''],
  ['vertex', ''],
])
export const localKinds = ['ollama', 'lmstudio', 'llamacpp', 'vllm']
export const responseKinds = ['openai', 'custom', 'azure', 'xai']

// The server knows the private API root. Older servers supplied only the
// provider kind, which is enough to rule out discovery for Vertex.
export function catalogSupported(service: { kind: string; catalog_supported?: boolean }) {
  return service.catalog_supported ?? service.kind !== 'vertex'
}

// A configured list stays authoritative even if discovery excludes every ID.
// Missing metadata is not a rejection, and a catalog is only a bounded view.
export function modelChoices(service: {
  kind: string
  external: boolean
  catalog_supported?: boolean
  models: string[] | null
  blocked_models?: string[] | null
  catalog?: { models: { id: string; text_output?: string }[] | null }
}) {
  const entries = service.catalog?.models || []
  const blocked = new Set(service.blocked_models)
  for (const model of entries) {
    if (model.text_output === 'unsupported') blocked.add(model.id)
  }
  const fixed = service.models?.length ? service.models : undefined
  const candidates = fixed || entries.map((model) => model.id)
  const selectable = [...new Set(candidates)].filter((id) => !blocked.has(id))
  return {
    selectable,
    blocked: [...blocked],
    // A dynamic catalog may acquire new IDs. A fully blocked fixed list
    // can be checked again explicitly with Test connection.
    autoCheck: !service.external && catalogSupported(service) && (!fixed || selectable.length > 0),
  }
}

export function offeredKinds(kinds: string[], privacy: Profile['privacy']) {
  return [...new Set(kinds)].filter(
    (k) => endpoints.has(k) && (privacy === 'external' || localKinds.includes(k)),
  )
}

export function connection(kind: string, existing: Connection[] = []): Connection {
  let id = kind
  for (let n = 2; existing.some((c) => c.id === id); n++) id = kind + '-' + n
  return {
    kind,
    id,
    base: endpoints.get(kind) ?? '',
    catalog: localKinds.includes(kind) ? 'dynamic' : 'fixed',
    models: '',
    file: '',
    region: '',
    maxCost: '',
    responses: kind === 'xai',
  }
}

export function profile(kinds: string[], personal = false): Profile {
  return {
    scope: personal ? 'personal' : 'workspace',
    actor: '',
    privacy: 'off',
    tokens: '4096',
    budget: '',
    providers: [connection(offeredKinds(kinds, 'local')[0] ?? offeredKinds(kinds, 'external')[0] ?? '')],
  }
}

export function sensitive(value: string) {
  return (
    /(?:^|[^a-z0-9])(?:sk-(?:proj-|ant-|or-)?[\w-]{10,}|AIza[\w-]{20,}|gsk_[\w-]{12,}|xai-[\w-]{12,}|bearer\s+\S+|(?:api[_-]?key|token)\s*[:=])/i.test(
      value,
    ) ||
    /:\/\/[^/]*@/.test(value) ||
    /-----BEGIN .*KEY-----/.test(value)
  )
}

const label = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,44}$/
const domain = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/

// Validate the original spelling before URL normalization. In particular a
// numeric alias of the loopback address must not become an approved origin.
function origin(raw: string): 'local' | 'remote' | undefined {
  const parts =
    /^(https?):\/\/(\[::1\]|[a-z0-9.-]+)(?::([1-9]\d{0,4}))?((?:\/[a-zA-Z0-9._~-]+)*)\/?$/.exec(raw)
  if (!parts || raw.length > 1024 || sensitive(raw)) return
  const [, scheme, host, port, path] = parts
  if (Number(port) > 65535 || path.split('/').some((s) => s === '.' || s === '..')) return
  if (host === '127.0.0.1' || host === '[::1]') return port ? 'local' : undefined
  if (
    scheme === 'https' &&
    host.length <= 253 &&
    domain.test(host) &&
    !/\.(?:local|localhost|internal)$/.test(host)
  )
    return 'remote'
}

export function isLocal(c: Connection) {
  return localKinds.includes(c.kind) && origin(c.base) === 'local'
}

// Parse decimal currency without binary rounding, in whole microdollars.
function micros(raw: string) {
  const m = /^(\d{1,10})(?:[.,](\d{1,6}))?$/.exec(raw)
  if (!m) return 0
  const n = Number(m[1] + (m[2] || '').padEnd(6, '0'))
  return Number.isSafeInteger(n) ? n : 0
}

// Match adapters.cloudTag. Only the final component names the model. A
// registry port or a namespace ending in "-cloud" is not itself a model tag.
function cloudTag(id: string) {
  const name = id.slice(id.lastIndexOf('/') + 1).toLowerCase()
  const base = name.split(':', 1)[0]
  return /[:@-]cloud$/.test(name) || /[@-]cloud$/.test(base)
}

function validModel(kind: string, id: string) {
  return (
    /^[a-zA-Z0-9_-][a-zA-Z0-9_.:/@+~-]{0,255}$/.test(id) &&
    !id.includes('..') &&
    !id.includes('//') &&
    !id.endsWith('/') &&
    !sensitive(id) &&
    !(kind === 'gemini' && /[/:]/.test(id)) &&
    !(kind === 'ollama' && cloudTag(id))
  )
}

// An incomplete drive prefix is editable but can never be exported.
export function keyPathDraft(value: string) {
  return value === '' || /^\/(?!\/)/.test(value) || /^[a-z](?::(?:[\\/]|$)|$)/i.test(value)
}

const reservedDevice = /^(?:aux|con|conin\$|conout\$|clock\$|prn|nul|(?:com|lpt)[0-9¹²³])$/i

// Validate a server path as written. Browser-side syntax checks cannot
// establish whether a drive is local or whether a file's ACL is private.
function keyFilePath(value: string) {
  if (
    !keyPathDraft(value) ||
    value.length > 4096 ||
    value.trim() !== value ||
    /[\p{Cc}\p{Cs}\u202a-\u202e\u2066-\u2069?#]/u.test(value) ||
    sensitive(value)
  )
    return false
  const drive = /^[a-z]:([\\/])/i.exec(value)
  if (!drive && (!value.startsWith('/') || value.includes('\\'))) return false
  return value
    .slice(drive ? 3 : 1)
    .split(drive?.[1] ?? '/')
    .every((part) => {
      if (!part || part === '.' || part === '..') return false
      if (!drive) return true
      return (
        part.length <= 255 &&
        part.trim() === part &&
        !part.endsWith('.') &&
        !/[<>:"/\\|*]/.test(part) &&
        !reservedDevice.test(part.split('.', 1)[0].trimEnd())
      )
    })
}

export const setupErrors = {
  workspace: ['Select an existing workspace.', 'Выберите существующее пространство.'],
  owner: [
    'Use one shared profile and at most one profile per user.',
    'Допустимы один общий профиль и один профиль на пользователя.',
  ],
  actor: [
    'Enter the server user ID using letters A–Z, digits, dots, dashes or underscores.',
    'Укажите ID пользователя на сервере. Допустимы латиница, цифры, точки, дефисы и подчёркивания.',
  ],
  disabled: [
    'No AI in the shared profile disables personal connections too.',
    'Отключение ИИ в общем профиле запрещает и личные подключения.',
  ],
  privacy: [
    'The shared profile allows only local connections.',
    'Общий профиль разрешает только локальные подключения.',
  ],
  tokens: ['Enter a positive whole token limit.', 'Укажите целый положительный лимит токенов.'],
  count: [
    'Use 1–32 connections per active profile and up to 128 profiles.',
    'Укажите 1–32 подключения на активный профиль и не более 128 профилей.',
  ],
  kind: [
    'Select an adapter allowed by this privacy setting.',
    'Выберите адаптер, разрешённый настройками приватности.',
  ],
  id: [
    'Use a unique ID of 1–45 letters A–Z, digits, dashes or underscores, starting with a letter or digit.',
    'Укажите уникальный ID из 1–45 латинских букв, цифр, дефисов и подчёркиваний. Начните с буквы или цифры.',
  ],
  url: [
    'Use 127.0.0.1 or [::1] with a port, or a public HTTPS API root for external tests. Remove credentials and query parameters.',
    'Укажите 127.0.0.1 или [::1] с портом, для внешних тестов — публичный HTTPS-адрес API. Уберите учётные данные и параметры запроса.',
  ],
  local: [
    'Use a loopback endpoint with an explicit port for local inference.',
    'Для локальной модели укажите адрес обратной петли с портом.',
  ],
  models: [
    'List 1–100 distinct, supported model IDs separated by commas or new lines.',
    'Укажите 1–100 уникальных допустимых ID моделей через запятую или с новой строки.',
  ],
  file: [
    'Enter an absolute server file path. Use a local drive on Windows. Remove relative segments, device names and credentials.',
    'Укажите абсолютный путь на сервере. В Windows используйте локальный диск. Уберите относительные сегменты, имена устройств и секреты.',
  ],
  region: [
    'Enter a region ID of up to 45 letters A–Z, digits, dashes or underscores.',
    'Укажите ID региона до 45 символов из латинских букв, цифр, дефисов и подчёркиваний.',
  ],
  money: [
    'Enter positive USD limits with up to six decimal places. The per-call limit must fit the budget.',
    'Укажите положительные суммы в USD с точностью до шести знаков. Лимит запроса должен укладываться в бюджет.',
  ],
  size: [
    'The file exceeds 64 KiB. Reduce the number of profiles or models.',
    'Файл больше 64 КиБ. Уменьшите число профилей или моделей.',
  ],
  secret: [
    'Never enter keys here. Use only the server file path.',
    'Не вводите ключи. Укажите только путь к файлу на сервере.',
  ],
}

type Issue = { code: keyof typeof setupErrors; profile?: number; provider?: number }
type Export = { json: string; issue?: Issue }
const invalid = (code: Issue['code'], profile?: number, provider?: number): Export => ({
  json: '',
  issue: { code, profile, provider },
})

export function buildSetup(workspace: string, kinds: string[], drafts: Profile[]): Export {
  if (!workspace.trim() || workspace.trim() !== workspace || sensitive(workspace))
    return invalid('workspace')
  if (!drafts.length || drafts.length > 128) return invalid('count')
  const shared = drafts.find((d) => d.scope === 'workspace')
  const actors = new Set<string>()
  const profiles = []
  for (const [i, d] of drafts.entries()) {
    const actor = d.scope === 'personal' ? d.actor : ''
    if (
      d.scope === 'personal' &&
      (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(actor) || sensitive(actor))
    )
      return invalid('actor', i)
    if (actors.has(actor)) return invalid('owner', i)
    actors.add(actor)
    const owner = { workspace, ...(actor ? { actor } : {}) }
    if (d.privacy === 'off') {
      profiles.push({ ...owner, disabled: true })
      continue
    }
    if (shared?.privacy === 'off') return invalid('disabled', i)
    if (shared?.privacy === 'local' && d.privacy === 'external') return invalid('privacy', i)
    const tokens = Number(d.tokens)
    if (!/^[1-9]\d*$/.test(d.tokens) || !Number.isSafeInteger(tokens)) return invalid('tokens', i)
    if (!d.providers.length || d.providers.length > 32) return invalid('count', i)
    const providers = []
    const names = new Set<string>()
    const budget = d.privacy === 'external' ? micros(d.budget) : 0
    if (d.privacy === 'external' && d.budget && !budget) return invalid('money', i)
    for (const [j, c] of d.providers.entries()) {
      if (
        !offeredKinds(kinds, d.privacy).includes(c.kind) ||
        (c.responses && !responseKinds.includes(c.kind))
      )
        return invalid('kind', i, j)
      if (!label.test(c.id) || names.has(c.id) || sensitive(c.id)) return invalid('id', i, j)
      names.add(c.id)
      if (!origin(c.base)) return invalid('url', i, j)
      const external = !isLocal(c)
      if (external && d.privacy !== 'external') return invalid('local', i, j)
      const dynamic = !external && c.catalog === 'dynamic'
      const models = dynamic
        ? []
        : c.models
            .split(/[,\n]/)
            .map((m) => m.trim())
            .filter(Boolean)
      if (
        (!models.length && !dynamic) ||
        models.length > 100 ||
        new Set(models).size !== models.length ||
        models.some((m) => !validModel(c.kind, m))
      )
        return invalid('models', i, j)
      if (c.file && !keyFilePath(c.file)) return invalid('file', i, j)
      if (external && (!label.test(c.region) || sensitive(c.region))) return invalid('region', i, j)
      const price = external ? micros(c.maxCost) : 0
      if (external && (!price || price > budget)) return invalid('money', i, j)
      providers.push({
        id: c.id,
        kind: c.kind,
        base_url: c.base,
        models,
        external,
        ...(c.responses || c.kind === 'xai' ? { responses: true } : {}),
        ...(c.file ? { api_key_file: c.file } : {}),
        ...(external ? { region: c.region, max_cost_microusd: price } : {}),
      })
    }
    profiles.push({
      ...owner,
      local_only: d.privacy === 'local',
      output_tokens: tokens,
      budget_microusd: budget,
      providers,
    })
  }
  const json = JSON.stringify({ profiles }, null, 2) + '\n'
  return new TextEncoder().encode(json).length > 65536 ? invalid('size') : { json }
}
