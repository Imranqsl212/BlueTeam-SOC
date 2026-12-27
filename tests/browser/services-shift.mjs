import assert from 'node:assert/strict'

const path = '/services/workspaces/current/shift'
const caseID = 'case-' + '1'.repeat(24)
const trainingID = 'case-' + 'c'.repeat(24)
const empty = {
  open: 0,
  high: 0,
  unassigned: 0,
  pending: 0,
  failed: 0,
  unacknowledged: 0,
  opened: 0,
  corrected: 0,
  recovered: 0,
}
const denied = {
  name: 'Private service',
  domain: 'hidden.test',
  owner: 'shift-private',
  receiver: 'duty-target',
  actor: 'night-operator',
  proposer: 'private-analyst',
  token: 'not-exported',
  notes: ['Private analyst notes'],
}

// Deliberately return fields a current server omits. A validated handoff
// download must be rebuilt from the selected report schema.
function prepare(model) {
  const read = model.data
  const stage = { requests: [], patch: undefined, open: 1 }
  model.data = (name, params, body, method) => {
    if (name === '/services/second/cases/' + caseID) {
      const result = read(name, params, body, method)
      return {
        ...result,
        id: caseID,
        service: 'second',
        rule: 'service_stopped',
        example: false,
        route: '',
        reason: 'Second service case.',
        case: {
          ...result.case,
          id: caseID,
          host: 'second',
          notes: ['Case for the second service.'],
          alerts: [],
          event_ids: [],
        },
      }
    }
    if (name !== path) return read(name, params, body, method)
    assert.equal(method, 'GET')
    assert.ok(!body)
    const query = Object.fromEntries(params)
    stage.requests.push(query)
    const environment = query.environment || ''
    const at = Date.parse('2026-01-14T12:00:00Z') + 1000 * stage.requests.length
    const stamp = (ms) => new Date(ms).toISOString()
    const generated_at = stamp(at)
    const from = stamp(at - Number(query.minutes) * 60000)
    const to = stamp(at - 1).replace('999Z', '999999999Z')
    const services = model.services
      .filter((s) => !environment || s.environment === environment)
      .sort((a, b) => a.id.localeCompare(b.id))
      .map((service) => {
        const shop = service.id === 'shop'
        const cases = shop
          ? empty
          : {
              ...empty,
              open: stage.open,
              first_case_id: caseID,
              high: 1,
              unassigned: 1,
              pending: 2,
              failed: 1,
              unacknowledged: 3,
              corrected: 2,
              recovered: 4,
            }
        const training = !shop
          ? empty
          : { ...empty, open: 5, high: 4, first_case_id: trainingID, opened: 16, pending: 12 }
        return {
          service: service.id,
          environment: service.environment,
          owner_set: !!service.owner,
          live_readers: 3,
          responding_readers: shop ? 3 : 2,
          readiness: shop ? '' : 'down',
          checked_at: shop ? '' : stamp(at - 25000),
          cases,
          training,
          ...(shop
            ? {
                latest: {
                  case_id: trainingID,
                  training: true,
                  status: 'active',
                  created_at: stamp(at - 86400000),
                },
              }
            : {}),
        }
      })
    const expected = { workspace: model.state.workspace, environment, from, to, generated_at, services }
    stage.snapshot = expected
    const raw = structuredClone(expected)
    const first = raw.services[0]
    for (const field of [
      raw,
      first,
      first?.cases,
      first?.training,
      raw.services.find((s) => s.latest)?.latest,
    ]) {
      if (field) Object.assign(field, denied)
    }
    return stage.patch ? stage.patch(raw) : raw
  }
  return stage
}

async function reviewed(page, button, expected) {
  const ready = page.waitForEvent('download')
  await button.click()
  const file = await ready
  try {
    assert.equal(file.suggestedFilename(), 'blue-soc-svc-lab-handoff.json')
    let data = ''
    for await (const chunk of await file.createReadStream()) data += chunk
    assert.deepEqual(JSON.parse(data), expected)
    for (const value of [
      ...Object.values(denied),
      'team-ops',
      'shop.test',
      'second.test',
      'Магазин',
      'Review the correlated pair.',
    ]) {
      assert.ok(!data.includes(String(value)), 'unexpected identity or detail in handoff')
    }
  } finally {
    await file.delete()
  }
}

async function firstAction(page, name) {
  const button = page.getByRole('button', { name, exact: true })
  await button.waitFor()
  // Inspect the initial viewport before Playwright can scroll the action into view.
  assert.ok(
    await button.evaluate(async (element) => {
      await document.fonts.ready
      const bounds = element.getBoundingClientRect()
      const priority = element
        .closest('article')
        .querySelector('.svc-shift-cases')
        .getBoundingClientRect()
      return bounds.top >= 0 && bounds.bottom <= innerHeight && priority.bottom <= innerHeight
    }),
    'The first urgent case and its priority must be visible together',
  )
}

export async function shiftHandoff(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { role: 'viewer', profile: 'team', width: 1280 })
  const stage = prepare(model)
  await page.setViewportSize({ width: 1280, height: 720 })
  await pick(page, 'Reports').click()
  const scope = page.getByRole('combobox', { name: 'Report scope' })
  await pick(page, 'Download report JSON').waitFor()
  assert.equal(await scope.inputValue(), '')
  assert.equal(stage.requests.length, 0)
  await scope.selectOption('workspace')
  const download = pick(page, 'Download handoff JSON')
  await download.waitFor()
  assert.equal(await pick(page, 'Download report JSON').count(), 0)
  assert.deepEqual(stage.requests, [{ minutes: '15' }])
  const view = page.locator('.svc-handoff')
  await firstAction(page, 'Open first incident · second')
  const explanation = view.getByText('How to read the handoff', { exact: true })
  await explanation.press('Enter')
  const { from, to } = stage.snapshot
  await view.getByText('[' + from + ', ' + to + ']', { exact: true }).waitFor()
  await view.getByText(/The handoff omits names, domains, notes and receiver details/).waitFor()
  await explanation.press('Enter')
  const second = view.getByRole('article', { name: 'second · production' })
  const shop = view.getByRole('article', { name: 'shop · production' })
  await second.getByText('Local check failed', { exact: true }).waitFor()
  await second.getByText(/Open cases 1/).waitFor()
  await second.getByText(/Opened 0.*Corrected 2.*Recoveries 4/).waitFor()
  await shop.getByText(/Training · Latest recorded proposal/).waitFor()
  await shop.getByText(/Training cases · Open 5/).click()
  await pick(shop, 'Open training case · shop').waitFor()
  assert.equal(await pick(shop, 'Open first incident · shop').count(), 0)
  assert.deepEqual(await second.locator('.svc-facts dd').allTextContents(), ['2', '1', '3'])
  assert.ok(!(await view.innerText()).includes('night-operator'))
  await layout(page, 'handoff-team')
  stage.open = 3
  const snapshot = stage.snapshot
  await reviewed(page, download, snapshot)
  assert.equal(stage.requests.length, 1)
  await pick(page, 'Regenerate').click()
  await second.getByText(/Open cases 3/).waitFor()
  assert.notEqual(stage.snapshot.generated_at, snapshot.generated_at)
  assert.equal(stage.requests.length, 2)
  assert.ok(!model.calls.some((c) => c.params.case === 'workspace' || c.body))
  await page.close()
}

export async function shiftNavigation(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    lang: 'ru',
    theme: 'light',
    width: 390,
    role: 'viewer',
    profile: 'team',
  })
  const stage = prepare(model)
  await page.setViewportSize({ width: 390, height: 844 })
  await pick(page, 'Передача смены').press('Enter')
  await page.getByRole('heading', { name: 'Передача смены', exact: true }).waitFor()
  const download = pick(page, 'Скачать сводку JSON')
  await download.waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/report')).length, 0)
  const snapshot = stage.snapshot
  await firstAction(page, 'Открыть первое дело · second')
  await layout(page, 'handoff-mobile')
  const dialog = page.getByRole('dialog')
  const training = pick(page, 'Открыть учебное дело · shop')
  await page.getByText('Учебные дела · Открыто 5', { exact: true }).press('Enter')
  await training.press('Enter')
  await pick(dialog, 'Проверить запись срабатывания').press('Enter')
  await page
    .locator('.svc-context .svc-values')
    .getByText(model.state.cases[0].event_ids[1], { exact: true })
    .waitFor()
  await pick(page, 'К инциденту').press('Enter')
  await pick(dialog, 'Проверить запись срабатывания').waitFor()
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await training.waitFor()
  assert.ok(await training.evaluate((el) => document.activeElement === el))
  assert.equal(stage.requests.length, 1)
  const service = page.getByRole('combobox', { name: 'Сервис', exact: true })
  const openCase = pick(page, 'Открыть первое дело · second')
  await openCase.press('Enter')
  await dialog.getByText('Case for the second service.', { exact: true }).waitFor()
  assert.equal(await dialog.getByText('Review the correlated pair.', { exact: true }).count(), 0)
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await openCase.waitFor()
  assert.equal(await service.inputValue(), 'second')
  assert.ok(await openCase.evaluate((el) => document.activeElement === el))
  await reviewed(page, download, snapshot)
  assert.equal(stage.requests.length, 1)
  assert.equal(model.calls.filter((c) => c.path === '/services/second/cases/' + caseID).length, 1)
  await pick(page, 'К сервису · shop').click()
  await page.getByRole('heading', { name: 'Трафик', exact: true }).waitFor()
  assert.equal(await service.inputValue(), 'shop')
  assert.equal(await download.count(), 0)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

export async function shiftScope(ctx, { open, pick }) {
  const { page, model } = await open(ctx)
  const stage = prepare(model)
  model.services[1].environment = 'stage'
  await pick(page, 'Refresh services').click()
  const env = page.getByRole('combobox', { name: 'Environment', exact: true })
  await env
    .locator('option')
    .filter({ hasText: /^stage$/ })
    .waitFor({ state: 'attached' })
  await pick(page, 'Workspace handoff').click()
  const download = pick(page, 'Download handoff JSON')
  await download.waitFor()
  await env.selectOption('stage')
  await page.getByRole('article', { name: 'second · stage' }).waitFor()
  assert.equal(await page.getByRole('article', { name: 'shop · production' }).count(), 0)
  assert.deepEqual(stage.requests.at(-1), { minutes: '15', environment: 'stage' })
  await page.getByRole('combobox', { name: 'Period', exact: true }).selectOption('60')
  await page.getByText(/Changes during.*11:00:0/).waitFor()
  assert.deepEqual(stage.requests.at(-1), { minutes: '60', environment: 'stage' })
  await page.getByRole('combobox', { name: 'Period', exact: true }).selectOption('1440')
  await page.getByText(/Changes during.*2026-01-13 12:00:0.*UTC.*2026-01-14 12:00:0.*UTC/).waitFor()
  assert.deepEqual(stage.requests.at(-1), { minutes: '1440', environment: 'stage' })
  const alert = page.getByText(/handoff could not be verified/)
  stage.patch = (raw) => ({ ...raw, workspace: 'svc-other' })
  await pick(page, 'Regenerate').click()
  await alert.waitFor()
  assert.equal(await download.count(), 0)
  assert.equal(await page.locator('.svc-handoff').count(), 0)
  stage.patch = undefined
  await pick(page, 'Regenerate').click()
  await download.waitFor()
  await reviewed(page, download, stage.snapshot)
  model.deny = (name) => name === path
  await pick(page, 'Regenerate').click()
  await page.waitForFunction(() => window.revoked === true)
  assert.equal(await download.count(), 0)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}
