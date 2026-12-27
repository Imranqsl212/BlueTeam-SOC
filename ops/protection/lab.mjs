// Foreground-only supervisor. A private socket lets another shell stop this
// lab. Never find a process by name, global port or user-supplied PID.
import { createServer, connect } from 'node:net'
import { once } from 'node:events'
import { existsSync, lstatSync, mkdirSync } from 'node:fs'
import { Lab } from './runtime.mjs'
import { checkLab } from './check.mjs'

process.umask(0o077)
const owner = '.work/protection-owner'
const address = owner + '/lab.sock'
const lifetime = 55 * 60 * 1000

function privateOwner(create) {
  if (typeof process.getuid !== 'function' || process.getuid() === 0)
    throw new Error('Use a non-root account on macOS or Linux')
  for (const path of ['.work', owner]) {
    if (!existsSync(path)) {
      if (!create) return false
      mkdirSync(path, { mode: 0o700 })
    }
    const info = lstatSync(path)
    if (
      !info.isDirectory() ||
      info.uid !== process.getuid() ||
      info.mode & (path === owner ? 0o077 : 0o022)
    )
      throw new Error('Use an owner-controlled project directory')
  }
  return true
}

async function stop() {
  if (!privateOwner(false) || !existsSync(address)) {
    console.log('No protection lab socket in this checkout.')
    return
  }
  const info = lstatSync(address)
  if (!info.isSocket() || info.uid !== process.getuid() || info.mode & 0o077)
    throw new Error('Invalid control socket')
  const client = connect(address)
  try {
    client.setTimeout(90000, () => client.destroy(new Error('Shutdown not confirmed')))
    await once(client, 'connect')
    client.write('stop\n')
    const [answer] = await once(client, 'data')
    if (answer.toString() !== 'stopped\n') throw new Error('Shutdown not confirmed')
    console.log('Protection lab stopped. Private databases, credentials and guest removed.')
  } finally {
    client.destroy()
  }
}

function ready(team) {
  const { tools, available, arch, major } = checkLab(team)
  console.log(
    'Private lab prerequisites checked. Local Linux ' +
      arch +
      ' guest image, ' +
      available +
      ' MiB available' +
      (major ? ', PostgreSQL ' + major : '') +
      '.',
  )
  return tools
}

async function run(team) {
  const commands = ready(team)
  privateOwner(true)
  let requestStop
  const requested = new Promise((resolve) => {
    requestStop = resolve
  })
  const clients = new Set()
  const control = createServer((socket) => {
    socket.on('error', () => socket.destroy())
    socket.setTimeout(3000, () => socket.destroy())
    socket.once('data', (data) => {
      if (data.toString() !== 'stop\n') return socket.destroy()
      socket.setTimeout(0)
      clients.add(socket)
      requestStop()
    })
  })
  control.maxConnections = 8
  control.listen(address)
  await once(control, 'listening')
  let lab,
    finished = false
  const stopNow = () => requestStop()
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP']
  for (const event of signals) process.on(event, stopNow)
  const timer = setTimeout(() => {
    console.log('The private lab time limit has been reached.')
    requestStop()
  }, lifetime)
  try {
    lab = new Lab({ team, commands })
    await lab.start()
    console.log('Private protection lab ready. All services use synthetic data and local addresses.')
    console.log(lab.url)
    if (team)
      console.log(
        'Enter a temporary role token from a private file under ' +
          lab.team.credentials +
          ' in the unlock screen.',
      )
    console.log(
      'Use Add Infrastructure to connect the shop. This foreground lab stops after 55 minutes.',
    )
    console.log(
      process.env.BLUE_LAB_KIT === '1'
        ? 'Run ./bin/blue-lab stop in this directory or press Ctrl+C to remove its temporary data.'
        : 'Run make protection-lab-stop in this checkout or press Ctrl+C to remove its temporary data.',
    )
    await Promise.race([
      requested,
      ...[...lab.children.values()].map(async (proc) => {
        await proc.closed
        if (!proc.state.stopping) throw new Error(proc.label + ' stopped before the end of the lab.')
      }),
    ])
  } finally {
    try {
      await lab?.close()
      finished = true
    } finally {
      clearTimeout(timer)
      for (const event of signals) process.off(event, stopNow)
      for (const socket of clients) socket.end(finished ? 'stopped\n' : 'unconfirmed\n')
      control.close()
    }
  }
}

async function main() {
  switch (process.argv[2]) {
    case 'stop':
      return stop()
    case 'check':
      return ready(false)
    case 'check-team':
      return ready(true)
    case 'lite':
      return run(false)
    case 'team':
      return run(true)
    default:
      throw new Error('Choose check, check-team, lite, team or stop')
  }
}
main().catch((error) => {
  if (error.code === 'EADDRINUSE') console.error("Lab socket in use. Check this checkout's running lab.")
  else if (error.code === 'ECONNREFUSED')
    console.error('The lab owner did not answer. No processes were signalled.')
  else console.error(error.message)
  process.exitCode = 1
})
