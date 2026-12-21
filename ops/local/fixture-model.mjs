// Make a private snapshot of the single approved local evaluation model.
// Ollama must never prune, update or serve other models from the source store.
import { createHash } from 'node:crypto'
import {
  closeSync,
  constants,
  copyFileSync,
  fstatSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { join } from 'node:path'

function checkFile(file, size) {
  const st = lstatSync(file)
  if (!st.isFile() || st.size !== size || st.uid !== process.getuid())
    throw Error('Expected an owned local model file')
}

function digest(file) {
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW)
  try {
    if (!fstatSync(fd).isFile()) throw Error('Expected a model blob')
    const buf = Buffer.alloc(1024 * 1024)
    const hash = createHash('sha256')
    let n
    while ((n = readSync(fd, buf, 0, buf.length, null))) hash.update(buf.subarray(0, n))
    return 'sha256:' + hash.digest('hex')
  } finally {
    closeSync(fd)
  }
}

export function evaluationCopy(models, home) {
  const destination = mkdtempSync(join(home, 'evaluation-'))
  const relative = 'manifests/registry.ollama.ai/library/qwen2.5-coder'
  const cleanup = () => rmSync(destination, { force: true, recursive: true })
  try {
    const src = join(models, relative, '1.5b')
    for (const dir of [models, join(models, 'blobs'), join(models, relative)]) {
      if (!lstatSync(dir).isDirectory()) throw Error('Invalid model store')
    }
    const st = lstatSync(src)
    if (st.size > 65536) throw Error('Unexpected model metadata')
    checkFile(src, st.size)
    const data = readFileSync(src)
    const manifest = JSON.parse(data)
    if (!Array.isArray(manifest.layers) || manifest.layers.length > 16)
      throw Error('Invalid test model manifest')
    mkdirSync(join(destination, relative), { recursive: true, mode: 0o700 })
    mkdirSync(join(destination, 'blobs'), { mode: 0o700 })
    let total = 0
    for (const entry of [manifest.config, ...manifest.layers]) {
      if (
        !/^sha256:[0-9a-f]{64}$/.test(entry?.digest) ||
        !Number.isSafeInteger(entry.size) ||
        entry.size < 1 ||
        (total += entry.size) > 2 ** 31
      )
        throw Error('Invalid local evaluation model layer')
      const name = join('blobs', entry.digest.replace(':', '-'))
      const from = join(models, name)
      checkFile(from, entry.size)
      const file = join(destination, name)
      copyFileSync(from, file, constants.COPYFILE_EXCL | constants.COPYFILE_FICLONE)
      if (digest(file) !== entry.digest) throw Error('Unexpected evaluation model digest')
    }
    writeFileSync(join(destination, relative, '1.5b'), data, { flag: 'wx', mode: 0o600 })
    return { path: destination, cleanup }
  } catch (err) {
    cleanup()
    throw err
  }
}
