export function archiveName(os: string, arch: string) {
  if (!['windows', 'linux', 'macos'].includes(os) || !['arm64', 'amd64'].includes(arch))
    throw new Error('Unsupported endpoint platform')
  return (
    'blue-soc-agent-' +
    (os === 'macos' ? 'darwin' : os) +
    '-' +
    arch +
    (os === 'windows' ? '.zip' : '.tar.gz')
  )
}

type Archive = Pick<File, 'name' | 'size' | 'arrayBuffer'>

export async function localArchiveDigest(file: Archive, name: string) {
  if (file.name !== name || file.size < 1 || file.size > 64 * 1024 * 1024)
    throw new Error('Expected the selected archive up to 64 MiB')
  const bytes = await file.arrayBuffer()
  if (bytes.byteLength !== file.size) throw new Error('File changed')
  const hash = await crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(hash), (v) => v.toString(16).padStart(2, '0')).join('')
}

// Allow a copied digest or exactly one checksum line for this platform.
// A hash supplied by the same download does not authenticate its publisher.
export function archiveMatch(expected: string, actual: string, name: string) {
  if (!expected && !actual) return 'unused'
  if (actual === 'pending' || actual === 'error') return actual
  const line = expected.trim().match(/^([0-9a-fA-F]{64})(?:[ \t]+\*?([^\s]+))?$/)
  if (!line || (line[2] && line[2] !== name)) return 'checksum'
  if (!actual) return 'missing'
  return actual === line[1].toLowerCase() ? 'match' : 'mismatch'
}
