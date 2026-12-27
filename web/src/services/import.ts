import type { Format, SourceInput } from './types'
import type { Text } from './model'
import { compatibleExport, dockerNanos, exampleExport, exportFormat } from './exports.ts'
import { recordInstant } from './snapshot-time.ts'

export const fileLimit = 1024 * 1024
const http = ['method', 'route', 'status', 'request_id']
const auth = ['denied', 'success', 'admin_success', 'role_changed']
const unit = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}\.service$/
const process = /^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,63}$/

export function example(format: Format, path: string, ts = new Date().toISOString()) {
  if (format === 'availability') return ''
  if (exportFormat(format)) return exampleExport(format, ts)
  const request = { ts, method: 'GET', route: path, status: 200 }
  if (format === 'linux') return JSON.stringify({ ts, kind: 'service_start', unit: 'example.service' })
  if (format === 'nginx') return JSON.stringify({ ...request, request_time: 0.012, decision: 'PASSED' })
  return JSON.stringify({ ...request, latency_ms: 10 })
}

// Nginx, application and Linux inputs are flat objects. Keep the original
// spelling of numeric fields, including trailing zeroes in Nginx $msec.
// JSON.parse has already checked syntax. Match whole strings so an escaped
// key counts as the same member and a quoted number cannot pass for a number.
function flatFields(line: string) {
  const fields = new Map<string, string>()
  for (const token of line.matchAll(/("(?:\\.|[^"\\])*")\s*(:)?\s*([-+.\deE]*)/g)) {
    if (!token[2]) continue
    const name = JSON.parse(token[1])
    if (fields.has(name)) return
    fields.set(name, token[3])
  }
  return fields
}

// Follow serviceinput.timestamp exactly. $time_iso8601 can have no
// fraction. A nonzero fraction must agree with $msec down to the nanosecond.
function nginxInstant(time: bigint, raw: string | undefined) {
  if (raw === undefined) return time
  const parts = /^(\d{1,12})\.(\d{3})$/.exec(raw)
  if (!parts || time < 0n) return
  const second = BigInt(parts[1]) * 1000000000n
  const full = second + BigInt(parts[2]) * 1000000n
  if (time === second || time === full) return full
}

// Apply the same review before sending and when locating accepted records.
// No file text, identity or request ID is needed for the receipt.
export function reviewedPoint(line: string, source: SourceInput, routes: string[]) {
  let row: Record<string, unknown>
  try {
    row = JSON.parse(line)
  } catch {
    return
  }
  if (!row || Array.isArray(row) || typeof row !== 'object') return
  if (exportFormat(source.format)) {
    if (
      (source.format === 'cloudflare' && source.mode !== 'import') ||
      source.trusted_request_id ||
      !compatibleExport(source.format, row, line, (value) => recordInstant(value) !== undefined)
    )
      return
    if (source.format === 'cloudflare') return { kind: 'edge_decision', time: recordInstant(row.ts) }
    if (source.format === 'cloudtrail')
      return { kind: 'cloud_management', time: recordInstant(row.eventTime) }
    return 'log' in row
      ? { kind: 'container_log', time: recordInstant(row.time) }
      : { kind: 'container_' + row.Action, time: dockerNanos(line) }
  }
  const keys = Object.keys(row)
  const fields = flatFields(line)
  if (!fields || fields.size !== keys.length) return
  const only = (...extra: string[]) => keys.every((k) => ['ts', 'kind', 'id', ...extra].includes(k))
  const is = (field: string, pattern: RegExp) =>
    typeof row[field] === 'string' && pattern.test(row[field])
  const has = (field: string, values: string[]) =>
    typeof row[field] === 'string' && values.includes(row[field])
  const time = recordInstant(row.ts)
  if (time === undefined) return
  if ('id' in row && !is('id', /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/)) return
  if (source.format === 'linux') {
    const kind = row.kind
    if (typeof kind !== 'string') return
    if (has('kind', ['service_start', 'service_stop', 'service_failed'])) {
      if (!only('unit') || !is('unit', unit)) return
    } else if (has('kind', ['process_start', 'process_exit', 'process_observed'])) {
      if (!only('process') || !is('process', process)) return
    } else if (kind === 'login') {
      if (!only('auth') || !has('auth', auth)) return
    } else if (!only() || !has('kind', ['heartbeat', 'shutdown'])) return
    return { kind, time }
  }
  if (source.format !== 'app' && source.format !== 'nginx') return
  if (source.format === 'app' && row.kind === 'deploy')
    return only() ? { kind: 'deploy', time } : undefined
  if ('kind' in row && !has('kind', ['http', 'http_request'])) return
  if (
    !has('method', ['GET', 'POST', 'PUT', 'DELETE', 'PATCH', 'OPTIONS', 'HEAD', 'CONNECT', 'TRACE']) ||
    !has('route', routes) ||
    !/^[1-5]\d\d$/.test(fields.get('status') || '')
  )
    return
  if ('request_id' in row && (!source.trusted_request_id || !is('request_id', /^[a-f0-9]{32}$/))) return
  if (source.format === 'nginx') {
    if (
      !only(...http, 'request_time', 'decision', 'msec') ||
      typeof row.request_time !== 'number' ||
      !/^\d{1,5}(?:\.\d{1,3})?$/.test(fields.get('request_time') || '') ||
      row.request_time > 86400 ||
      ('decision' in row &&
        !has('decision', [
          '',
          '-',
          'PASSED',
          'DELAYED',
          'REJECTED',
          'DELAYED_DRY_RUN',
          'REJECTED_DRY_RUN',
        ]))
    )
      return
    const at = nginxInstant(time, fields.get('msec'))
    if (at !== undefined) return { kind: 'http_request', time: at }
    return
  }
  if (
    only(...http, 'latency_ms', 'auth') &&
    typeof row.latency_ms === 'number' &&
    row.latency_ms >= 0 &&
    row.latency_ms <= 86400000 &&
    (!('auth' in row) || has('auth', auth))
  )
    return { kind: 'http_request', time }
}

export function checkFile(input: string, source: SourceInput, routes: string[], t: Text) {
  if (source.format === 'availability')
    return {
      error: t('Local checks cannot be imported.', 'Локальные проверки нельзя загрузить из файла.'),
    }
  const encoder = new TextEncoder()
  if (encoder.encode(input).length > fileLimit)
    return { error: t('Select a file of 1 MiB or less.', 'Выберите файл размером до 1 МиБ.') }
  const lines = input.replace(/\r?\n$/, '').split(/\r?\n/)
  if (!input.trim() || lines.length > 500)
    return { error: t('Use 1–500 JSONL records.', 'Допустимо от 1 до 500 записей JSONL.') }
  for (let i = 0; i < lines.length; i++) {
    if (
      encoder.encode(lines[i]).length > 65536 ||
      reviewedPoint(lines[i], source, routes)?.time === undefined
    )
      return {
        error:
          t('Check line ', 'Проверьте строку ') +
          (i + 1) +
          (source.format === 'cloudflare'
            ? t(
                '. Select only the prepared JSONL from prepare-export. Keep the six fields unchanged. The original Logpush file stays on the source machine.',
                '. Выберите только подготовленный JSONL из prepare-export. Сохраните шесть полей без изменений. Исходный Logpush остаётся на исходном компьютере.',
              )
            : exportFormat(source.format)
              ? t(
                  '. Use only the reviewed export fields in the example. Remove unrelated metadata and private values. Limit each line to 64 KiB.',
                  '. Сверьте поля с примером экспорта. Удалите лишние данные и личные сведения. Лимит строки — 64 КиБ.',
                )
              : t(
                  '. Use the selected format and routes. Remove extra fields and untrusted request IDs. Limit each line to 64 KiB.',
                  '. Проверьте формат и маршруты. Удалите лишние поля и недоверенные ID запросов. Лимит строки — 64 КиБ.',
                )),
      }
  }
  return { count: lines.length, data: lines.join('\n') }
}
