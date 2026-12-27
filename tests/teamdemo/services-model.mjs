// Opt-in. The operator owns a private, already running loopback model.
// This test never starts Ollama, reads a model store or pulls a model.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { browse, withBrowser } from '../protection/browser.mjs'
import { deployment } from './services-runner.mjs'
import { register, traffic, shop } from './services-scenario.mjs'

const model = 'qwen2.5-coder:1.5b'

async function visit(site, id, actor, enabled, browser) {
  await browse(
    site,
    actor,
    async ({ page }) => {
      const panel = page.locator('.svc-analysis')
      await panel.getByText('Case summary and evidence links', { exact: true }).click()
      await panel.getByText(/Sign-in refusals confirmed by the app and gateway/).waitFor()
      const ask = panel.getByRole('button', { name: 'Ask local model', exact: true })
      if (!enabled) {
        assert.equal(await ask.count(), 0)
        return
      }
      await panel.getByRole('combobox', { name: 'Review question' }).selectOption('gap')
      await ask.click()
      await panel.getByText('Verified selection · Limits of the evidence').waitFor({ timeout: 15000 })
      await panel.getByText(/Input tokens [1-9]\d* · Output tokens [1-9]\d*/).waitFor()
    },
    { id: 'shop', caseID: id, workspace: 'svc-ops', browser },
  )
}

test(
  'a real local selection preserves source links, scope, manual review and case history',
  { timeout: 150000 },
  async (t) => {
    const origin = process.env.BLUESOC_TEST_OLLAMA
    assert.ok(origin && process.env.BLUESOC_TEST_MODEL === model, 'Set both local test model settings.')
    const { launch } = await deployment(t)
    const site = await launch({ OLLAMA_ORIGIN: origin }, true)
    await register(site)
    const issue = await traffic(site)
    const path = shop + '/cases/' + issue.id
    const endpoint = path + '/analysis'
    const analyst = site.as('analyst')
    const viewer = site.as('viewer')
    const stage = site.as('stage-owner', 'svc-stage')
    const original = (await analyst(path)).case
    const brief = await analyst(endpoint)
    const { version, snapshot } = brief
    assert.equal(brief.model, model)
    assert.equal(brief.provider, 'built-in')
    assert.equal(brief.workspace, 'svc-ops')
    assert.equal(brief.service, 'shop')
    assert.equal(brief.case_id, issue.id)
    assert.equal(version, original.version)
    assert.match(snapshot, /^[0-9a-f]{64}$/)
    assert.ok(!JSON.stringify(brief).includes(issue.note))
    for (const kind of ['cause', 'intent', 'impact']) assert.ok(brief.unknowns.includes(kind))
    const records = brief.facts.find((f) => f.kind === 'records')
    assert.deepEqual(records.event_ids, original.event_ids)
    const denied = brief.facts.find((f) => f.kind === 'paired_denials')
    assert.equal(denied.count, 6)
    assert.equal(denied.event_ids.length, 12)
    for (const f of brief.facts) assert.ok(f.event_ids.every((id) => original.event_ids.includes(id)))
    const input = { version, snapshot, question: 'gap' }
    assert.equal((await viewer(endpoint)).model, undefined)
    await viewer(endpoint, input, 403)
    await stage(endpoint, input, 403)
    await stage(endpoint, undefined, 404)
    assert.equal((await analyst('/state')).local_model, '')
    assert.deepEqual((await analyst('/providers')).profiles, [])
    await analyst('/questions/model', {}, 403)
    const alternative = brief.facts.some((f) =>
      ['successful_sign_ins', 'successful_orders', 'deployments'].includes(f.kind),
    )
    const topics = {
      lineage: 'evidence',
      contrast: alternative ? 'alternative' : 'evidence',
      gap: 'limits',
      next: 'limits',
    }
    for (const [question, expected] of Object.entries(topics)) {
      const answer = await analyst(endpoint, { version, snapshot, question })
      const { focus, usage, provider, question: key, ...proof } = answer
      assert.deepEqual({ ...proof, provider: brief.provider }, brief)
      assert.equal(provider, 'ollama-local')
      assert.equal(focus, expected)
      assert.equal(key, question)
      assert.equal(usage.model, model)
      assert.equal(usage.cost, null)
      assert.ok(usage.input_tokens > 0 && usage.output_tokens > 0 && usage.elapsed_ms >= 0)
      t.diagnostic(
        [
          question,
          focus,
          usage.input_tokens + ' in',
          usage.output_tokens + ' out',
          usage.elapsed_ms + ' ms',
        ].join(' / '),
      )
    }
    await withBrowser(async (browser) => {
      await visit(site, issue.id, 'analyst', true, browser)
      await visit(site, issue.id, 'viewer', false, browser)
    })
    assert.deepEqual((await analyst(path)).case, original)
    assert.equal(site.list('shop').length, 1)
    await site.stop()
    // Even with the environment set a standard launch must not enable inference.
    const manual = await launch({ OLLAMA_ORIGIN: origin })
    const read = manual.as('analyst')
    assert.equal((await read(endpoint)).model, undefined)
    assert.deepEqual((await read(endpoint)).facts, brief.facts)
    await read(endpoint, input, 403)
    assert.deepEqual((await read(path)).case, original)
    await withBrowser((browser) => visit(manual, issue.id, 'analyst', false, browser))
    await manual.stop()
    t.diagnostic(
      'Five verified selections. Viewer and manual restart have no model. Evidence and notes unchanged.',
    )
  },
)
