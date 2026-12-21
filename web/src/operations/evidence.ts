import type { EventRecord } from '../api'

export type EvidenceLink = { workspace: string; event: string; hash: string }

const prefix = '#operations?'
const digestPattern = /^[a-f0-9]{64}$/

// Keep the reference in the fragment. The receiving tab must still authorize
// the workspace and fetch its own copy of the event.
export function evidenceHref(link: EvidenceLink): string {
  const { workspace, event, hash } = link
  return prefix + new URLSearchParams({ workspace, event, hash })
}

export function parseEvidenceLink(fragment: string): EvidenceLink | undefined {
  if (!fragment.startsWith(prefix) || fragment.length > 2048) return
  const query = fragment.slice(prefix.length)
  try {
    decodeURIComponent(query)
  } catch {
    return
  }
  const params = new URLSearchParams(query)
  const workspace = params.get('workspace')
  const event = params.get('event')
  const hash = params.get('hash')
  if (
    params.size !== 3 ||
    !workspace ||
    !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(workspace) ||
    !event?.trim() ||
    event === '.' ||
    event === '..' ||
    /[\p{Cc}/\\]/u.test(event) ||
    new TextEncoder().encode(event).length > 512 ||
    !hash ||
    !digestPattern.test(hash)
  )
    return
  return { workspace, event, hash }
}

export type RecordDetail = { event: EventRecord; raw: string }
export type OriginalRecord = {
  text: string
  hash: string
  event: EventRecord
}

async function sha256(text: string): Promise<string> {
  const bytes = new TextEncoder().encode(text)
  const digest = await crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(digest), (n) => n.toString(16).padStart(2, '0')).join('')
}

// A reader wraps the source line in an ingestion record. Its two checksums
// cover different bytes, including original whitespace and Unicode.
export async function verifyOriginal(
  link: EvidenceLink,
  { event, raw }: RecordDetail,
): Promise<OriginalRecord | undefined> {
  if (
    !event ||
    event.workspace !== link.workspace ||
    event.id !== link.event ||
    event.hash !== link.hash ||
    typeof raw !== 'string' ||
    !raw ||
    (await sha256(raw)) !== link.hash
  )
    return

  const stored = JSON.parse(raw)
  if (!stored || typeof stored !== 'object' || Array.isArray(stored)) return
  if (stored.id !== undefined && stored.id !== event.id) return
  if (stored.workspace !== undefined && stored.workspace !== event.workspace) return
  if (stored.source !== undefined && stored.source !== event.source) return

  if (event.source === 'authenticated-endpoint' || (stored.reader && stored.original_sha256)) {
    const { original, original_sha256: hash } = stored
    if (
      typeof original !== 'string' ||
      !original ||
      !digestPattern.test(hash) ||
      original !== event.attrs?.original ||
      hash !== event.attrs?.original_sha256 ||
      (await sha256(original)) !== hash
    )
      return
    return { event, text: original, hash }
  }
  return { event, text: raw, hash: event.hash }
}
