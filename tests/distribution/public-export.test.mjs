// Only the in-memory source projection and a two-file attribution fixture.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { chmodSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import {
  attribution,
  classify,
  inventory,
  outputPath,
  publicExport,
  validateContent,
  verifyArchive,
  writeNew,
} from './public-export.mjs'

test('the projection accounts for every tracked entry and retains notices', () => {
  const report = publicExport([])
  assert.equal(report.written, false)
  assert.equal(report.files + report.excluded.length + report.excluded_input_briefs, report.tracked)
  assert.match(report.sha256, /^[a-f0-9]{64}$/)
  for (const path of [
    'AGENTS.md',
    'MASTER_PROMPT.md',
    'docs/starter-issues.md',
    'docs/launch-draft.md',
    'tests/evaluation/observatory-results.json',
  ])
    assert.equal(classify(path), 'omit')
  assert.equal(classify('BLUE_SOC_DAYBREAK.md'), 'omit')
  for (const path of [...attribution, 'fleet.go', 'start.go', 'docs/STATUS.md', 'README.ru.md']) {
    assert.equal(classify(path), 'source')
  }
  for (const path of [
    'ops/install/lite.ps1',
    'tests/windows/lite.ps1',
    'ops/windows/package.py',
    'ops/windows/RUN.md',
    'tests/windows/test_package.py',
    '.github/workflows/lite-windows.yml',
    'ops/ai/local-profile.mjs',
    'ops/ai/local-profile.test.mjs',
    'tests/distribution/upgrade.mjs',
    'ops/distribution/portable.py',
    'docs/portable.md',
    'docs/portable.ru.md',
    'docs/fleet-quickstart.ru.md',
    'tests/distribution/inspect.py',
    'tests/distribution/test_inspect.py',
    'tests/teamupgrade/verify.py',
    'tests/agentlab/upgrade.py',
  ])
    assert.equal(classify(path), 'source')
  assert.equal(classify('internal/readers/testdata/auth.log'), 'fixture')
  assert.equal(classify('internal/providers/adapters/models_test.go'), 'source')
  assert.throws(
    () => classify('internal/providers/adapters/models_backup.go'),
    /private_or_generated_path/,
  )
  assert.throws(() => classify('docs/brand/other.svg'), /unapproved_member_type/)
})

test('private paths, unknown blobs and key markers are blocked without echoing content', () => {
  for (const path of [
    '.git/config',
    'docs/../README.md',
    'ops/.work/script.sh',
    'cmd/private/server.go',
    'ops/.env',
    'ops/install/other.ps1',
    'tests/windows/other.ps1',
    'docs/private-notes.md',
    'internal/readers/testdata/other.log',
    'internal/credentials/auth.go',
    'docs/access.json',
    'internal/runtime.log',
    'docs/screenshots/../token.key',
    'tests/config.pem',
    'tests/distribution/unreviewed.py',
    'third_party/secret.key',
    'web/dist/app.js',
  ])
    assert.throws(() => classify(path))
  const gif = readFileSync('docs/screenshots/walkthrough.gif')
  assert.doesNotThrow(() => validateContent('docs/screenshots/walkthrough.gif', gif))
  assert.throws(() => validateContent('docs/screenshots/unreviewed.gif', gif), /binary_content/)
  assert.throws(
    () => validateContent('docs/screenshots/walkthrough.gif', gif.subarray(0, 12)),
    /invalid_animation/,
  )
  const video = Buffer.from('000000206674797069736f6d0000020069736f6d69736f32617663316d703431', 'hex')
  assert.doesNotThrow(() => validateContent('docs/screenshots/case.mp4', video))
  assert.throws(() => validateContent('docs/screenshots/unapproved.mp4', video), /binary_content/)
  assert.throws(
    () => validateContent('docs/screenshots/case.mp4', video.subarray(0, 21)),
    /invalid_video/,
  )
  for (const text of [
    ['/', 'Users', 'private-user', 'sample'].join('/'),
    ['-----BEGIN ', 'PRIVATE KEY-----'].join(''),
    ['https://', 'example:synthetic', '@example.invalid'].join(''),
  ]) {
    assert.throws(
      () => validateContent('docs/sample.md', Buffer.from(text)),
      (err) => !err.message.includes(text) && /private_home|credential_marker/.test(err.message),
    )
  }
})

test('only a new local TAR is writable and mutated, extra or missing data fails verification', (t) => {
  const { revision, files } = inventory()
  const names = ['LICENSE', 'NOTICE']
  const selected = { revision, files: new Map(names.map((name) => [name, files.get(name)])) }
  const tar = execFileSync('git', [
    '-c',
    'tar.umask=0022',
    'archive',
    '--format=tar',
    revision,
    '--',
    ...names,
  ])
  verifyArchive(tar, selected)
  const changed = Buffer.from(tar)
  changed[3 * 512] ^= 1
  assert.throws(() => verifyArchive(changed, selected), /differs_from_commit/)
  assert.throws(() => verifyArchive(tar.subarray(0, 1024), selected))
  assert.throws(() => verifyArchive(Buffer.concat([tar, tar]), selected))
  assert.throws(() =>
    verifyArchive(tar, { revision, files: new Map([['LICENSE', files.get('LICENSE')]]) }),
  )
  const root = mkdtempSync(join(tmpdir(), 'distribution-fixture-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, '.work'), { mode: 0o700 })
  const out = '.work/fixture.tar'
  const path = outputPath(out, root)
  writeNew(out, tar, root)
  assert.equal(lstatSync(path).mode & 0o777, 0o600)
  assert.throws(() => writeNew(out, changed, root), /existing_output/)
  assert.deepEqual(readFileSync(path), tar)
  symlinkSync(root, join(root, '.work', 'link'))
  for (const name of [
    '../output.tar',
    '.work/../output.tar',
    '.work/output.zip',
    '.work/link/a.tar',
    'output.tar',
  ])
    assert.throws(() => outputPath(name, root))
  chmodSync(join(root, '.work'), 0o777)
  assert.throws(() => outputPath('.work/other.tar', root), /unsafe_or_missing_parent/)
})
