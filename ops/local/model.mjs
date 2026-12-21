// Foreground supervisor for one project-owned Ollama process. The stop
// client only talks to this supervisor and never looks up an OS process.
import { evaluationCopy } from './fixture-model.mjs'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import {
  chmodSync,
  closeSync,
  constants,
  fchmodSync,
  fstatSync,
  lstatSync,
  mkdirSync,
  openSync,
  statSync,
} from 'node:fs'
import { createConnection, createServer } from 'node:net'
import { userInfo } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

process.umask(0o077)
const work = fileURLToPath(new URL('../../.work', import.meta.url))
const home = join(work, process.env.BLUE_FLEET_LAB === '1' ? 'fleet-inference' : 'inference')
const socket = join(home, 'model.sock')
const host = '127.0.0.1'
const port = 18434
const address = host + ':' + port

function checkDirectory(path, privateOnly, create) {
  if (create) mkdirSync(path, { mode: 0o700, recursive: true })
  const info = lstatSync(path)
  if (!info.isDirectory() || info.uid !== process.getuid() || info.mode & (privateOnly ? 0o077 : 0o022))
    throw new Error('Expected an owner-controlled project directory with private .work/inference.')
}

function privateLog() {
  const { O_WRONLY, O_CREAT, O_APPEND, O_NOFOLLOW, O_NONBLOCK } = constants
  const fd = openSync(
    join(home, 'ollama.log'),
    O_WRONLY | O_CREAT | O_APPEND | O_NOFOLLOW | O_NONBLOCK,
    0o600,
  )
  try {
    const info = fstatSync(fd)
    if (!info.isFile() || info.uid !== process.getuid() || info.nlink !== 1)
      throw new Error('Expected a private regular Ollama log file.')
    fchmodSync(fd, 0o600)
    return fd
  } catch (err) {
    closeSync(fd)
    throw err
  }
}

async function stop() {
  const info = lstatSync(socket)
  if (!info.isSocket() || info.uid !== process.getuid() || info.mode & 0o077)
    throw new Error('Expected a private project control socket.')
  const client = createConnection(socket)
  client.setTimeout(12000, () => client.destroy(new Error('Private model shutdown timed out.')))
  client.end('stop\n')
  let reply = ''
  for await (const data of client) {
    reply += data
    if (reply.length > 16) throw new Error('Invalid shutdown acknowledgement.')
  }
  if (reply !== 'stopped\n') throw new Error('The supervisor did not confirm shutdown.')
  console.log('Private project Ollama stopped.')
}

async function checkPort() {
  const probe = createServer((client) => client.destroy())
  try {
    probe.listen({ host, port, exclusive: true })
    await once(probe, 'listening')
  } catch {
    throw new Error('Cannot reserve ' + address + '. Any existing service was left alone.')
  } finally {
    if (probe.listening) probe.close()
  }
}

async function serve() {
  const models = join(userInfo().homedir, '.ollama', 'models')
  if (!statSync(models, { throwIfNoEntry: false })?.isDirectory())
    throw new Error('Expected an existing ~/.ollama/models directory. No models were downloaded.')

  let snapshot
  let child
  let stopping = false
  let acknowledgement
  let timer
  const running = () => child && child.exitCode === null && child.signalCode === null
  function shutdown() {
    if (stopping) return
    stopping = true
    if (!running()) return
    child.kill('SIGTERM')
    timer = setTimeout(() => {
      if (running()) child.kill('SIGKILL')
    }, 8000)
    timer.unref()
  }
  const control = createServer({ allowHalfOpen: true }, (peer) => {
    let request = ''
    peer.on('error', () => peer.destroy())
    peer.setTimeout(1500, () => peer.destroy())
    peer.on('data', (data) => {
      request += data
      if (request.length > 5) peer.destroy()
    })
    peer.on('end', () => {
      if (request !== 'stop\n' || stopping) return peer.end('refused\n')
      peer.setTimeout(0)
      acknowledgement = peer
      shutdown()
    })
  })
  control.maxConnections = 4
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP']
  for (const signal of signals) process.on(signal, shutdown)
  try {
    // Binding the socket first excludes a concurrent start. Never unlink
    // someone else's socket, even when the previous supervisor is missing.
    try {
      control.listen(socket)
      await once(control, 'listening')
    } catch {
      throw new Error('Project model control socket unavailable. A supervisor may already be running.')
    }
    chmodSync(socket, 0o600)
    await checkPort()
    if (stopping) return

    if (process.env.BLUE_FLEET_LAB === '1') snapshot = evaluationCopy(models, home)
    const log = privateLog()
    try {
      child = spawn('ollama', ['serve'], {
        cwd: home,
        env: {
          PATH: process.env.PATH,
          HOME: home,
          OLLAMA_MODELS: snapshot?.path ?? models,
          OLLAMA_HOST: address,
          OLLAMA_NO_CLOUD: '1',
          OLLAMA_NUM_PARALLEL: '1',
          OLLAMA_MAX_LOADED_MODELS: '1',
          OLLAMA_KEEP_ALIVE: '2m',
        },
        stdio: ['ignore', log, log],
      })
    } finally {
      closeSync(log)
    }
    let failed = false
    child.on('error', () => {
      failed = true
    })
    child.once('spawn', () => {
      console.log('Starting private Ollama at ' + address + '. Press Ctrl-C to stop.')
    })
    await new Promise((resolve) => child.once('close', resolve))
    if (failed || !stopping)
      throw new Error('Ollama exited unexpectedly. Check PATH and the private log.')
  } finally {
    clearTimeout(timer)
    snapshot?.cleanup()
    if (control.listening) control.close()
    acknowledgement?.end('stopped\n')
    for (const signal of signals) process.off(signal, shutdown)
  }
}

async function main() {
  const stopping = process.argv[2] === 'stop'
  if (process.argv.length !== (stopping ? 3 : 2))
    throw new Error('Usage: node ops/local/model.mjs [stop]')
  if (Buffer.byteLength(socket) >= 104)
    throw new Error('Project path too long for a private Unix socket.')
  checkDirectory(work, false, !stopping)
  checkDirectory(home, true, !stopping)
  if (stopping) await stop()
  else await serve()
}

main().catch((err) => {
  const message =
    process.argv[2] === 'stop'
      ? 'No reachable private project model supervisor.'
      : 'Could not start the private model supervisor. Check the project directory and Ollama installation.'
  console.error(err.code ? message : err.message)
  process.exitCode = 1
})
