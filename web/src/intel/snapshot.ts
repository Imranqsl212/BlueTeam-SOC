import type { EventRecord } from '../api'
import illustrative from './illustrative.json' with { type: 'json' }

const maxBytes = 64 * 1024
const maxEntries = 128
type Kind = 'domain' | 'sha256'
type Entry = {
  kind: Kind
  value: string
  source: string
  retrieved_at: string
  expires_at: string
  confidence: number
  signal: 'expected' | 'unexpected'
}

export class SnapshotError extends Error {
  readonly russian: string
  constructor(message: string, russian: string) {
    super(message)
    this.russian = russian
  }
}

function validValue(kind: unknown, value: unknown): value is string {
  if (typeof value !== 'string') return false
  if (kind === 'sha256') return /^[a-fA-F0-9]{64}$/.test(value)
  if (kind !== 'domain' || value.length > 253) return false
  const labels = value.split('.')
  return (
    labels.length > 1 &&
    /[a-zA-Z]/.test(labels.at(-1)!) &&
    labels.every((label) => /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/.test(label))
  )
}

// Only explicit indicator fields qualify. The record digest identifies the imported row.
export function observed({ attrs }: Pick<EventRecord, 'attrs'>) {
  return (['domain', 'artifact_sha256', 'sha256'] as const).flatMap((field) => {
    const kind: Kind = field === 'domain' ? 'domain' : 'sha256'
    const value = attrs[field]
    return validValue(kind, value) ? [{ field, kind, value }] : []
  })
}

function utc(value: unknown): value is string {
  if (typeof value !== 'string' || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(value)) return false
  const ms = Date.parse(value)
  return Number.isFinite(ms) && new Date(ms).toISOString() === value.slice(0, -1) + '.000Z'
}

function exactKeys(value: unknown, keys: string[]): value is Record<string, unknown> {
  return (
    !!value &&
    typeof value === 'object' &&
    !Array.isArray(value) &&
    Object.keys(value).length === keys.length &&
    keys.every((k) => Object.hasOwn(value, k))
  )
}

const fields = ['kind', 'value', 'source', 'retrieved_at', 'expires_at', 'confidence', 'signal']
function validEntry(row: unknown): row is Entry {
  return (
    exactKeys(row, fields) &&
    validValue(row.kind, row.value) &&
    typeof row.source === 'string' &&
    /^[a-zA-Z0-9][a-zA-Z0-9 _.,()-]{0,79}$/.test(row.source) &&
    row.source.trim() === row.source &&
    utc(row.retrieved_at) &&
    utc(row.expires_at) &&
    row.retrieved_at < row.expires_at &&
    typeof row.confidence === 'number' &&
    Number.isInteger(row.confidence) &&
    row.confidence >= 0 &&
    row.confidence <= 100 &&
    (row.signal === 'expected' || row.signal === 'unexpected')
  )
}

async function parse(file: Blob): Promise<Entry[]> {
  if (!file.size || file.size > maxBytes)
    throw new SnapshotError(
      'Choose a nonempty snapshot up to 64 KiB.',
      'Выберите непустой файл размером до 64 КиБ.',
    )
  let text: string
  let data: unknown
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
    data = JSON.parse(text)
  } catch {
    throw new SnapshotError(
      'Could not read the file as UTF-8 JSON.',
      'Не удалось прочитать JSON в кодировке UTF-8.',
    )
  }
  if (!exactKeys(data, ['version', 'entries']) || data.version !== 1 || !Array.isArray(data.entries)) {
    throw new SnapshotError(
      'Expected snapshot version 1 with an entries array.',
      'Нужен снимок версии 1 с массивом entries.',
    )
  }
  if (data.entries.length > maxEntries)
    throw new SnapshotError('Limit the snapshot to 128 entries.', 'В снимке допускается до 128 записей.')
  const seen = new Set<string>()
  const entries = data.entries.map((row, i) => {
    if (!validEntry(row))
      throw new SnapshotError(
        'Invalid snapshot entry ' + (i + 1) + '. Check fields and UTC dates.',
        'Ошибка в записи ' + (i + 1) + '. Проверьте поля и даты в UTC.',
      )
    const key = JSON.stringify([row.kind, row.value.toLowerCase(), row.source])
    if (seen.has(key))
      throw new SnapshotError(
        'Use one entry per source and indicator.',
        'Оставьте одну запись для каждой пары источника и индикатора.',
      )
    seen.add(key)
    return row
  })
  // JSON.parse overwrites repeated keys. Count property tokens before accepting the fixed shape.
  let keys = 0
  for (const token of text.matchAll(/"(?:[^"\\]|\\.)*"(\s*:)?/g)) if (token[1]) keys++
  if (keys !== 2 + fields.length * entries.length)
    throw new SnapshotError('Duplicate JSON keys are unsupported.', 'В JSON есть повторяющиеся ключи.')
  return entries
}

export async function check(file: Blob, indicators: ReturnType<typeof observed>, now = Date.now()) {
  // A training file can be renamed or given fresh exercise dates. Identify
  // individual examples by declared source and indicator, including in a mix.
  const entries = (await parse(file)).map((entry) => ({
    ...entry,
    training: illustrative.entries.some(
      (sample) =>
        entry.kind === sample.kind &&
        entry.source === sample.source &&
        entry.value.toLowerCase() === sample.value.toLowerCase(),
    ),
  }))
  if (entries.some((entry) => Date.parse(entry.retrieved_at) > now)) {
    throw new SnapshotError(
      'Retrieval is in the future. Check the source and local clock.',
      'Время получения ещё не наступило. Проверьте источник и часы устройства.',
    )
  }
  const results = indicators.map((indicator) => {
    const matches = entries
      .filter(
        (entry) =>
          entry.kind === indicator.kind && entry.value.toLowerCase() === indicator.value.toLowerCase(),
      )
      .map((entry) => ({
        ...entry,
        expired: Date.parse(entry.expires_at) <= now,
        ageSeconds: Math.floor((now - Date.parse(entry.retrieved_at)) / 1000),
      }))
    const signals = new Set(matches.filter((row) => !row.expired).map((row) => row.signal))
    const status = !matches.length
      ? 'No exact match'
      : !signals.size
        ? 'All matches expired'
        : signals.size > 1
          ? 'Conflicting signals'
          : 'Exact match'
    return { ...indicator, status, matches }
  })
  const trainingEntries = entries.filter((entry) => entry.training).length
  return { checked: new Date(now).toISOString(), entryCount: entries.length, trainingEntries, results }
}
