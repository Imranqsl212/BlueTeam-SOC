// Continue the private daily-service visit after both drafts have been checked.
import assert from 'node:assert/strict'
import { appendFile } from 'node:fs/promises'
import { until } from '../../ops/protection/processes.mjs'
import { browserStep } from '../protection/browser-step.mjs'

async function snapshot({ api, received }) {
  const { cases, tests, active_digest } = await api('/state')
  return {
    cases,
    tests,
    active_digest,
    checks: await api('/rule-impact'),
    filters: await api('/rule-impact/monitors'),
    deliveries: (await api('/services/site/notifications')).deliveries,
    received: [...received],
  }
}

export async function readOnlyHistory(page, site, visit) {
  const before = await snapshot(site)
  // Only the returning tab. An independent Operations reader confirms its own cursor.
  const writes = []
  const record = (request) => {
    if (request.method() !== 'GET') writes.push([request.method(), new URL(request.url()).pathname])
  }
  page.on('request', record)
  try {
    await visit()
    assert.deepEqual(await snapshot(site), before, 'Review changed the case, rules or delivery')
    assert.deepEqual(writes, [], 'Viewing a saved comparison must be read-only')
  } finally {
    page.off('request', record)
  }
}

export async function inspectHistory(page, { inputs, api }, ru, saved, id) {
  const history = page.locator('.impact-history')
  const row = history.locator('.impact-row[data-status=regression]')
  await row.press('Enter')
  const result = history.locator('.impact-result[data-status=regression]')
  const missed = result.locator('.impact-critical .impact-event').and(page.getByTitle(id))
  await missed.press('Enter')
  const evidence = result.locator('.impact-evidence')
  await evidence.locator('dd').getByText('503', { exact: true }).waitFor()
  assert.ok(saved.positive.includes(id))
  assert.equal(await result.locator('.impact-decision').count(), 0)
  const journal = evidence.locator('.impact-log-link a')
  const fragment = '#services?workspace=svc-site&service=site&event=' + encodeURIComponent(id)
  assert.equal(await journal.getAttribute('href'), fragment)
  const [log] = await Promise.all([page.context().waitForEvent('page'), journal.press('Enter')])
  try {
    await log.locator('.svc-context .svc-values').getByText(id, { exact: true }).waitFor()
    assert.equal(log.url(), new URL(fragment, page.url()).href)
  } finally {
    await browserStep('close-page', () => log.close())
  }
  await journal.and(page.locator(':focus')).waitFor()

  // Keep the historical comparison open while switching languages in the live UI.
  await page
    .getByRole('button', {
      name: ru ? 'Switch to English' : 'Переключить на русский',
      exact: true,
    })
    .press('Enter')
  await page.locator(ru ? 'html[lang=en]' : 'html[lang=ru]').waitFor()
  await evidence.getByText(ru ? 'Event evidence' : 'Доказательство', { exact: true }).waitFor()
  assert.equal(await row.getAttribute('aria-expanded'), 'true')

  // A new live position, outside the five-minute window and unrelated to the pair.
  const input = inputs.find((item) => item.source === 'backend')
  const count = (await api('/state')).count
  const extra = {
    id: 'app-basket-history',
    request_id: 'fb'.repeat(16),
    ts: new Date(Date.now() - 90 * 60000).toISOString(),
    route: '/api/basket',
    method: 'GET',
    status: 200,
    latency_ms: 27,
  }
  await appendFile(input.path, JSON.stringify(extra) + '\n')
  await until(async () => (await api('/state')).count === count + 1, 'live intake during review')

  await evidence.getByText(id, { exact: true }).waitFor()
  await evidence.locator('dd').getByText('503', { exact: true }).waitFor()
  const link = evidence.getByRole('link', {
    name: ru ? 'Open service log in a new tab' : 'Открыть журнал сервиса в новой вкладке',
    exact: true,
  })
  assert.equal(await link.getAttribute('href'), fragment)
  await evidence.locator('summary').press('Enter')
  await evidence
    .locator('details code')
    .filter({ hasText: /http_status_class .*4xx/ })
    .waitFor()
  await page.keyboard.press('Escape')
  await evidence.waitFor({ state: 'hidden' })
  await missed.and(page.locator(':focus')).waitFor()
}
