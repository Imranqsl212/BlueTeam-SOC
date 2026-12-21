import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'

const { outputFiles } = await build({
  entryPoints: [fileURLToPath(new URL('./index.tsx', import.meta.url))],
  write: false,
  bundle: true,
  platform: 'node',
  format: 'cjs',
  loader: { '.css': 'empty' },
  external: ['react'],
  mainFields: ['module', 'main'],
})
const module = { exports: {} }
new Function('module', 'exports', 'require', outputFiles[0].text)(
  module,
  module.exports,
  createRequire(import.meta.url),
)
const { OperationsConsole, formatAge, formatLatency, formatRate, severityShare, summarizeOperations } =
  module.exports

const snapshot = {
  observed_at: '2026-12-18T12:00:10Z',
  health: {
    workspace: 'synthetic-operations',
    source: 'authorized-local-tail',
    state: 'checkpointed',
    event_count: 24,
    alert_count: 3,
    cursor: '418',
    source_lines: 29,
    commit_count: 6,
    last_commit: '2026-12-18T12:00:09Z',
    last_event: '2026-12-18T12:00:08Z',
    transport_latency_ms: 12.5,
    event_delay_ms: 900,
    last_summary: { accepted: 4, duplicates: 1, invalid: 0, conflicts: 0 },
  },
  connection: {
    status: 'reconnecting',
    cursor: '418',
    reconnect_attempt: 2,
    retry_at: '2026-12-18T12:00:12Z',
    message: '<retry reason>',
  },
  throughput: { window_seconds: 10, event_count: 20, alert_count: 2 },
  latest_events: [
    {
      id: 'evt-24',
      ts: '2026-12-18T12:00:08Z',
      kind: '<process_start>',
      host: 'lab-arm64',
      source: 'authorized-local-tail',
    },
  ],
  alert_distribution: [
    { severity: 'high', count: 2 },
    { severity: 'low', count: 1 },
  ],
  endpoints: [
    {
      id: 'endpoint-1',
      name: 'Visible test endpoint',
      os: 'macOS arm64',
      status: 'online',
      last_seen: '2026-12-18T12:00:07Z',
      source: 'opt-in collector',
    },
  ],
  incidents: [
    {
      id: 'case-24',
      host: 'lab-arm64',
      started_at: '2026-12-18T11:59:50Z',
      alert_count: 3,
      disposition: 'open',
      owner: '',
    },
  ],
  detections: [
    {
      rule_id: 'rule-local-process',
      revision: 'sha256:example',
      alert_count: 3,
      last_match_at: '2026-12-18T12:00:08Z',
      evaluation_ms: 1.25,
    },
  ],
}

function render(props) {
  return renderToStaticMarkup(createElement(OperationsConsole, props)).replace(/\s+/g, ' ')
}

test('derive only measured operations values and preserve unavailable values', () => {
  assert.equal(formatRate(snapshot.throughput), '2 events/s')
  assert.equal(formatRate({ window_seconds: 0, event_count: 20 }), 'Unavailable')
  assert.equal(formatLatency(0), '0 ms')
  assert.equal(formatLatency(null), 'Unavailable')
  assert.equal(formatAge(snapshot.health.last_event, snapshot.observed_at), '2 s ago')
  assert.equal(severityShare(2, 3), '66.67%')
  assert.deepEqual(summarizeOperations(snapshot), {
    storedEvents: 24,
    storedAlerts: 3,
    committedBatches: 6,
    eventsPerSecond: 2,
    openIncidents: 1,
    onlineEndpoints: 1,
    severityTotal: 3,
  })
})

test('render reconnecting operations from snapshot data with escaped evidence', () => {
  const html = render({
    snapshot,
    onSelectEvent: () => {},
    onOpenIncident: () => {},
    onOpenDetection: () => {},
  })
  assert.match(html, /Reconnecting/)
  assert.match(html, /Resume cursor<\/dt><dd>418/)
  assert.match(html, /2 events\/s/)
  assert.match(html, /24<\/dd><small>Workspace scope/)
  assert.match(html, /12\.5 ms/)
  assert.match(html, /Visible test endpoint/)
  assert.match(html, /rule-local-process/)
  assert.match(html, /case-24/)
  assert.match(html, /aria-label="Open event evt-24"/)
  assert.match(html, /&lt;retry reason&gt;/)
  assert.match(html, /&lt;process_start&gt;/)
  assert.doesNotMatch(html, /<retry reason>|<process_start>/)
})

test('distinguish unavailable integrations from measured zero', () => {
  const html = render({
    snapshot: {
      ...snapshot,
      health: {
        ...snapshot.health,
        commit_count: null,
        source_lines: null,
        last_commit: null,
        last_summary: null,
        source_snapshot_stale: true,
      },
      connection: { status: 'live', cursor: '419' },
      throughput: null,
      latest_events: [],
      alert_distribution: null,
      endpoints: undefined,
      incidents: null,
      detections: null,
    },
  })
  assert.match(html, /No measured window/)
  assert.match(html, /No events have reached this live session/)
  assert.match(html, /Incident queue data is unavailable/)
  assert.match(html, /No endpoint count is inferred from events/)
  assert.match(html, /current alert data does not assign severity/)
  assert.match(html, /Live detection activity is unavailable/)
  assert.match(html, /newer live event arrived after this source-health snapshot/)
  assert.doesNotMatch(html, /0 endpoints|NaN|undefined/)
})

test('render accessible loading, error and revoked-access states', () => {
  assert.match(render({ loading: true }), /role="status"/)
  const failed = render({ error: '<request failed>', onRetry: () => {} })
  assert.match(failed, /role="alert"/)
  assert.match(failed, /Retry operations snapshot/)
  assert.match(failed, /&lt;request failed&gt;/)

  const revoked = render({
    snapshot: { ...snapshot, connection: { status: 'unauthorized', cursor: '418' } },
  })
  assert.match(revoked, /Access revoked/)
  assert.match(revoked, /Live delivery stopped/)
  assert.match(revoked, /aria-live="assertive"/)
})

test('require an explicit action before resetting a rejected cursor', () => {
  const html = render({
    snapshot: {
      ...snapshot,
      connection: {
        status: 'offline',
        cursor: '418',
        requires_resync: true,
        message: 'Review stored events before resynchronizing.',
      },
    },
    onResynchronize: () => {},
  })
  assert.match(html, /Review stored events before resynchronizing/)
  assert.match(html, /Resynchronize future delivery/)
})

test('Russian controls, time units and table headings preserve evidence identifiers', () => {
  const html = render({
    ru: true,
    snapshot,
    onSelectEvent() {},
    onOpenIncident() {},
    onOpenDetection() {},
    onOpenSearch() {},
  })
  for (const label of [
    'lang="ru"',
    'Мониторинг',
    'Повторное подключение',
    'Позиция возобновления',
    'Сохранено событий',
    'Сохранено оповещений',
    '2 соб./с',
    '12,5 мс',
    '18.12.2026 12:00:08 UTC',
    '2 с назад',
    'В сети',
    'Позиция сохранена',
    'Поиск по сохранённым событиям',
    'Очередь инцидентов',
    'Не назначен',
    'Состояние устройств',
    'Приоритет оповещений',
    'Высокий',
    'Срабатывания правил',
    'aria-label="Открыть событие evt-24"',
    'aria-label="Открыть инцидент case-24"',
    'aria-label="Открыть правило rule-local-process"',
    '&lt;process_start&gt;',
    'lab-arm64',
  ])
    assert.ok(html.includes(label), label)
  assert.doesNotMatch(html, /Open event|Unavailable|Reconnecting|<process_start>|<retry reason>/)
  assert.match(render({ snapshot }), /lang="en"/)
  assert.match(render({ snapshot }), /12\.5 ms/)
})

test('overflow regions are named and keyboard accessible without announcing every cursor', () => {
  const html = render({ snapshot })
  for (const section of ['events', 'incidents', 'endpoints', 'detections']) {
    const id = 'operations-' + section + '-heading'
    assert.ok(html.includes('aria-labelledby="' + id + '" aria-describedby="' + id + '-hint"'))
    assert.ok(html.includes('id="' + id + '-hint"'))
  }
  assert.match(html, /class="ops-table-wrap" role="region" tabindex="0"/)
  assert.match(html, /aria-atomic="true">.*?<\/div><dl><div><dt>Resume cursor/)
})

test('localize connection failures, disconnection recovery and stale cursor review', () => {
  const load = render({ ru: true, loading: true })
  assert.match(load, /Загружаем данные мониторинга/)
  assert.match(load, /aria-busy="true"/)
  assert.match(render({ ru: true, error: '<offline>', onRetry() {} }), /Повторить загрузку/)
  const renderConnection = (status, reason, ru = true) =>
    render({
      ru,
      snapshot: {
        ...snapshot,
        connection: { status, reason, requires_resync: reason === 'stale-cursor' },
      },
      onResynchronize() {},
      onRetry() {},
    })
  assert.match(renderConnection('reconnecting', 'network'), /Проверьте подключение к сети/)
  assert.match(renderConnection('offline', 'protocol-error'), /Подключиться снова/)
  const stale = renderConnection('offline', 'stale-cursor')
  assert.match(stale, /Проверьте сохранённые события/)
  assert.match(stale, /Возобновить поток с текущей позиции/)
  assert.doesNotMatch(stale, /Подключиться снова/)
  assert.match(
    renderConnection('offline', 'stale-cursor', false),
    /This cursor belongs to a different evidence snapshot. Review stored events before resynchronizing future delivery./,
  )
  const revoked = renderConnection('unauthorized')
  assert.match(revoked, /Доступ отозван/)
  assert.doesNotMatch(
    revoked,
    /418|evt-24|lab-arm64|rule-local-process|synthetic-operations|Подключиться снова/,
  )
})

test('explain missing endpoints and clock skew without reporting zero latency', () => {
  const view = (endpoint_state) =>
    render({
      ru: true,
      snapshot: {
        ...snapshot,
        endpoints: null,
        endpoint_state,
        health: { ...snapshot.health, transport_latency_ms: -200, event_delay_ms: -100 },
      },
    })
  assert.match(view('loading'), /Загружаем список устройств/)
  assert.match(view('unavailable'), /Повторим через пять секунд/)
  const html = view('outside-fleet')
  assert.match(html, /откройте пространство Fleet/)
  assert.match(html, /Проверьте часы источника/)
  assert.match(html, /Время события опережает приём/)
  assert.match(html, /Задержка доставки<\/dt><dd>Нет данных/)
  assert.equal(formatLatency(0, true), '0 мс')
  assert.equal(formatAge('2026-12-18T12:00:10.300Z', snapshot.observed_at, true), 'Опережение на <1 с')
})

test('measure a continuous subscription only and age out idle events', () => {
  const { measureWindow } = module.exports
  const arrivals = [
    { at: 3000, alerts: 2 },
    { at: 5000, alerts: 1 },
  ]
  assert.equal(measureWindow([], 1000, 1999), null)
  assert.equal(measureWindow(arrivals, 5000, 4000), null)
  assert.deepEqual(measureWindow(arrivals, 4000, 6000), {
    window_seconds: 2,
    event_count: 1,
    alert_count: 1,
  })
  assert.equal(formatRate(measureWindow(arrivals, 4000, 6000), true), '0,5 соб./с')
  assert.deepEqual(measureWindow(arrivals, 0, 66000), {
    window_seconds: 60,
    event_count: 0,
    alert_count: 0,
  })
  assert.equal(formatRate(measureWindow([], 0, 5000)), '0 events/s')
})

test('bilingual original links and row timing use only scoped metadata and avoid raw payloads', () => {
  const hash = 'f'.repeat(64)
  const row = {
    ...snapshot.latest_events[0],
    hash,
    id: 'qa+event #4',
    ingested: '2026-12-18T12:00:09Z',
    delay_ms: 125,
    received_ms: 351,
    attrs: { original: 'sensitive-fixture' },
  }
  for (const ru of [false, true]) {
    const html = render({ ru, snapshot: { ...snapshot, latest_events: [row] } })
    assert(
      html.includes(
        'href="#operations?workspace=synthetic-operations&amp;event=qa%2Bevent+%234&amp;hash=' +
          hash +
          '"',
      ),
    )
    assert(html.includes('data-event-id="qa+event #4" data-ingested="' + row.ingested + '"'))
    assert(html.includes(ru ? 'Оригинал qa+event #4' : 'Original qa+event #4'))
    assert(html.includes(ru ? 'До браузера 351 мс' : 'To browser 351 ms'))
    assert(html.includes(ru ? 'Задержка 125 мс' : 'Delay 125 ms'))
    assert(!html.includes('sensitive-fixture'))
  }
})
