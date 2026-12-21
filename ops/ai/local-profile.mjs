// Optional developer tool. The installed Blue SOC binary only consumes JSON.
import { createHash } from 'node:crypto'
import fs, { constants as flags } from 'node:fs'
import { dirname, join } from 'node:path'
import { parseArgs } from 'node:util'

const executable = '/opt/homebrew/Cellar/ollama/0.35.0/libexec/ollama'
const model = 'qwen2.5-coder:1.5b'
const port = '18434'
const help = `Blue SOC local Ollama profiles
Optional developer tool for POSIX and Node 22.18+. The Blue SOC binary runs without Node.

node ops/ai/local-profile.mjs create|check --file FILE --workspace ID --mode http|cli|both
    [--actor USER_ID] [--tokens 4096] [--port 18434] [--pin-sha256 HEX]

Run as the service owner. Use an existing workspace ID and an existing private directory.
Omit --actor for a shared workspace profile. A personal profile applies to its named account.
Create writes one new 0600 file and refuses to replace any path. Check uses the same options
and requires the exact generated file, including formatting. It never edits a profile.
An investigation reserves up to 96 output tokens per model call. Limits reset on restart.

HTTP uses http://127.0.0.1:18434 and permits an explicit local port. CLI and both require
macOS, port 18434 and a trusted independent SHA-256 pin for this exact executable
/opt/homebrew/Cellar/ollama/0.35.0/libexec/ollama
CLI supports bounded JSON requests only. Streaming needs the HTTP route.
Both routes use qwen2.5-coder:1.5b. Neither permits a key, remote endpoint or cloud model.
Use a trusted local Ollama service with cloud disabled and the model already installed.

Example for a single workspace
node ops/ai/local-profile.mjs create --file ./ai.json --workspace demo-third-export --mode http
node ops/ai/local-profile.mjs check --file ./ai.json --workspace demo-third-export --mode http

Example for two separate routes with an operator-approved digest
node ops/ai/local-profile.mjs create --file ./routes.json --workspace demo-third-export --mode both --pin-sha256 "$APPROVED_OLLAMA_SHA256"

Retain any other profiles separately. Restart Blue SOC with -ai-config ./ai.json and remove
-ollama. The server checks that the workspace exists and verifies the CLI build identity.
Test connection checks the catalog. Select a route explicitly to run an investigation.
This tool never starts a process, contacts the service, downloads a model or checks inference.`

class ProfileError extends Error {}
function requireProfile(ok, message) {
  if (!ok) throw new ProfileError(message)
}

function options(argv) {
  const [action, ...args] = argv
  requireProfile(
    action === 'create' || action === 'check',
    'Choose create or check. Use --help for options.',
  )
  let parsed
  try {
    const names = ['file', 'workspace', 'mode', 'actor', 'tokens', 'port', 'pin-sha256']
    parsed = parseArgs({
      args,
      strict: true,
      allowPositionals: false,
      options: Object.fromEntries(names.map((name) => [name, { type: 'string', multiple: true }])),
    })
  } catch {
    throw new ProfileError('Invalid arguments. Use --help for the supported options.')
  }
  const params = Object.create(null)
  for (const [name, values] of Object.entries(parsed.values)) {
    requireProfile(
      values.length === 1 && values[0] && !/[\x00-\x1f\x7f]/.test(values[0]),
      'Use each option once with a nonempty value.',
    )
    params[name] = values[0]
  }
  requireProfile(params.file, 'Supply --file in a private directory.')
  const id = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/
  requireProfile(
    id.test(params.workspace ?? '') && (!params.actor || id.test(params.actor)),
    'Check the workspace and optional server user ID.',
  )
  requireProfile(['http', 'cli', 'both'].includes(params.mode), 'Use --mode http, cli or both.')
  const tokens = params.tokens ?? '4096'
  requireProfile(
    /^[1-9]\d*$/.test(tokens) && Number.isSafeInteger(Number(tokens)),
    'Use a positive whole output token limit.',
  )
  const localPort = params.port ?? port
  requireProfile(
    /^[1-9]\d{0,4}$/.test(localPort) && Number(localPort) <= 65535,
    'Use a decimal loopback port from 1 to 65535.',
  )
  const pin = params['pin-sha256']
  if (params.mode === 'http') {
    requireProfile(pin === undefined, 'HTTP profiles do not accept a CLI pin.')
  } else {
    requireProfile(localPort === port, 'The restricted CLI requires port 18434.')
    requireProfile(
      /^[a-f0-9]{64}$/.test(pin ?? ''),
      'Supply a trusted lowercase SHA-256 pin for the approved CLI.',
    )
  }
  return {
    action,
    file: params.file,
    workspace: params.workspace,
    actor: params.actor,
    mode: params.mode,
    tokens: Number(tokens),
    localPort,
    pin,
  }
}

// Match the server's fixed macOS layout. Never discover an executable on PATH
// or adopt a digest from the same unverified installation as its trust pin.
function verifyCLI(pin, { platform, files }) {
  requireProfile(platform === 'darwin', 'The restricted CLI is available only on macOS.')
  const unsafe = 'The approved CLI installation or its ownership is unsafe.'
  const limit = 128 * 1024 * 1024
  for (let path = executable; ; path = dirname(path)) {
    const st = files.lstatSync(path)
    const cellar = path === '/opt/homebrew/Cellar' && st.gid === 80
    requireProfile(
      (st.uid === 0 || st.uid === process.geteuid()) &&
        !(st.mode & 0o6002) &&
        (!(st.mode & 0o020) || cellar) &&
        (path === executable ? st.isFile() && st.mode & 0o111 && st.size <= limit : st.isDirectory()),
      unsafe,
    )
    if (path === '/') break
  }
  const fd = files.openSync(executable, flags.O_RDONLY | flags.O_NOFOLLOW | flags.O_NONBLOCK)
  try {
    const info = files.fstatSync(fd)
    requireProfile(
      info.isFile() &&
        info.size > 0 &&
        info.size <= limit &&
        info.mode & 0o111 &&
        !(info.mode & 0o6022) &&
        (info.uid === 0 || info.uid === process.geteuid()),
      unsafe,
    )
    const hash = createHash('sha256')
    const chunk = Buffer.alloc(64 * 1024)
    let total = 0
    for (;;) {
      const count = files.readSync(fd, chunk, 0, chunk.length, null)
      if (!count) break
      total += count
      requireProfile(total <= info.size, unsafe)
      hash.update(chunk.subarray(0, count))
    }
    requireProfile(
      total === info.size && hash.digest('hex') === pin,
      'The approved CLI does not match the supplied SHA-256 pin.',
    )
  } finally {
    files.closeSync(fd)
  }
}

function content({ workspace, actor, mode, tokens, localPort, pin }) {
  const route = {
    kind: 'ollama',
    base_url: 'http://127.0.0.1:' + localPort,
    models: [model],
    external: false,
  }
  const providers = []
  if (mode !== 'cli') providers.push({ id: 'ollama-http', ...route })
  if (mode !== 'http') providers.push({ id: 'ollama-cli', ...route, cli_sha256: pin })
  return Buffer.from(
    JSON.stringify(
      {
        profiles: [
          { workspace, actor, local_only: true, output_tokens: tokens, budget_microusd: 0, providers },
        ],
      },
      null,
      2,
    ) + '\n',
  )
}

function checkFile(file, expected) {
  const fd = fs.openSync(file, flags.O_RDONLY | flags.O_NOFOLLOW | flags.O_NONBLOCK)
  try {
    const st = fs.fstatSync(fd)
    requireProfile(
      st.isFile() && st.nlink === 1 && st.uid === process.geteuid() && (st.mode & 0o7777) === 0o600,
      'Expected one private regular file owned by the service account with mode 0600.',
    )
    // Compare the exact generated bytes. This also rejects duplicate JSON
    // fields, hidden credentials, malformed UTF-8 and appended documents.
    const mismatch = 'The file differs from the exact local profile requested.'
    requireProfile(st.size === expected.length, mismatch)
    const data = Buffer.alloc(expected.length + 1)
    const n = fs.readSync(fd, data, 0, data.length, null)
    requireProfile(n === expected.length && data.subarray(0, n).equals(expected), mismatch)
  } finally {
    fs.closeSync(fd)
  }
}

function createFile(file, data) {
  // Stage privately on the same filesystem and publish with a no-clobber
  // hard link. A failed write cannot expose a truncated destination.
  const dir = fs.mkdtempSync(join(dirname(file), '.blue-ai-'))
  const stage = join(dir, 'profile')
  try {
    const fd = fs.openSync(
      stage,
      flags.O_CREAT | flags.O_EXCL | flags.O_WRONLY | flags.O_NOFOLLOW,
      0o600,
    )
    try {
      fs.fchmodSync(fd, 0o600)
      fs.writeFileSync(fd, data)
      fs.fsyncSync(fd)
    } finally {
      fs.closeSync(fd)
    }
    checkFile(stage, data)
    fs.linkSync(stage, file)
  } finally {
    fs.rmSync(stage, { force: true })
    fs.rmdirSync(dir)
  }
}

export function localProfile(argv, installation = { platform: process.platform, files: fs }) {
  if (argv.length === 1 && argv[0] === '--help') return help
  requireProfile(
    typeof process.geteuid === 'function' && flags.O_NOFOLLOW && flags.O_NONBLOCK,
    'A POSIX filesystem with no-follow support is required.',
  )
  const opts = options(argv)
  if (opts.pin) {
    try {
      verifyCLI(opts.pin, installation)
    } catch (error) {
      if (error instanceof ProfileError) throw error
      throw new ProfileError(
        'Cannot inspect the approved local Ollama CLI. No installation was attempted.',
      )
    }
  }
  try {
    const expected = content(opts)
    if (opts.action === 'check') checkFile(opts.file, expected)
    else createFile(opts.file, expected)
  } catch (error) {
    if (error instanceof ProfileError) throw error
    if (error.code === 'EEXIST')
      throw new ProfileError('The destination already exists. Choose a new file.')
    throw new ProfileError(
      'Cannot access the local profile. Check directory ownership, permissions and file type.',
    )
  }
  return (
    (opts.action === 'check' ? 'Verified' : 'Created') +
    ' a private local-only ' +
    opts.mode +
    ' profile. No service was contacted.'
  )
}

if (import.meta.main) {
  try {
    console.log(localProfile(process.argv.slice(2)))
  } catch (error) {
    console.error(error instanceof ProfileError ? error.message : 'Local profile operation failed.')
    process.exitCode = 2
  }
}
