import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { createRequire } from 'node:module'

const { outputFiles } = await build({
  stdin: {
    contents: `
      export { Investigation } from './index'
      export { CaseNotes } from './CaseNotes'
      export { Replay, Graph } from '../replay'
      export { Language } from '../language'
    `,
    resolveDir: import.meta.dirname,
    loader: 'tsx',
  },
  write: false,
  bundle: true,
  platform: 'node',
  format: 'cjs',
  loader: { '.css': 'empty' },
  external: ['react'],
  mainFields: ['module', 'main'],
})
const module = { exports: {} }
new Function('module', 'exports', 'require', 'localStorage', outputFiles[0].text)(
  module,
  module.exports,
  createRequire(import.meta.url),
  { getItem: () => null },
)
const { Investigation, CaseNotes, Replay, Graph, Language } = module.exports

const alert = { id: 'alert', event_id: 'later', revision: 'x', reason: 'hidden signal' }
const current = {
  id: 'case-id',
  workspace: 'synthetic',
  host: 'host',
  start: '2026-01-01T04:00:00Z',
  end: '2026-01-01T04:05:00Z',
  notes: ['unpublished note'],
  alerts: [alert],
  owner: '',
  disposition: 'open',
}
const earlier = {
  id: 'early',
  workspace: current.workspace,
  kind: 'login',
  attrs: { result: '<b>test</b>' },
  ts: current.start,
}
const later = {
  id: 'later',
  workspace: current.workspace,
  kind: 'process_start',
  attrs: { Image: 'C:\\Lab\\Future.exe' },
  ts: '2026-01-01T04:01:30Z',
}
function render(rewound) {
  return renderToStaticMarkup(
    createElement(Investigation, {
      state: { workspace: current.workspace, cases: [current] },
      current,
      selected: later.id,
      rewound,
      view: {
        events: rewound ? [earlier] : [earlier, later],
        alerts: rewound ? [] : [alert],
        nodes: [],
        edges: [],
      },
    }),
  )
}

test('show linked alerts and raw control on a complete view, escape untrusted text', () => {
  const html = render(false)
  assert.match(html, /alert-later/)
  assert.match(html, /Future\.exe/)
  assert.match(html, /hidden signal/)
  assert.match(html, />Raw</)
  assert.match(html, /&lt;b&gt;test&lt;\/b&gt;/)
  assert.doesNotMatch(html, /<b>test<\/b>/)
})
test('on rewind ignore later alerts, selection and notes retained in parent state', () => {
  const html = render(true)
  assert.match(html, /event-early/)
  assert.doesNotMatch(html, /alert-later|event-later|Future\.exe|hidden signal|unpublished note|>Raw</)
})

const russian = (component, props) =>
  renderToStaticMarkup(
    createElement(Language.Provider, { value: 'ru' }, createElement(component, props)),
  )

test('Russian investigation and note controls preserve source data and role restrictions', () => {
  const data = {
    ...later,
    workspace: current.workspace,
    attrs: {
      name: 'training-process',
      original: 'hidden-original-line',
      original_sha256: 'a'.repeat(64),
    },
    product: 'bluesoc-endpoint',
    hash: 'b'.repeat(64),
  }
  const view = { events: [data], alerts: [alert], edges: [], nodes: [], findings: [] }
  const props = {
    current,
    view,
    selected: data.id,
    state: { workspace: current.workspace, minutes: 5, cases: [current], role: 'analyst' },
  }
  const html = russian(Investigation, props)
  for (const text of [
    'Ответственный',
    'Статус',
    'Заметка по инциденту',
    'Сохранить изменения',
    'Дерево процессов',
    'Выводы',
    'Заметки',
    'Хронология',
    'Сравнить правила',
    'Поля',
    'Исходная запись',
    'Доказательства',
    'Сработало правило',
    'training-process',
    'hidden signal',
    'unpublished note',
  ]) {
    assert(html.includes(text), text)
  }
  assert.doesNotMatch(html, /hidden-original-line|Incident queue|Case note|Save changes|Compare rules/)
  const readOnly = russian(CaseNotes, { current, team: true, readOnly: true })
  assert.match(readOnly, /Только чтение/)
  assert.match(readOnly, /История решений/)
  assert.match(readOnly, /Обновить инцидент/)
  assert.doesNotMatch(readOnly, /<textarea|Сохранить изменения/)
  const rewound = russian(CaseNotes, { current, team: true, readOnly: false, rewound: true })
  assert.doesNotMatch(rewound, /unpublished note|История решений|<textarea/)
})

test('incomplete or off-workspace evidence cannot appear as a finding or an alert', () => {
  const view = {
    events: [earlier],
    alerts: [{ ...alert, event_id: earlier.id, evidence_ids: [earlier.id, later.id] }],
    findings: [{ claim: 'hidden conclusion', event_ids: [later.id] }],
    edges: [],
    nodes: [],
  }
  const props = {
    current,
    selected: earlier.id,
    rewound: true,
    state: { workspace: current.workspace, cases: [current] },
    view,
  }
  assert.doesNotMatch(
    russian(Investigation, props),
    /hidden signal|hidden conclusion|alert-early|unpublished note/,
  )
  view.events = [{ ...earlier, workspace: 'another' }]
  const conflict = russian(Investigation, props)
  assert.match(conflict, /Не удалось подтвердить/)
  assert.doesNotMatch(conflict, /event-early|hidden signal/)
})

test('a replay that spans midnight exposes the UTC date and localized transport controls', () => {
  const a = { ...earlier, ts: '2026-01-01T23:59:58.123456789Z' }
  const b = { ...later, ts: '2026-01-02T00:00:06.123456789Z' }
  const html = russian(Replay, { events: [a, b], until: b.ts })
  assert.match(html, /Дата в UTC/)
  assert.match(html, /2026-01-02 00:00:06.123456789 UTC/)
  for (const text of [
    'Перейти ко времени UTC',
    'На шаг назад',
    'На шаг вперёд',
    'Воспроизвести',
    'Вернуться в конец',
  ])
    assert(html.includes(text), text)
  const oneDay = russian(Replay, { events: [a], until: '' })
  assert.doesNotMatch(oneDay, /type="date"/)
  assert.match(
    russian(Graph, { view: { nodes: [], edges: [], events: [], alerts: [] } }),
    /На этот момент/,
  )
})
