import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { test } from 'node:test'
import { archiveMatch, archiveName, localArchiveDigest } from './archive.ts'

const name = 'blue-soc-agent-linux-arm64.tar.gz'
const other = 'blue-soc-agent-linux-amd64.tar.gz'
const digest = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'

test('select the exact installer filename for all six endpoint targets', () => {
  for (const [os, arch, expected] of [
    ['linux', 'arm64', name],
    ['linux', 'amd64', other],
    ['macos', 'arm64', 'blue-soc-agent-darwin-arm64.tar.gz'],
    ['macos', 'amd64', 'blue-soc-agent-darwin-amd64.tar.gz'],
    ['windows', 'arm64', 'blue-soc-agent-windows-arm64.zip'],
    ['windows', 'amd64', 'blue-soc-agent-windows-amd64.zip'],
  ]) {
    assert.equal(archiveName(os, arch), expected)
    assert.equal(archiveMatch(digest + '  ' + expected, digest, expected), 'match')
  }
  for (const [os, arch] of [
    ['darwin', 'amd64'],
    ['../linux', 'amd64'],
    ['linux', 'x86_64'],
    ['windows', 'arm64.zip'],
    ['macos', ''],
  ]) {
    assert.throws(() => archiveName(os, arch), /Unsupported endpoint platform/)
  }
})

test('hash the exact in-memory bytes and detect a one-byte change under the same name', async () => {
  assert.equal(await localArchiveDigest(new File(['abc'], name), name), digest)
  const bytes = Uint8Array.of(0x1f, 0x8b, 0x08, 0, 0xff, 0, 0x80)
  const reference = createHash('sha256').update(bytes).digest('hex')
  const original = new File([bytes], name)
  bytes[3] ^= 1
  const changed = new File([bytes], name)
  const actual = await localArchiveDigest(original, name)
  assert.equal(actual, reference)
  assert.equal(archiveMatch(reference, actual, name), 'match')
  assert.equal(archiveMatch(reference, await localArchiveDigest(changed, name), name), 'mismatch')
})

test('reject wrong names, empty files and oversized inputs before reading bytes', async () => {
  for (const [filename, size] of [
    [other, 1],
    [name + '.sha256', 1],
    [name.toUpperCase(), 1],
    [name, 0],
    [name, 64 * 1024 * 1024 + 1],
  ]) {
    const file = { name: filename, size, arrayBuffer: () => assert.fail('unexpected read') }
    await assert.rejects(localArchiveDigest(file, name), /selected archive up to 64 MiB/)
  }
})

test('check byte length after reading, including at the exact 64 MiB limit', async () => {
  const file = new File(['abc'], name)
  for (const size of [2, 4, 64 * 1024 * 1024]) {
    const snapshot = { name, size, arrayBuffer: () => file.arrayBuffer() }
    await assert.rejects(localArchiveDigest(snapshot, name), /File changed/)
  }
})

test('accept a bare SHA-256 or one text or binary checksum line for the selected file', () => {
  for (const expected of [
    digest,
    '  ' + digest.toUpperCase() + '\n',
    digest + '  ' + name + '\r\n',
    digest + ' *' + name,
    digest.toUpperCase() + '\t' + name,
  ]) {
    assert.equal(archiveMatch(expected, digest, name), 'match')
  }
})

test('reject malformed digests, foreign filenames, path prefixes and multiple entries', () => {
  for (const expected of [
    '',
    '   ',
    digest.slice(1),
    digest + '0',
    'z' + digest.slice(1),
    digest + '  ' + other,
    digest + ' *./' + name,
    digest + '  ' + name + '.zip',
    digest + '  ' + name + ' extra',
    digest + '\n' + name,
    digest + '  ' + name + '\n' + digest + '  ' + other,
  ]) {
    assert.equal(archiveMatch(expected, digest, name), 'checksum')
  }
})

test('distinguish unused, missing, pending and failed reads from checksum results', () => {
  assert.equal(archiveMatch('', '', name), 'unused')
  assert.equal(archiveMatch(digest, '', name), 'missing')
  assert.equal(archiveMatch('invalid', '', name), 'checksum')
  for (const input of ['', 'invalid', digest]) {
    assert.equal(archiveMatch(input, 'pending', name), 'pending')
    assert.equal(archiveMatch(input, 'error', name), 'error')
  }
})
