import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { evaluationCopy } from './fixture-model.mjs'

const relative = 'manifests/registry.ollama.ai/library/qwen2.5-coder'
function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'blue-soc-eval-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const input = join(root, 'models'),
    home = join(root, 'staging')
  for (const d of [home, join(input, 'blobs'), join(input, relative)])
    mkdirSync(d, { recursive: true, mode: 0o700 })
  const blob = (text) => {
    const digest = 'sha256:' + createHash('sha256').update(text).digest('hex')
    writeFileSync(join(input, 'blobs', digest.replace(':', '-')), text, { flag: 'wx' })
    return { digest, size: Buffer.byteLength(text) }
  }
  const info = { config: blob('configuration'), layers: [blob('synthetic weights')] }
  blob('private unrelated layer')
  const manifest = join(input, relative, '1.5b')
  writeFileSync(manifest, JSON.stringify(info))
  return { input, home, manifest, info }
}
test('evaluation uses an independent copy and excludes every unrelated blob', (t) => {
  const { input, home, manifest } = fixture(t)
  const copy = evaluationCopy(input, home)
  assert.equal(readdirSync(join(copy.path, 'blobs')).length, 2)
  const other = join(copy.path, relative, '1.5b')
  assert.deepEqual(readFileSync(manifest), readFileSync(other))
  writeFileSync(other, 'updated')
  assert.notDeepEqual(readFileSync(manifest), readFileSync(other))
  copy.cleanup()
  assert(!existsSync(copy.path))
  assert.equal(readdirSync(join(input, 'blobs')).length, 3)
})
test('invalid layers never leave a partial copy', (t) => {
  const { input, home, manifest, info } = fixture(t)
  const invalid = () => {
    assert.throws(() => evaluationCopy(input, home))
    assert.deepEqual(readdirSync(home), [])
  }
  const layer = join(input, 'blobs', info.layers[0].digest.replace(':', '-'))
  writeFileSync(layer, 'changed contents!')
  invalid()
  rmSync(layer)
  symlinkSync(manifest, layer)
  invalid()
  info.layers[0].digest = '../elsewhere'
  writeFileSync(manifest, JSON.stringify(info))
  invalid()
})
