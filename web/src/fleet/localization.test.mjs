import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'
import { fleetMessages, messagesFor } from './messages.ts'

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
const bundled = { exports: {} }
new Function('module', 'exports', 'require', outputFiles[0].text)(
  bundled,
  bundled.exports,
  createRequire(import.meta.url),
)
const { FleetWorkbench, TRANSPARENT_PROFILE_ID } = bundled.exports

const mixedWorkspace = 'Синяя команда DEV-01 <review>'
const mixedLabel = 'srv-RU-01'
const evidenceIDs = [
  'receiver-check:RU-01',
  'endpoint:RU-01',
  'heartbeat:RU-01',
  'event:RU-01/ABC',
  'rule:RU-01@rev-7',
  'cursor:RU-01.abcdef',
]

const baseProps = {
  draft: {
    workspaceID: 'workspace-ru-01',
    label: mixedLabel,
    os: 'macos',
    arch: 'arm64',
    profileID: TRANSPARENT_PROFILE_ID,
    receiverMode: 'same_machine',
  },
  workspaces: [{ id: 'workspace-ru-01', label: mixedWorkspace }],
  receiver: {
    url: 'http://127.0.0.1:8123',
    state: 'configured',
    tls: 'unavailable',
  },
  localStorage: {
    statePath: '/private/synthetic/данные-RU-01',
    spoolCapBytes: 4096,
    retention: 'Локально до заполнения буфера RU-01.',
  },
  artifact: { state: 'not_prepared', signature: 'unavailable' },
  enrollment: {
    grant: 'unavailable',
    state: 'not_enrolled',
    endpointID: 'endpoint:RU-01',
  },
  verification: { state: 'unavailable' },
  stages: ['receiver', 'enrollment', 'heartbeat', 'first_event', 'rule', 'ui_delivery'].map(
    (id, index) => ({
      id,
      state: 'complete',
      evidence: evidenceIDs[index],
      observedAt: '2026-12-18T12:00:00Z',
    }),
  ),
  onDraftChange: () => {},
}

function render(locale, overrides = {}) {
  return renderToStaticMarkup(
    createElement(FleetWorkbench, { ...baseProps, locale, ...overrides }),
  ).replace(/\s+/g, ' ')
}

function assertControlsAreLabeled(html) {
  const controls = [...html.matchAll(/<(?:input|select)\b/g)].length
  const labelBlocks = [...html.matchAll(/<label\b[^>]*>[\s\S]*?<\/(?:label)>/g)]
  const labeledControls = labelBlocks.reduce(
    (count, match) => count + [...match[0].matchAll(/<(?:input|select)\b/g)].length,
    0,
  )
  assert(controls > 0, 'expected visible Fleet form controls')
  assert.equal(labeledControls, controls, 'every input and select must be enclosed by a label')
}

test('English and Russian dictionaries have exact nonempty key parity', () => {
  const english = Object.keys(fleetMessages.en).sort()
  const russian = Object.keys(fleetMessages.ru).sort()
  assert.deepEqual(russian, english)
  assert(english.length > 100, 'the test must cover the complete Fleet dictionary')
  for (const locale of ['en', 'ru']) {
    for (const [key, value] of Object.entries(fleetMessages[locale])) {
      assert.equal(typeof value, 'string', `${locale}.${key} must be a string`)
      assert(value.trim().length > 0, `${locale}.${key} must not be empty`)
      assert(!/\b(?:undefined|null)\b/.test(value), `${locale}.${key} contains a missing value`)
    }
  }
  assert.equal(messagesFor('ru').title, fleetMessages.ru.title)
  assert.equal(messagesFor('en').title, fleetMessages.en.title)
})

test('both locales give every visible form control an accessible label', () => {
  for (const locale of ['en', 'ru']) {
    const html = render(locale)
    assert.match(html, new RegExp(`lang="${locale}"`))
    assertControlsAreLabeled(html)
    assert.match(html, /aria-labelledby="[^"]+"/)
    assert.match(html, /<aside[^>]+aria-label="[^"]+"/)
  }
})

test('Russian rendering preserves technical identifiers, mixed names, and exact byte values', () => {
  const html = render('ru')
  assert.match(html, /lang="ru"/)
  assert.match(html, /Синяя команда DEV-01 &lt;review&gt;/)
  assert.doesNotMatch(html, /<review>/)
  assert.match(html, new RegExp(`value="${mixedLabel}"`))
  assert.match(html, /4[\s\u00a0]096 байт/)
  assert.match(html, /\/private\/synthetic\/данные-RU-01/)
  for (const id of evidenceIDs) assert(html.includes(id), `missing exact evidence ID ${id}`)
  assert(html.includes('endpoint:RU-01'), 'endpoint ID must remain exact')
  assert(html.includes('2026-12-18T12:00:00Z'), 'RFC3339 evidence time must remain exact')
})

test('preview status and corrections remain textual instead of color-only', () => {
  const stages = [
    { id: 'receiver', state: 'waiting' },
    { id: 'first_event', state: 'complete' },
    { id: 'rule', state: 'blocked', detail: 'predicate RU-01 failed' },
  ]
  for (const locale of ['en', 'ru']) {
    const html = render(locale, { stages })
    const badges = [...html.matchAll(/<span class="fleet-state" data-tone="[^"]+">([^<]+)<\/span>/g)]
    assert(badges.length >= 6, 'status colors must be paired with visible text labels')
    assert(badges.every((match) => match[1].trim().length > 0))
    assert.match(html, /class="fleet-correction">[^<]+/)
    assert.match(html, /predicate RU-01 failed/)
    assert.match(html, /role="status"/)
  }
})

test('long mixed content is escaped and unavailable preview exposes no fake actions', () => {
  const hostile = `Сервер-${'Я'.repeat(180)} <img src=x onerror=alert(1)> DEV-01`
  for (const locale of ['en', 'ru']) {
    const html = render(locale, {
      receiver: { ...baseProps.receiver, detail: hostile },
      workspaces: [{ id: 'workspace-ru-01', label: hostile }],
    })
    assert(html.includes('Сервер-'))
    assert(html.includes('DEV-01'))
    assert.match(html, /&lt;img src=x onerror=alert\(1\)&gt;/)
    assert.doesNotMatch(html, /<img\b/)
    assert.doesNotMatch(html, /<button\b/)
    assert.doesNotMatch(html, /type="password"|token-[A-Za-z0-9]/)
  }
})
