// The origin is a trusted, stopped Team installation. Never accept a dump
// from an untrusted party: PostgreSQL archives can contain executable SQL.
import { createHash } from 'node:crypto'
import { spawnSync } from 'node:child_process'
import {
  closeSync,
  constants,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  readSync,
  realpathSync,
  writeFileSync,
} from 'node:fs'
import { join, resolve } from 'node:path'
import { parseArgs } from 'node:util'
import { fileURLToPath } from 'node:url'

const tables = ['meta', 'evidence', 'grants', 'decisions', 'history']
const journals = ['grant_audit', 'retention_audit']
const v2Tables = [...tables, ...journals]
const liveStore = new Error(
  'Team live evidence requires a coordinated backup of both PostgreSQL schemas, the SQLite projection and the paired receiver. The snapshot-only tool cannot capture this installation.',
)
const relations = [
  ...v2Tables.flatMap((name) => [name, name + '_pkey']),
  ...journals.flatMap((name) => [name + '_id_seq', name + '_workspace_id']),
].sort()
const binary = fileURLToPath(new URL('../../bin/bluesoc', import.meta.url))
const root = resolve(process.env.BLUE_TEAM_ROOT || '.data/team')
const string = { type: 'string' }
const common = {
  out: string,
  socket: { ...string, default: join(root, 'socket') },
  port: { ...string, default: '15437' },
  user: { ...string, default: 'bluesoc' },
}

function requirePrivate(path, directory = false) {
  const stat = lstatSync(path)
  if (
    stat.uid !== process.getuid() ||
    stat.mode & 0o077 ||
    !(directory ? stat.isDirectory() : stat.isFile())
  ) {
    throw new Error('Expected a private owner-only directory or regular file.')
  }
  return stat
}

function settings(mode) {
  const options =
    mode === 'backup'
      ? {
          ...common,
          db: { ...string, default: 'bluesoc' },
          evidence: { ...string, default: join(root, 'evidence.db') },
        }
      : {
          ...common,
          from: string,
          'target-db': string,
          admin: { ...string, default: 'bluesoc_bootstrap' },
        }
  const { values: args } = parseArgs({ options })
  if (Object.keys(options).some((key) => !args[key])) throw new Error('Missing required arguments.')
  const db = args.db ?? args['target-db']
  const identifier = /^[A-Za-z_][A-Za-z0-9_]{0,62}$/
  if (
    ![db, args.user, args.admin ?? args.user].every((x) => identifier.test(x)) ||
    ['postgres', 'template0', 'template1'].includes(db) ||
    !/^[1-9][0-9]{0,4}$/.test(args.port) ||
    Number(args.port) > 65535
  )
    throw new Error('Invalid local database settings.')
  requirePrivate(args.socket, true)
  const socket = realpathSync(args.socket)
  const file = lstatSync(join(socket, '.s.PGSQL.' + args.port))
  if (/[\r\n,]/.test(socket) || !file.isSocket() || file.uid !== process.getuid())
    throw new Error('Expected a local PostgreSQL socket.')
  const flags = ['--no-password', '--host', socket, '--port', args.port, '--username']
  return {
    ...args,
    db,
    connection: [...flags, args.user, '--dbname', db],
    bootstrap: [...flags, args.admin],
  }
}

// No connection strings, user-supplied shell fragments, inherited PG settings,
// password prompts, password files or forwarding subprocess diagnostics.
function run(tool, args) {
  const proc = spawnSync(tool, args, {
    env: { PATH: process.env.PATH, LC_ALL: 'C', PGPASSFILE: '/dev/null', PGCONNECT_TIMEOUT: '5' },
    stdio: ['ignore', 'pipe', 'pipe'],
    encoding: 'utf8',
    timeout: 120_000,
    maxBuffer: 1024 * 1024,
  })
  if (proc.error || proc.status !== 0) throw new Error('Local operation failed.')
  return proc.stdout.trim()
}

function sql(opts, statement) {
  return run('psql', [
    ...opts.connection,
    '-X',
    '-A',
    '-t',
    '--set=ON_ERROR_STOP=1',
    '--command',
    statement,
  ])
}

// Check the dedicated schema before copying any rows. Trigger types 29 and
// 34 are AFTER INSERT/UPDATE/DELETE per row and BEFORE TRUNCATE per statement.
// A never-used sequence and one that returned 1 both have last_value = 1.
// Keep is_called and the exact bigint value as a decimal string.
function auditState(opts) {
  const checks = sql(
    opts,
    `
    SELECT json_build_array(
      (SELECT json_agg(relname) FROM pg_class WHERE relnamespace='bluesoc_team'::regnamespace),
      (SELECT count(*)=1 AND bool_and(oid='bluesoc_team.audit_grant()'::regprocedure
          AND prorettype='trigger'::regtype)
        FROM pg_proc WHERE pronamespace='bluesoc_team'::regnamespace),
      (SELECT count(*)=2 AND bool_and(
          t.tgrelid='bluesoc_team.grants'::regclass AND t.tgenabled IN ('O','A')
          AND t.tgfoid='bluesoc_team.audit_grant()'::regprocedure
          AND t.tgqual IS NULL AND t.tgnargs=0 AND t.tgattr=''::int2vector
          AND ((t.tgname='grant_changes' AND t.tgtype=29)
            OR (t.tgname='grant_no_truncate' AND t.tgtype=34)))
        FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
        WHERE c.relnamespace='bluesoc_team'::regnamespace AND NOT t.tgisinternal),
      ${journals
        .map(
          (name) => `(SELECT json_build_array(s.last_value::text,s.is_called)
        FROM bluesoc_team.${name}_id_seq s
        JOIN pg_attribute a ON a.attrelid='bluesoc_team.${name}'::regclass
          AND a.attname='id' AND a.attidentity='a' AND a.atttypid='bigint'::regtype
        JOIN pg_sequence q ON q.seqrelid='bluesoc_team.${name}_id_seq'::regclass
          AND q.seqincrement=1 AND NOT q.seqcycle
        WHERE pg_get_serial_sequence('bluesoc_team.${name}','id')::regclass
          ='bluesoc_team.${name}_id_seq'::regclass
          AND (s.last_value<q.seqmax OR NOT s.is_called)
          AND (SELECT coalesce(max(id),0) FROM bluesoc_team.${name})
            <= s.last_value - CASE WHEN s.is_called THEN 0 ELSE 1 END)`,
        )
        .join(',')}
    )`,
  )
  const [names, fn, hooks, ...sequences] = JSON.parse(checks)
  if (
    JSON.stringify(names.sort()) !== JSON.stringify(relations) ||
    !fn ||
    !hooks ||
    !sequences.every(Boolean)
  )
    throw new Error('Invalid audit objects.')
  return sequences
}

// For v2 the entire dedicated schema is needed, including a function that a
// table-only dump omits. Check the actual archive directory both on backup
// and before creating restore targets. This does not authenticate SQL bodies.
function inspectArchive(file, version) {
  const toc = run('pg_restore', ['--list', resolve(file)])
  if (version === 1) return
  const expected = new Set([
    'SCHEMA - bluesoc_team',
    'FUNCTION bluesoc_team audit_grant()',
    ...v2Tables.flatMap((name) => [
      'TABLE bluesoc_team ' + name,
      'TABLE DATA bluesoc_team ' + name,
      'CONSTRAINT bluesoc_team ' + name + ' ' + name + '_pkey',
    ]),
    ...journals.flatMap((name) => [
      'SEQUENCE bluesoc_team ' + name + '_id_seq',
      'SEQUENCE SET bluesoc_team ' + name + '_id_seq',
      'INDEX bluesoc_team ' + name + '_workspace_id',
    ]),
    'FK CONSTRAINT bluesoc_team history history_workspace_case_id_fkey',
    'TRIGGER bluesoc_team grants grant_changes',
    'TRIGGER bluesoc_team grants grant_no_truncate',
  ])
  for (const line of toc.split('\n')) {
    if (!line || line.startsWith(';')) continue
    const entry = /^\d+;\s+\d+ \d+ (.+) [A-Za-z_][A-Za-z0-9_]*$/.exec(line)
    if (!entry || !expected.delete(entry[1])) throw new Error('Unexpected Team object.')
  }
  if (expected.size) throw new Error('Incomplete Team schema.')
}

// Match internal/team/migration.go before copying or marking a restore ready.
// The version comes from the two numeric cases checked by state().
function validateTables(opts, version) {
  const valid = sql(
    opts,
    `WITH expected(since,relation,columns,pk) AS (VALUES
 (1,'meta','singleton:bool version:int4 seeded_at:timestamptz?','{1}'),
 (1,'evidence','workspace:text digest:bytea','{1}'),
 (1,'grants','actor:text workspace:text role:text','{1,2}'),
 (1,'decisions','workspace:text case_id:text evidence:bytea version:int8 owner:text disposition:text notes:jsonb','{1,2}'),
 (1,'history','workspace:text case_id:text version:int8 actor:text role:text at:timestamptz owner:text? disposition:text? note:text?','{1,2,3}'),
 (2,'grant_audit','id:int8 workspace:text actor:text old_role:text? new_role:text? operator:text db_user:text action:text reason:text at:timestamptz','{1}'),
 (2,'retention_audit','id:int8 workspace:text operator:text at:timestamptz cutoff:timestamptz keep_days:int4 keep_latest:int4 removed:int4 digest:text','{1}')
)
SELECT NOT EXISTS (
 SELECT FROM expected e
 LEFT JOIN pg_catalog.pg_class c ON c.relnamespace='bluesoc_team'::regnamespace
  AND c.relname=e.relation AND c.relkind='r' AND c.relpersistence='p'
 WHERE e.since <= ${version} AND (
  c.oid IS NULL OR e.columns IS DISTINCT FROM (
   SELECT string_agg(a.attname::text || ':' || t.typname::text || CASE WHEN a.attnotnull THEN '' ELSE '?' END,' ' ORDER BY a.attnum)
   FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid=a.atttypid
   WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
   HAVING bool_and(t.typnamespace='pg_catalog'::regnamespace AND a.attgenerated=''))
  OR NOT EXISTS (
   SELECT FROM pg_catalog.pg_constraint k
   WHERE k.conrelid=c.oid AND k.contype='p' AND k.convalidated AND NOT k.condeferrable
    AND k.conkey=e.pk::smallint[])
 ))
 AND EXISTS (
  SELECT FROM pg_catalog.pg_constraint fk
  WHERE fk.conrelid='bluesoc_team.history'::regclass
   AND fk.confrelid='bluesoc_team.decisions'::regclass
   AND fk.contype='f' AND fk.convalidated AND NOT fk.condeferrable
   AND fk.conkey='{1,2}'::smallint[] AND fk.confkey='{1,2}'::smallint[]
   AND fk.confupdtype='a' AND fk.confdeltype='a'
   AND NOT EXISTS (SELECT FROM pg_catalog.pg_trigger t
      WHERE t.tgconstraint=fk.oid AND t.tgenabled NOT IN ('O','A'))
 )`,
  )
  if (valid !== 't') throw new Error('Invalid Team table structure.')
}

// Never emit row contents, actor names or connection details.
function state(opts) {
  // A v2 dump includes only bluesoc_team. Refuse even a partially restored
  // live schema before touching the output directory and again after copying.
  if (sql(opts, "SELECT pg_catalog.to_regnamespace('bluesoc_live') IS NULL") !== 't') throw liveStore
  const version = Number(
    sql(opts, 'SELECT version FROM bluesoc_team.meta WHERE singleton AND seeded_at IS NOT NULL'),
  )
  if (version !== 1 && version !== 2) throw new Error('Unknown Team version.')
  validateTables(opts, version)
  const names = version === 1 ? tables : v2Tables
  const summary = sql(
    opts,
    `SELECT json_build_array(
    (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
      AND (backend_type='client backend' OR backend_type IS NULL) AND pid<>pg_backend_pid()),
    ${names.map((table) => '(SELECT count(*) FROM bluesoc_team.' + table + ')').join(',')}
  )`,
  )
  const [others, ...counts] = JSON.parse(summary)
  if (others !== 0 || counts[0] !== 1 || counts[1] < 1)
    throw new Error('Expected an initialized idle Team database.')
  return { version, counts, sequences: version === 2 ? auditState(opts) : undefined }
}

function sha256(path) {
  requirePrivate(path)
  const fd = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW)
  const hash = createHash('sha256')
  const buf = Buffer.alloc(64 * 1024)
  try {
    let n
    while ((n = readSync(fd, buf, 0, buf.length, null)) > 0) hash.update(buf.subarray(0, n))
  } finally {
    closeSync(fd)
  }
  return hash.digest('hex')
}

function files(dir) {
  return {
    evidence: join(dir, 'evidence.db'),
    archive: join(dir, 'team.dump'),
    manifest: join(dir, 'manifest.json'),
  }
}
function newOutput(dir) {
  mkdirSync(dir, { mode: 0o700 })
  return files(dir)
}
function write(path, data) {
  writeFileSync(path, JSON.stringify(data) + '\n', { mode: 0o600, flag: 'wx', flush: true })
}

function backup(opts) {
  requirePrivate(opts.evidence)
  const before = state(opts)
  const dest = newOutput(opts.out)
  run(binary, ['backup', '-db', resolve(opts.evidence), '-file', resolve(dest.evidence)])
  run('pg_dump', [
    ...opts.connection,
    '--format=custom',
    '--no-owner',
    '--no-privileges',
    '--no-comments',
    '--no-security-labels',
    '--strict-names',
    ...(before.version === 2
      ? ['--schema=bluesoc_team']
      : tables.flatMap((name) => ['--table', 'bluesoc_team.' + name])),
    '--file',
    resolve(dest.archive),
  ])
  inspectArchive(dest.archive, before.version)
  if (JSON.stringify(before) !== JSON.stringify(state(opts)))
    throw new Error('Team changed while copying.')
  write(dest.manifest, {
    ...before,
    created_at: new Date().toISOString(),
    sqlite_sha256: sha256(dest.evidence),
    postgres_sha256: sha256(dest.archive),
  })
}

function restore(opts) {
  requirePrivate(opts.from, true)
  const src = files(opts.from)
  if (requirePrivate(src.manifest).size > 4096) throw new Error('Invalid manifest.')
  const meta = JSON.parse(readFileSync(src.manifest, 'utf8'))
  const { version, counts, sequences } = meta
  if (
    (version !== 1 && version !== 2) ||
    !Array.isArray(counts) ||
    counts.length !== (version === 1 ? tables : v2Tables).length ||
    !counts.every((n) => Number.isSafeInteger(n) && n >= 0) ||
    (version === 1
      ? sequences !== undefined
      : !Array.isArray(sequences) ||
        sequences.length !== journals.length ||
        !sequences.every(
          (s) =>
            Array.isArray(s) &&
            s.length === 2 &&
            typeof s[0] === 'string' &&
            /^[1-9]\d{0,18}$/.test(s[0]) &&
            typeof s[1] === 'boolean',
        )) ||
    meta.sqlite_sha256 !== sha256(src.evidence) ||
    meta.postgres_sha256 !== sha256(src.archive)
  ) {
    throw new Error('Invalid snapshot.')
  }
  inspectArchive(src.archive, version)
  const dest = newOutput(opts.out)
  write(dest.evidence + '.review-required', {
    database: opts.db,
    manifest_sha256: sha256(src.manifest),
  })
  run(binary, ['restore', '-db', resolve(dest.evidence), '-file', resolve(src.evidence)])
  // createdb must succeed. Never restore into an existing database or use
  // a cleanup flag. Only the creation step connects as the bootstrap role.
  run('createdb', [
    ...opts.bootstrap,
    '--maintenance-db=postgres',
    '--template=template0',
    '--owner',
    opts.user,
    opts.db,
  ])
  if (version === 1) sql(opts, 'CREATE SCHEMA bluesoc_team')
  run('pg_restore', [
    ...opts.connection,
    '--no-owner',
    '--no-privileges',
    '--single-transaction',
    '--exit-on-error',
    resolve(src.archive),
  ])
  if (JSON.stringify(state(opts)) !== JSON.stringify({ version, counts, sequences }))
    throw new Error('Recovered Team state differs from the snapshot.')
  write(join(opts.out, 'ready.json'), {
    version,
    restored_at: new Date().toISOString(),
    manifest_sha256: sha256(src.manifest),
  })
}

export function main(mode) {
  process.umask(0o077)
  try {
    const opts = settings(mode)
    if (mode === 'backup') backup(opts)
    else restore(opts)
    console.log(
      mode === 'backup'
        ? 'Created paired Team snapshot.'
        : 'Restored into new targets. Serving is locked until the operator supplies a trusted current -team-approval.',
    )
  } catch (err) {
    if (err === liveStore) {
      console.error(liveStore.message)
      process.exitCode = 1
      return
    }
    const usage =
      mode === 'backup'
        ? 'backup.mjs --out NEW_DIR [--db NAME --evidence FILE]'
        : 'restore.mjs --from SNAPSHOT --out NEW_DIR --target-db NEW_NAME [--admin ROLE]'
    console.error(
      'Team ' +
        mode +
        ' failed. Verify private paths, idle local PostgreSQL, valid inputs and unused targets. Do not use partial output.',
    )
    console.error('Usage: node ops/team/' + usage + ' [--socket DIR --port PORT --user ROLE]')
    process.exitCode = 1
  }
}
