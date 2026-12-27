import assert from 'node:assert/strict'
import test from 'node:test'
import { checkCapacity, checkPostgres } from '../../ops/protection/check.mjs'
import { environment } from '../../ops/protection/processes.mjs'

test('The lab child environment carries paths and locale without inherited integrations', () => {
  const config = environment({
    HOME: '/local',
    PATH: '/test/bin',
    BLUE_DOCKER_CONTEXT: 'default',
    TMPDIR: '/test/tmp',
    LANG: 'test',
    XDG_RUNTIME_DIR: '/runtime',
    PGPASSWORD: 'synthetic',
    DOCKER_HOST: 'unused',
    BLUESOC_TEST_POSTGRES: 'unused',
    HTTP_PROXY: 'unused',
    HTTPS_PROXY: 'unused',
    NODE_OPTIONS: 'unused',
    OWNER_KEY: 'unused',
    API_KEY: 'unused',
    UNKNOWN_FUTURE_SETTING: 'unused',
  })
  assert.deepEqual(config, {
    HOME: '/local',
    PATH: '/test/bin',
    BLUE_DOCKER_CONTEXT: 'default',
    TMPDIR: '/test/tmp',
    XDG_RUNTIME_DIR: '/runtime',
    LC_ALL: 'C',
    LANG: 'C',
    LC_CTYPE: 'C',
  })
})

test('The exercise checks the storage reserve before starting services', () => {
  assert.throws(() => checkCapacity(131072n, 4096n), /512 MiB/)
  assert.throws(() => checkCapacity(0, 1), /512 MiB/)
  assert.equal(checkCapacity(262144n, 4096n), 1024)
})

test('Team checks only local PostgreSQL program versions, including pg_isready', () => {
  const calls = []
  const run = (name, args, options) => {
    calls.push(name)
    assert.deepEqual(args, ['--version'])
    assert.equal(options.stdio[0], 'ignore')
    assert.equal(options.env.PGHOST, undefined)
    return { status: 0, stdout: name + ' (PostgreSQL) 17.2 (local)' }
  }
  assert.equal(checkPostgres(run), '17')
  assert.deepEqual(calls, ['initdb', 'postgres', 'pg_isready'])
  assert.throws(
    () =>
      checkPostgres((name) => ({
        status: 0,
        stdout: name + ' (PostgreSQL) ' + (name === 'initdb' ? '17.2' : '16.1'),
      })),
    /one PostgreSQL/,
  )
  for (const bad of [{ status: 1 }, { status: 0, stdout: '' }, { status: null }])
    assert.throws(() => checkPostgres(() => bad), /initdb/)
})
