import assert from 'node:assert/strict'
import {
  mkdtempSync,
  mkdirSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test, { afterEach } from 'node:test'
import { assemblePreview, parsePreviewArgs } from './release-preview.mjs'

const temporary = []
const generatedAt = '2026-12-18T12:34:56Z'

afterEach(() => {
  for (const directory of temporary.splice(0)) rmSync(directory, { recursive: true, force: true })
})

function fixture() {
  const base = mkdtempSync(path.join(os.tmpdir(), 'blue-soc-release-preview-'))
  temporary.push(base)
  const root = path.join(base, 'source')
  mkdirSync(path.join(root, 'docs'), { recursive: true })
  writeFileSync(path.join(root, 'README.md'), '# Safe preview\n', { mode: 0o644 })
  writeFileSync(path.join(root, 'docs', 'report.json'), '{"status":"NOT_RUN"}\n', { mode: 0o644 })
  return { base, root }
}

function entries() {
  return [
    { source: 'README.md', destination: 'README.md' },
    { source: 'docs/report.json', destination: 'evidence/report.json' },
  ]
}

test('assembles only explicit files with deterministic manifests and does not mutate sources', () => {
  const { base, root } = fixture()
  const before = {
    readme: readFileSync(path.join(root, 'README.md')),
    report: readFileSync(path.join(root, 'docs', 'report.json')),
    readmeMode: statSync(path.join(root, 'README.md')).mode,
    reportMode: statSync(path.join(root, 'docs', 'report.json')).mode,
  }
  const first = path.join(base, 'first')
  const second = path.join(base, 'second')
  const firstResult = assemblePreview({
    root,
    output: first,
    entries: entries(),
    includeDefaults: false,
    generatedAt,
  })
  assemblePreview({
    root,
    output: second,
    entries: entries(),
    includeDefaults: false,
    generatedAt,
  })

  assert.equal(firstResult.verification.status, 'PREVIEW_ONLY')
  assert.equal(firstResult.manifest.files.length, 2)
  assert.deepEqual(
    firstResult.manifest.files.map((file) => file.path),
    ['README.md', 'evidence/report.json'],
  )
  assert.equal(
    readFileSync(path.join(first, 'manifest.json'), 'utf8'),
    readFileSync(path.join(second, 'manifest.json'), 'utf8'),
  )
  assert.equal(
    readFileSync(path.join(first, 'verification.json'), 'utf8'),
    readFileSync(path.join(second, 'verification.json'), 'utf8'),
  )
  assert.match(readFileSync(path.join(first, 'OWNER_CHECKLIST.md'), 'utf8'), /PREVIEW ONLY/)
  assert.deepEqual(readFileSync(path.join(root, 'README.md')), before.readme)
  assert.deepEqual(readFileSync(path.join(root, 'docs', 'report.json')), before.report)
  assert.equal(statSync(path.join(root, 'README.md')).mode, before.readmeMode)
  assert.equal(statSync(path.join(root, 'docs', 'report.json')).mode, before.reportMode)
})

test('rejects a symlink source without creating an output', () => {
  const { base, root } = fixture()
  symlinkSync(path.join(root, 'README.md'), path.join(root, 'linked.md'))
  const output = path.join(base, 'preview')
  assert.throws(
    () =>
      assemblePreview({
        root,
        output,
        entries: [{ source: 'linked.md' }],
        includeDefaults: false,
        generatedAt,
      }),
    /symlink/,
  )
  assert.throws(() => statSync(output), /ENOENT/)
})

function addFile(root, output, entry) {
  const args = ['--root', root, '--output', output, '--no-defaults', '--add', entry]
  return assemblePreview(parsePreviewArgs(args))
}

test('rejects private evidence through --add, renaming and a selected private root', () => {
  const { base, root } = fixture()
  const output = path.join(base, 'preview')
  const blocked = /private or generated path|blocked private-data filename/
  const folders = ['.work/evidence', 'docs/.WORK', '.data', 'private-data', 'telemetry-data', 'dist']
  for (const folder of folders) {
    const dir = path.join(root, folder)
    mkdirSync(dir, { recursive: true })
    writeFileSync(path.join(dir, 'capture.png'), 'synthetic capture')
    assert.throws(() => addFile(root, output, folder + '/capture.png=docs/safe.png'), blocked)
    assert.throws(() => addFile(root, output, 'README.md=' + folder + '/notes.md'), blocked)
    assert.throws(() => addFile(dir, output, 'capture.png=safe.png'), blocked)
  }
  for (const name of ['endpoint-live-example.png', 'spool.jsonl', 'device.conf', 'identity.json']) {
    writeFileSync(path.join(root, name), 'synthetic record')
    assert.throws(() => addFile(root, output, name + '=safe.txt'), blocked)
  }
  assert.throws(() => statSync(output), /ENOENT/)
})

test('rejects traversal and directory symlinks before creating any output', () => {
  const { base, root } = fixture()
  const output = path.join(base, 'preview')
  for (const entry of ['docs/../README.md', 'README.md=docs/../file.md', 'docs\\..\\README.md']) {
    assert.throws(() => addFile(root, output, entry), /traversal|escapes its root/)
  }
  const linked = path.join(root, 'linked')
  symlinkSync(path.join(root, 'docs'), linked, 'dir')
  assert.throws(() => addFile(root, output, 'linked/report.json'), /symlink/)
  assert.throws(() => addFile(linked, output, 'report.json'), /symlink/)
  const privateDir = path.join(root, '.work', 'evidence')
  mkdirSync(privateDir, { recursive: true })
  writeFileSync(path.join(privateDir, 'capture.png'), 'synthetic capture')
  symlinkSync(path.dirname(privateDir), path.join(root, 'alias'), 'dir')
  assert.throws(
    () => addFile(path.join(root, 'alias', 'evidence'), output, 'capture.png'),
    /private or generated path|symlink/,
  )
  assert.throws(() => statSync(output), /ENOENT/)
})

test('allows explicit synthetic media from a public source and a local output under .work', () => {
  const { root } = fixture()
  const media = path.join(root, 'docs', 'screenshots')
  const output = path.join(root, '.work', 'preview')
  mkdirSync(media)
  mkdirSync(path.dirname(output))
  const names = ['comparison.png', 'case.mp4']
  const args = ['--no-defaults']
  for (const name of names) {
    writeFileSync(path.join(media, name), 'synthetic media ' + name)
    args.push('--add', 'docs/screenshots/' + name + '=media/' + name)
  }
  const { manifest } = assemblePreview({ root, output, ...parsePreviewArgs(args) })
  assert.equal(manifest.files.length, names.length)
  for (const name of names) {
    const bytes = readFileSync(path.join(media, name))
    assert.deepEqual(readFileSync(path.join(output, 'media', name)), bytes)
  }
})

test('rejects private-data filenames in both sources and destinations', () => {
  const { base, root } = fixture()
  writeFileSync(path.join(root, 'credentials.json'), '{}\n')
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'source-name'),
        entries: [{ source: 'credentials.json' }],
        includeDefaults: false,
        generatedAt,
      }),
    /blocked private-data filename/,
  )
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'destination-name'),
        entries: [{ source: 'README.md', destination: 'evidence/runtime.log' }],
        includeDefaults: false,
        generatedAt,
      }),
    /blocked private-data filename/,
  )
})

test('rejects recognized credential material and absolute developer paths', () => {
  const { base, root } = fixture()
  const syntheticCredential = ['sk-', 'abcdefghijklmnopqrstuvwxyz', '123456'].join('')
  const syntheticHomePath = ['', 'Users', 'example', 'private', 'report.json'].join('/')
  writeFileSync(
    path.join(root, 'unsafe.md'),
    `OPENAI_API_KEY=${syntheticCredential}\n${syntheticHomePath}\n`,
  )
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'preview'),
        entries: [{ source: 'unsafe.md' }],
        includeDefaults: false,
        generatedAt,
      }),
    /blocked content marker/,
  )
})

test('rejects duplicate destinations before creating an output', () => {
  const { base, root } = fixture()
  const output = path.join(base, 'preview')
  assert.throws(
    () =>
      assemblePreview({
        root,
        output,
        entries: [
          { source: 'README.md', destination: 'same.txt' },
          { source: 'docs/report.json', destination: 'same.txt' },
        ],
        includeDefaults: false,
        generatedAt,
      }),
    /Duplicate preview destination/,
  )
  assert.throws(() => statSync(output), /ENOENT/)
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'case-collision'),
        entries: [
          { source: 'README.md', destination: 'Evidence.txt' },
          { source: 'docs/report.json', destination: 'evidence.txt' },
        ],
        includeDefaults: false,
        generatedAt,
      }),
    /Case-colliding preview destination/,
  )
})

test('refuses to overwrite a nonempty output directory', () => {
  const { base, root } = fixture()
  const output = path.join(base, 'preview')
  mkdirSync(output)
  writeFileSync(path.join(output, 'keep.txt'), 'preserve me\n')
  assert.throws(
    () =>
      assemblePreview({
        root,
        output,
        entries: entries(),
        includeDefaults: false,
        generatedAt,
      }),
    /already contains files/,
  )
  assert.equal(readFileSync(path.join(output, 'keep.txt'), 'utf8'), 'preserve me\n')
})

test('rejects path traversal, reserved output names and malformed CLI input', () => {
  const { base, root } = fixture()
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'traversal'),
        entries: [{ source: '../README.md' }],
        includeDefaults: false,
        generatedAt,
      }),
    /escapes its root/,
  )
  assert.throws(
    () =>
      assemblePreview({
        root,
        output: path.join(base, 'reserved'),
        entries: [{ source: 'README.md', destination: 'manifest.json' }],
        includeDefaults: false,
        generatedAt,
      }),
    /reserved/,
  )
  assert.throws(() => parsePreviewArgs(['--unknown']), /Unknown argument/)
  assert.deepEqual(parsePreviewArgs(['--no-defaults', '--add', 'README.md=public/README.md']), {
    entries: [{ source: 'README.md', destination: 'public/README.md' }],
    includeDefaults: false,
  })
})
