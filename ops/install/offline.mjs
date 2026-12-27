// Produce a self-contained, single-platform Lite installer from the exact
// archive validated by the local packager. No tag or release URL is needed.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { lstatSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const targets = new Map([
  ['darwin-arm64', 'Darwin/arm64'],
  ['darwin-amd64', 'Darwin/x86_64'],
  ['linux-amd64', 'Linux/x86_64|Linux/amd64'],
  ['linux-arm64', 'Linux/aarch64|Linux/arm64'],
])
const digest = (bytes) => createHash('sha256').update(bytes).digest('hex')
const name = (target) => 'blue-soc-lite-' + target + '.tar.gz'
const reviewed = '615c4df8bf3d089ec0fcd423474ffbbf17c7f9d9283246cceeb25553429e1dbe'
const existing = '080669dc3fc9591f64a8bee89be3b62099e86e7b'

// Share the reviewed launch, verification and refusal logic with RC2. Only
// copy the offline branches. Any template edit needs an explicit review.
export function offlineInstaller(target, revision, checksum) {
  assert(targets.has(target), 'unknown Lite target')
  assert.match(revision, /^[0-9a-f]{40}$/u)
  assert.match(checksum, /^[0-9a-f]{64}$/u)
  const source = readFileSync(new URL('./lite.sh', import.meta.url), 'utf8')
  assert.equal(digest(source), reviewed, 'review the changed public installer first')
  const before = (token) => {
    const at = source.indexOf(token)
    assert(at >= 0 && source.lastIndexOf(token) === at, 'ambiguous template marker')
    return at
  }
  const header = source
    .slice(0, before('    case "$system/$machine"'))
    .replace('Lite preview.', 'Lite private candidate.')
    .replaceAll('sh lite.sh', 'sh install.sh')
    .replace('truncated download', 'truncated copy')
  const reserve = source.slice(before('    dest="$HOME/'), before('    if [ -n "$local_file" ]'))
  const verify = source
    .slice(before('    if command -v sha256sum'))
    .replace(existing, revision)
    .replace('v0.2.0-rc.2', 'private candidate ' + revision.slice(0, 12))
  const select = [
    '    case "$system/$machine" in',
    '        ' + targets.get(target) + ') platform=' + target + ' ;;',
    '        *) fail "This private kit requires ' + target + '." ;;',
    '    esac',
    '    expected=' + checksum,
    '    if [ -z "$local_file" ]; then',
    '        case "$0" in */*) parent=${0%/*} ;; *) parent=. ;; esac',
    '        local_file="$parent/' + name(target) + '"',
    '    fi',
    '    [ -f "$local_file" ] && [ ! -L "$local_file" ] || fail "Expected a local Lite archive."',
    '',
  ].join('\n')
  const script = header + select + reserve + '    cat < "$local_file" > "$archive"\n' + verify
  assert(!/https?:|curl|wget|v0\.2\.0-rc\.2/u.test(script))
  assert(script.includes(' = ' + revision + ' ]') && script.endsWith('install_blue_soc "$@"\n'))
  return script
}

export function writeKit(parent, target, revision, checksum) {
  const script = offlineInstaller(target, revision, checksum)
  const archive = join(parent, name(target))
  assert(lstatSync(parent).isDirectory() && lstatSync(archive).isFile(), 'expected a regular package')
  const data = readFileSync(archive)
  assert.equal(digest(data), checksum, 'packaged archive changed')
  const kit = mkdtempSync(join(parent, 'offline-' + target + '-'))
  try {
    const save = (file, bytes) => writeFileSync(join(kit, file), bytes, { flag: 'wx', mode: 0o600 })
    save(name(target), data)
    save('install.sh', script)
    save('SOURCE_REVISION', revision + '\n')
    save('one-command.txt', 'sh ./install.sh --start\n')
    const files = [name(target), 'install.sh', 'SOURCE_REVISION', 'one-command.txt']
    const hashes = files.map((file) => digest(readFileSync(join(kit, file))))
    assert.equal(hashes[0], checksum)
    assert.equal(hashes[1], digest(script))
    save('SHA256SUMS', files.map((f, i) => hashes[i] + '  ' + f + '\n').join(''))
    return { target, revision, kit, archive_sha256: checksum, installer_sha256: hashes[1] }
  } catch (error) {
    rmSync(kit, { recursive: true, force: true })
    throw error
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  process.umask(0o077)
  assert.equal(process.argv.length, 2, 'run node ops/install/offline.mjs after building both programs')
  const revision = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  const result = execFileSync(process.execPath, ['ops/local/package.mjs'], {
    encoding: 'utf8',
    env: { ...process.env, BLUE_SOC_PACKAGE_REVISION: revision },
  })
  // Use the digest returned by this build, even if a second invocation
  // replaced the pair before we read it. A mismatch aborts this kit.
  const match =
    /^Verified package contents release\/blue-soc-lite-([a-z0-9-]+)\.tar\.gz ([0-9a-f]{64})$/mu.exec(
      result,
    )
  assert(match, 'no package verification output')
  console.log(JSON.stringify(writeKit('release', match[1], revision, match[2])))
}
