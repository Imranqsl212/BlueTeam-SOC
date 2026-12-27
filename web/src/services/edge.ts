import type { EventRecord } from '../api'
import type { Text } from './model'
import type { EdgeStats, Source } from './types'
import { instant, recordInstant } from './snapshot-time.ts'

// The local preparation command and the importer both allow only this
// profile. Keep the vendor's exact codes for filters and drill-downs.
const moduleLabels: Record<string, [string, string]> = {
  apishield: ['API Shield', 'API Shield'],
  apishieldschemavalidation: ['API schema validation', 'Проверка схемы API'],
  apishieldsequencemitigation: ['API sequence controls', 'Контроль последовательности API'],
  apishieldtokenvalidation: ['API token validation', 'Проверка токена API'],
  asn: ['Autonomous system', 'Автономная система'],
  bic: ['Browser Integrity Check', 'Проверка целостности браузера'],
  botfight: ['Bot checks', 'Проверка ботов'],
  botmanagement: ['Bot management', 'Управление ботами'],
  country: ['Country filter', 'Фильтр по стране'],
  dlp: ['Data loss prevention', 'Предотвращение утечек данных'],
  firewallcustom: ['Custom firewall rules', 'Пользовательские правила'],
  firewallmanaged: ['Managed firewall rules', 'Управляемые правила'],
  firewallrules: ['Firewall rules', 'Правила веб-фильтра'],
  hot: ['Hotlink Protection', 'Защита от внешних ссылок на файлы'],
  ip: ['IP filter', 'Фильтр по IP'],
  iprange: ['IP range filter', 'Фильтр по диапазону IP'],
  l7ddos: ['Application layer DDoS', 'DDoS на уровне приложений'],
  ratelimit: ['Rate limiting', 'Ограничение частоты'],
  securitylevel: ['Security level', 'Уровень защиты'],
  uablock: ['User agent filter', 'Фильтр User-Agent'],
  validation: ['Validation', 'Проверка'],
  waf: ['Web application firewall', 'Веб-фильтр'],
  zonelockdown: ['Zone access rules', 'Правила доступа к зоне'],
}

export const edgeSources = Object.keys(moduleLabels)
export function edgeModule(code: string, t: Text) {
  return Object.hasOwn(moduleLabels, code) ? t(...moduleLabels[code]) : ''
}

const actionLabels: Record<string, [string, string]> = {
  allow: ['Allow', 'Разрешение'],
  block: ['Block', 'Блокировка'],
  challenge: ['Challenge', 'Проверка'],
  jschallenge: ['JavaScript challenge', 'Проверка JavaScript'],
  log: ['Log', 'Запись в журнал'],
  connectionclose: ['Close connection', 'Закрытие соединения'],
  challengesolved: ['Challenge solved', 'Проверка пройдена'],
  challengebypassed: ['Challenge skipped', 'Проверка пропущена'],
  jschallengesolved: ['JavaScript challenge solved', 'Проверка JavaScript пройдена'],
  jschallengebypassed: ['JavaScript challenge skipped', 'Проверка JavaScript пропущена'],
  bypass: ['Bypass', 'Исключение'],
  managedchallenge: ['Managed challenge', 'Управляемая проверка'],
  managedchallengenoninteractivesolved: [
    'Managed challenge solved automatically',
    'Управляемая проверка пройдена автоматически',
  ],
  managedchallengeinteractivesolved: ['Interactive challenge solved', 'Интерактивная проверка пройдена'],
  managedchallengebypassed: ['Managed challenge skipped', 'Управляемая проверка пропущена'],
  precursorinterstitialpageissued: ['Interstitial page issued', 'Выдана промежуточная страница'],
  precursorinterstitialpagebypassed: ['Interstitial page skipped', 'Промежуточная страница пропущена'],
  precursorinterstitialpagesolved: [
    'Interstitial page solved',
    'Проверка на промежуточной странице пройдена',
  ],
  precursorinterstitialpageissuancewithheld: [
    'Interstitial page withheld',
    'Промежуточная страница не выдана',
  ],
}

export const edgeActions = Object.keys(actionLabels)

export function edgeAction(code: string, t: Text) {
  return Object.hasOwn(actionLabels, code) ? t(...actionLabels[code]) : ''
}

function fields(row: Record<string, unknown>) {
  return (
    typeof row.action === 'string' &&
    edgeActions.includes(row.action) &&
    typeof row.edge_source === 'string' &&
    edgeSources.includes(row.edge_source) &&
    typeof row.match_index === 'number' &&
    Number.isInteger(row.match_index) &&
    !Object.is(row.match_index, -0) &&
    row.match_index >= 0 &&
    row.match_index <= 65535
  )
}

function utc(value: unknown) {
  return typeof value === 'string' && value.endsWith('Z') && recordInstant(value) !== undefined
}

// Called on a parsed object after the JSON member count has ruled out
// repeated keys. The one number left after masking all strings is the
// match index. Preserve lexical checks even if the member name was escaped.
export function preparedDecision(row: Record<string, unknown>, line: string) {
  return (
    Object.keys(row).length === 6 &&
    row.kind === 'edge_decision' &&
    utc(row.ts) &&
    typeof row.id === 'string' &&
    /^[a-f0-9]{64}$/.test(row.id) &&
    fields(row) &&
    /:\s*(?:0|[1-9]\d{0,4})\s*[,}]/.test(line.replace(/"(?:[^"\\]|\\.)*"/g, '""'))
  )
}

export function edgeEvent(event: EventRecord) {
  return event.kind === 'edge_decision' && event.attrs?.reader === 'cloudflare/1' && fields(event.attrs)
}

type Period = { from: string; to: string }
export type EdgeScope = Period & {
  sources?: Pick<Source, 'format' | 'mode'>[]
  edge?: EdgeStats
}

// One imported decision contributes to both groupings. An inconsistent
// projection must not provide download content or a link to another period.
export function validEdge({ sources, edge, from, to }: EdgeScope) {
  const start = instant(from),
    end = instant(to)
  if (
    !edge ||
    !Number.isSafeInteger(edge.decisions) ||
    edge.decisions < 0 ||
    start === undefined ||
    end === undefined ||
    start > end ||
    !Array.isArray(sources) ||
    !sources.some((s) => s?.format === 'cloudflare' && s.mode === 'import') ||
    Object.keys(edge).length !== 3
  )
    return false
  function matches(map: Record<string, number>, allowed: string[], total: number) {
    if (!map || typeof map !== 'object' || Array.isArray(map)) return false
    let sum = 0
    for (const [code, count] of Object.entries(map)) {
      if (!allowed.includes(code) || !Number.isSafeInteger(count) || count <= 0) return false
      sum += count
      if (sum > total) return false
    }
    return sum === total
  }
  return (
    matches(edge.by_action, edgeActions, edge.decisions) &&
    matches(edge.by_source, edgeSources, edge.decisions)
  )
}
