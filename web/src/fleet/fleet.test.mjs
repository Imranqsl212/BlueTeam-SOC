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
const { FleetWorkbench, TRANSPARENT_PROFILE_ID } = module.exports

const baseDraft = {
  workspaceID: 'team-a',
  label: 'server-01',
  os: 'macos',
  arch: 'arm64',
  profileID: 'transparent-local-v1',
  receiverMode: 'private_team',
}
const workspaces = [{ id: 'team-a', label: '<Primary team>' }]

function render(props = {}) {
  return renderToStaticMarkup(
    createElement(FleetWorkbench, {
      draft: baseDraft,
      workspaces,
      ...props,
    }),
  ).replace(/\s+/g, ' ')
}

test('render the English unavailable path without actionable fake controls or secrets', () => {
  assert.equal(TRANSPARENT_PROFILE_ID, baseDraft.profileID)
  const html = render({
    receiver: {
      url: 'http://127.0.0.1:8123',
      state: 'configured',
      tls: 'unavailable',
    },
    artifact: { state: 'not_prepared', signature: 'unavailable' },
    enrollment: { grant: 'unavailable', state: 'not_enrolled' },
    verification: { state: 'unavailable' },
    stages: [],
  })
  assert.match(html, /lang="en"/)
  assert.match(html, /Add a server/)
  assert.match(html, /&lt;Primary team&gt;/)
  assert.doesNotMatch(html, /<Primary team>/)
  assert.match(html, /A loopback address points back to this server/)
  assert.match(html, /role="alert"/)
  assert.match(html, /Enrollment is unavailable until the backend creates an explicit workspace grant/)
  assert.match(html, /No placeholder token is generated/)
  assert.match(html, /No command lines, environment variables, credentials, keystrokes/)
  assert.match(html, /Network and security-event collection are unsupported/)
  assert.match(html, /Records remain local until bounded rollover or operator deletion/)
  assert.match(html, /First genuine OS event/)
  assert.match(html, /A receiver check does not satisfy this step/)
  assert.match(html, /Rule evaluation/)
  assert.match(html, /Live UI delivery/)
  assert.match(html, /Revocation does not silently delete local data/)
  assert.doesNotMatch(html, /<button|type="password"|value="token-/)
  assert.doesNotMatch(html, /tabindex=/)
})

test('render a complete Russian path and keep receiver verification separate from OS evidence', () => {
  const observedAt = '2026-12-18T12:00:00Z'
  const stages = [
    ['receiver', 'receiver-check-1'],
    ['enrollment', 'endpoint-1'],
    ['heartbeat', 'heartbeat-7'],
    ['first_event', '<event-8>'],
    ['rule', 'alert-2:event-8'],
    ['ui_delivery', 'cursor-8'],
  ].map(([id, evidence]) => ({ id, state: 'complete', evidence, observedAt }))
  const html = render({
    locale: 'ru',
    draft: { ...baseDraft, receiverMode: 'always_on_tls' },
    receiver: {
      url: 'https://receiver.team.example',
      state: 'reachable',
      tls: 'verified',
    },
    localStorage: {
      statePath: '/private/synthetic/server-01',
      spoolCapBytes: 1_048_576,
      retention: 'До заполнения локального буфера или удаления оператором.',
    },
    artifact: {
      state: 'ready',
      path: '/private/synthetic/bluesoc-endpoint',
      sha256: 'a'.repeat(64),
      signature: 'verified',
    },
    enrollment: {
      grant: 'available',
      state: 'enrolled',
      endpointID: 'endpoint-1',
    },
    verification: {
      state: 'verified',
      observedAt,
      detail: 'TLS и авторизация приёмника подтверждены.',
    },
    stages,
    onDraftChange: () => {},
    onVerifyConnection: () => {},
  })
  assert.match(html, /lang="ru"/)
  assert.match(html, /Добавить сервер/)
  assert.match(html, /Проверено на контролируемом локальном источнике/)
  assert.match(html, /Endpoint с постоянным TLS/)
  assert.match(html, /1[\s\u00a0]048[\s\u00a0]576 байт/)
  assert.match(html, /Приёмник проверен/)
  assert.match(html, />Проверить приёмник</)
  assert.match(html, /Эта проверка не является реальным событием ОС/)
  assert.match(html, /Первое реальное событие ОС/)
  assert.match(html, /&lt;event-8&gt;/)
  assert.doesNotMatch(html, /<event-8>/)
  assert.match(html, /Удаление/)
  assert.doesNotMatch(html, /Настройте доступный серверу адрес|Недоступно/)
})

test('show only callbacks whose backend and artifact prerequisites are observable', () => {
  const common = {
    receiver: {
      url: 'https://receiver.team.example',
      state: 'configured',
      tls: 'verified',
    },
    enrollment: { grant: 'available', state: 'not_enrolled' },
    onPrepareArtifact: () => {},
    onRequestEnrollment: () => {},
    onVerifyConnection: () => {},
  }
  const missingArtifact = render({
    ...common,
    artifact: { state: 'not_prepared', signature: 'unavailable' },
  })
  assert.match(missingArtifact, /Prepare local artifact/)
  assert.doesNotMatch(missingArtifact, />Enroll server<|>Verify receiver connection</)

  const readyArtifact = render({
    ...common,
    artifact: {
      state: 'ready',
      path: '/private/synthetic/collector',
      sha256: 'b'.repeat(64),
      signature: 'verified',
    },
  })
  assert.match(readyArtifact, />Enroll server</)
  assert.doesNotMatch(readyArtifact, />Prepare local artifact<|>Verify receiver connection</)

  const enrolled = render({
    ...common,
    artifact: {
      state: 'ready',
      path: '/private/synthetic/collector',
      sha256: 'b'.repeat(64),
      signature: 'verified',
    },
    enrollment: { grant: 'available', state: 'enrolled' },
  })
  assert.match(enrolled, />Verify receiver connection</)
  assert.doesNotMatch(enrolled, />Enroll server</)
})
