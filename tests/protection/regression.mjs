import assert from 'node:assert/strict'
import { join } from 'node:path'
import { api, shop } from './client.mjs'
import { browse } from './browser.mjs'
import { noop } from './journey.mjs'
import { port, until } from '../../ops/protection/processes.mjs'

async function runDraft(send, test, guide) {
  assert.equal(test.positive.length, 6)
  assert.equal(test.negative.length, 12)
  const route = '/tests/' + test.id + '/run'
  const wrong = await send(route, { rule: guide.wrong_rule })
  assert.equal(wrong.pass, false)
  assert.deepEqual(wrong.missed, test.positive)
  assert.equal(wrong.unexpected.length, 0)
  const restored = await send(route, {})
  assert.ok(restored.pass)
  assert.deepEqual(restored.matches, test.positive)
  assert.equal(restored.missed.length + restored.unexpected.length, 0)
}

async function reviewInLite(lab, bundle, guide) {
  // The Team admin is intentionally unable to create private workspaces.
  // Open this sanitized string on a new, unconnected Lite server.
  const number = await port(new Set(Object.values(lab.ports)))
  const lite = { origin: 'http://127.0.0.1:' + number }
  const proc = lab.spawn('review', lab.commands.panel, [
    'serve',
    '-db',
    join(lab.root, 'panel', 'review.db'),
    '-port',
    String(number),
  ])
  try {
    await until(() => proc.running() && proc.state.output.includes(lite.origin), 'clean Lite review')
    const send = api(lite, 'local', 'demo-third-export')
    const inspect = await send('/bundles/inspect', bundle)
    assert.equal(inspect.count, 18)
    const open = await send('/bundles/open', bundle)
    assert.match(open.workspace, /^review-/)
    assert.deepEqual(open.test.positive, inspect.positive)
    assert.deepEqual(open.test.negative, inspect.negative)
    assert.deepEqual(open.matches, inspect.positive)
    const review = api(lite, 'local', open.workspace)
    await runDraft(review, open.test, guide)
    const again = await review('/bundles/preview', { id: open.test.id })
    assert.ok(bundle.data === again.data, 'noncanonical re-export')
  } finally {
    await lab.stop('review')
  }
}

export async function verifyRegression(lab, caseID, capture = noop) {
  const analyst = api(lab, 'analyst'),
    admin = api(lab)
  const path = shop + '/cases/' + caseID
  const current = await analyst(path)
  await analyst(
    '/cases/' + caseID,
    { version: current.case.version, disposition: 'closed' },
    200,
    'PATCH',
  )
  const closed = await analyst(path)
  assert.equal(closed.status, 'closed')
  const guide = await analyst(path + '/regression')
  assert.ok(guide.available)
  assert.equal(guide.positive, 6)
  assert.equal(guide.negative, 12)
  await browse(
    lab,
    'analyst',
    async (ui) => {
      const { page, button } = ui
      const dialog = page.getByRole('dialog')
      await dialog.getByText('Regression test', { exact: true }).click()
      await button('Save regression test', dialog).click()
      await dialog.getByText(/Required 6.*Excluded 12/).waitFor()
      await button('Try a nonmatching draft', dialog).click()
      await dialog.getByText(/Missed ·/).waitFor()
      await capture('missed', ui)
      await button('Run saved rule', dialog).click()
      await dialog.locator('strong[data-tone=ok]').filter({ hasText: 'Passed' }).first().waitFor()
      await capture('passed', ui)
    },
    { id: 'shop', caseID },
  )
  const { test, passed } = await analyst(path + '/regression', { snapshot: guide.snapshot })
  assert.ok(passed)
  await runDraft(analyst, test, guide)
  const bundle = await admin('/bundles/preview', { id: test.id })
  const { manifest } = JSON.parse(bundle.data)
  assert.equal(manifest.version, 2)
  assert.equal(manifest.event_count, 18)
  for (const original of [
    caseID,
    test.id,
    guide.snapshot,
    'Synthetic review marker',
    'svc-lab',
    'shop.test',
    '/api/login',
    ...closed.case.event_ids,
  ]) {
    assert.ok(!bundle.data.includes(original), 'operational data in review bundle')
  }
  await admin('/bundles/open', bundle, 403)
  await reviewInLite(lab, bundle, guide)
  const original = await analyst(path)
  assert.equal(original.case.version, closed.case.version)
  assert.equal(original.case.disposition, 'closed')
  await analyst('/cases/' + caseID, { version: closed.case.version, disposition: 'open' }, 200, 'PATCH')
  assert.equal((await analyst(path)).status, 'open')
  return {
    retained: 18,
    required: 6,
    excluded: 12,
    wrongDraftMissed: 6,
    restored: true,
    version: 2,
    openedInCleanLite: true,
    identicalReexport: true,
    closedAndReopened: true,
  }
}
