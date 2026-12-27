// Child handles are kept in memory and stopped in reverse dependency order.
// No ports, process names or PID files are used as shutdown authority.
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { createServer } from 'node:net'
import { setTimeout as delay } from 'node:timers/promises'

// No account keys, model settings, proxy variables or user startup hooks
// are passed through to temporary servers. Docker requires the local CLI
// home in order to resolve the selected Unix socket context.
export function environment(source = process.env) {
  const env = { LC_ALL: 'C', LANG: 'C', LC_CTYPE: 'C' }
  for (const key of [
    'PATH',
    'HOME',
    'USER',
    'TMPDIR',
    'TMP',
    'TEMP',
    'XDG_RUNTIME_DIR',
    'BLUE_DOCKER_CONTEXT',
  ]) {
    if (typeof source[key] === 'string') env[key] = source[key]
  }
  return env
}

export async function until(probe, description, maximum = 10000) {
  const end = performance.now() + maximum
  while (performance.now() < end) {
    const result = await probe()
    if (result) return result
    await delay(75)
  }
  throw new Error('Timed out waiting for ' + description)
}

export async function port(exclude) {
  for (let i = 0; i < 10; i++) {
    const socket = createServer()
    socket.listen(0, '127.0.0.1')
    await once(socket, 'listening')
    const { port } = socket.address()
    await new Promise((resolve) => socket.close(resolve))
    if (!exclude.has(port)) {
      exclude.add(port)
      return port
    }
  }
  throw new Error('A fresh private port is unavailable')
}

export function child(label, tool, args) {
  const proc = spawn(tool, args, { env: environment(), stdio: ['ignore', 'pipe', 'pipe'] })
  const state = { closed: false, stopping: false, error: false, output: '' }
  const collect = (bytes) => {
    state.output = (state.output + bytes.toString('utf8')).slice(-3072)
  }
  proc.stdout.on('data', collect)
  proc.stderr.on('data', collect)
  const closed = new Promise((resolve) => {
    proc.once('error', () => {
      state.error = true
    })
    proc.once('close', (code, signal) => {
      state.closed = true
      state.code = code
      state.signal = signal
      resolve()
    })
  })
  function running() {
    if (state.closed || state.error)
      throw new Error(
        label + ' stopped unexpectedly. Check the lab prerequisites and private configuration.',
      )
    return true
  }
  async function stop(signal = 'SIGTERM', timeout = 8000) {
    if (state.closed) return
    state.stopping = true
    proc.kill(signal)
    const alarm = setTimeout(() => {
      if (!state.closed) proc.kill('SIGKILL')
    }, timeout)
    try {
      await closed
    } finally {
      clearTimeout(alarm)
    }
    if (state.signal === 'SIGKILL') throw new Error(label + ' did not exit during the shutdown deadline')
  }
  // Sampling is limited to the process handle owned by this supervisor.
  return { running, closed, stop, state, label, pid: proc.pid }
}

export async function shutdownServer(server) {
  if (!server?.listening) return
  const closed = once(server, 'close')
  server.close()
  server.closeAllConnections?.()
  await closed
}
