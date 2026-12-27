// Local fixtures for the rule comparison UI. The service calculation itself
// is independently checked against real events by server tests.
import assert from 'node:assert/strict'

export function tuningFixture(manage) {
  const profiles = new Map()
  const previews = new Map()
  let version = 0
  const revision = () => (++version).toString(16).padStart(64, '0')
  function current(service) {
    if (!profiles.has(service))
      profiles.set(service, {
        revision: revision(),
        min_denied: 4,
        min_errors: 3,
        changed_at: '',
        actor: '',
        can_change: manage,
      })
    return profiles.get(service)
  }
  const state = {
    expired: false,
    empty: false,
    truncated: false,
    current,
    reply(service, operation, body) {
      const active = current(service)
      if (!operation) {
        assert.equal(!!body, false)
        return active
      }
      assert.ok(manage && active.can_change)
      const { min_denied, min_errors } = body
      assert.ok(Number.isSafeInteger(min_denied) && min_denied >= 4 && min_denied <= 20)
      assert.ok(Number.isSafeInteger(min_errors) && min_errors >= 3 && min_errors <= 20)
      const request = { revision: active.revision, min_denied, min_errors }
      if (operation === 'preview') {
        assert.deepEqual(body, request)
        const preview_id = 'sample-comparison-' + (previews.size + 1)
        const expires_at = new Date(Date.now() + (state.expired ? -1000 : 60000)).toISOString()
        const outcome = (rule, route, count, minimum, proposed) => {
          const before = count >= minimum,
            after = count >= proposed
          return {
            rule,
            route,
            requests: 8,
            training: false,
            before,
            after,
            reason: before === after ? 'unchanged' : after ? 'lowered_minimum' : 'raised_minimum',
          }
        }
        const rows = state.empty
          ? []
          : [
              outcome('auth_denials', '/api/login', 6, active.min_denied, min_denied),
              outcome('api_errors', '/api/orders', 4, active.min_errors, min_errors),
              {
                rule: 'auth_denials',
                route: '/api/login',
                training: true,
                requests: 8,
                before: true,
                after: true,
                reason: 'training',
              },
            ]
        previews.set(preview_id, { service, request, expires_at })
        return {
          ...request,
          preview_id,
          expires_at,
          observations: rows.length * 8,
          truncated: state.truncated,
          rows,
        }
      }
      assert.equal(operation, 'apply')
      const checked = previews.get(body.preview_id)
      assert.equal(checked.service, service)
      assert.ok(Date.parse(checked.expires_at) > Date.now())
      assert.deepEqual(checked.request, request)
      assert.deepEqual(body, { ...request, preview_id: body.preview_id, confirm: true })
      Object.assign(active, {
        revision: revision(),
        min_denied,
        min_errors,
        changed_at: new Date().toISOString(),
        actor: 'operator',
      })
      return active
    },
  }
  return state
}

async function openRules(page) {
  const mobile = page.locator('.svc-tools select')
  if (await mobile.isVisible()) await mobile.selectOption('incidents')
  else await page.getByRole('button', { name: /^Incidents/ }).click()
  await page.getByText('Detection rules', { exact: true }).click()
  await page.locator('.svc-tuning > summary').click()
}

export async function tuneThresholds(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'admin', width: 390, theme: 'light' })
  await openRules(page)
  const profile = model.tuning.current('shop')
  const original = profile.revision
  const denied = page.getByRole('spinbutton', { name: /Minimum sign-in refusals/ })
  const errors = page.getByRole('spinbutton', { name: /Minimum 5xx responses/ })
  const compare = pick(page, 'Compare thresholds')
  const apply = pick(page, 'Apply thresholds')
  const consent = page.getByLabel(/I reviewed these thresholds for shop/)
  const posts = () => model.calls.filter((c) => !!c.body)
  assert.equal(await denied.inputValue(), '4')
  assert.equal(await errors.inputValue(), '3')
  assert.ok(await compare.isDisabled())
  await denied.fill('21')
  await page.getByText(/Use a whole number/).waitFor()
  assert.ok(await compare.isDisabled())
  await denied.fill('7')
  await errors.fill('5')
  assert.equal(posts().length, 0)
  await compare.click()
  await page.getByText('Matching rule and route pairs · 2 → 0').waitFor()
  await page.getByText('Matching rule and route pairs · 1 → 1').waitFor()
  assert.ok(await apply.isDisabled())
  await consent.check()
  await denied.fill('8')
  await apply.waitFor({ state: 'detached' })
  assert.equal(posts().length, 1)
  await denied.fill('7')
  await compare.click()
  await apply.waitFor()
  assert.equal(await consent.isChecked(), false)
  await layout(page, 'rule-thresholds-mobile')
  await consent.check()
  await apply.click()
  const verified = page.getByText(/Thresholds saved and verified/)
  await verified.waitFor()
  assert.deepEqual(
    posts().map((c) => c.path.split('/').at(-1)),
    ['preview', 'preview', 'apply'],
  )
  assert.equal(posts().at(-1).body.preview_id, 'sample-comparison-2')
  assert.notEqual(profile.revision, original)
  assert.equal(profile.min_denied, 7)
  assert.equal(profile.min_errors, 5)
  await page.locator('.svc-rule > summary').first().click()
  await page.getByText(/Service minimum for sign-in refusals/).waitFor()
  const raised = profile.revision
  await page.locator('.svc-tuning > summary').click()
  await pick(page, 'Use defaults').click()
  assert.equal(await denied.inputValue(), '4')
  assert.equal(await errors.inputValue(), '3')
  assert.equal(posts().length, 3)
  await compare.click()
  await page.getByText('Matching rule and route pairs · 0 → 2').waitFor()
  assert.ok(await apply.isDisabled())
  await consent.check()
  await apply.click()
  await page.locator('.svc-tuning > summary').filter({ hasText: 'Refusals 4 · 5xx 3' }).waitFor()
  await verified.waitFor()
  assert.ok(![raised, original].includes(profile.revision))
  assert.deepEqual(
    posts()
      .slice(-2)
      .map((c) => c.body.revision),
    [raised, raised],
  )
  assert.equal(posts().at(-1).body.preview_id, 'sample-comparison-3')
  assert.deepEqual([profile.min_denied, profile.min_errors], [4, 3])
  assert.ok(posts().every((c) => c.path.startsWith('/services/shop/rules/')))
  assert.ok(!page.url().includes('sample-comparison-'))
  assert.ok(
    !JSON.stringify(await page.evaluate(() => Object.entries(localStorage))).includes(
      'sample-comparison-',
    ),
  )
  await page.close()

  const view = await open(ctx, { role: 'analyst' })
  await openRules(view.page)
  await view.page.getByText(/Only the local operator/).waitFor()
  assert.equal(await pick(view.page, 'Compare thresholds').count(), 0)
  assert.equal(await view.page.getByRole('spinbutton').count(), 0)
  assert.equal(view.model.calls.filter((c) => c.body).length, 0)
  await view.page.close()
}

export async function staleComparison(ctx, { open, pick }) {
  const { page, model } = await open(ctx, { role: 'local' })
  await openRules(page)
  const denied = page.getByRole('spinbutton', { name: /Minimum sign-in refusals/ })
  const compare = pick(page, 'Compare thresholds')
  const apply = pick(page, 'Apply thresholds')
  const consent = page.getByLabel(/I reviewed these thresholds for shop/)
  model.tuning.expired = true
  await denied.fill('9')
  await compare.click()
  await page.getByText(/comparison expired/).waitFor()
  assert.equal(await apply.count(), 0)
  model.tuning.expired = false
  model.tuning.empty = true
  model.tuning.truncated = true
  await compare.click()
  await page.getByText(/No service windows to compare/).waitFor()
  await page.getByText(/Only part of the available history/).waitFor()
  assert.ok(await apply.isDisabled())
  const conflicts = []
  model.conflict = (path, body) => {
    assert.ok(path.endsWith('/rules/apply'))
    conflicts.push(body)
    return true
  }
  await consent.check()
  await apply.click()
  await page.getByText(/profile or comparison changed/).waitFor()
  assert.equal(await apply.count(), 0)
  assert.equal(conflicts.length, 1)
  model.conflict = undefined
  await pick(page, 'Reload thresholds').click()
  await page.locator('.svc-tuning > summary').click()
  assert.equal(await denied.inputValue(), '4')
  assert.equal(await apply.count(), 0)
  assert.equal(model.calls.filter((c) => c.path.endsWith('/rules/apply')).length, 0)
  await page.close()
}
