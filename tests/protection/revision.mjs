// Report the exact checkout used at both edges of an exercise. A source
// archive can still run tests, but cannot create a Git-backed local kit.
import { spawnSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
const root = fileURLToPath(new URL('../../', import.meta.url))

export function revision(cwd = root) {
  const unavailable = { sha: null, clean: false }
  if (!existsSync(cwd + '/.git')) return unavailable
  const git = (...args) => {
    const run = spawnSync(
      'git',
      ['--no-optional-locks', '--no-pager', '-c', 'core.fsmonitor=false', ...args],
      {
        cwd,
        encoding: 'utf8',
        timeout: 12000,
        maxBuffer: 2 ** 20,
        env: {
          PATH: process.env.PATH,
          LC_ALL: 'C',
          GIT_CONFIG_NOSYSTEM: '1',
          GIT_CONFIG_GLOBAL: process.platform === 'win32' ? 'NUL' : '/dev/null',
          GIT_NO_LAZY_FETCH: '1',
          GIT_NO_REPLACE_OBJECTS: '1',
          GIT_TERMINAL_PROMPT: '0',
          GIT_ALLOW_PROTOCOL: '',
        },
        stdio: ['ignore', 'pipe', 'ignore'],
      },
    )
    return run.status === 0 ? run.stdout : null
  }
  const sha = git('rev-parse', '--verify', 'HEAD^{commit}')?.trim()
  if (!sha || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(sha)) return unavailable
  return { sha, clean: git('status', '--porcelain=v1', '--untracked-files=normal') === '' }
}
