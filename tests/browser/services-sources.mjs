import assert from 'node:assert/strict'
import { register } from './services-receipt.mjs'
import { timed } from './services-availability.mjs'

const view = (page) => page.locator('label.svc-tools select')
const article = (page, id) => page.getByRole('article', { name: id, exact: true })
const focused = async (target) => {
  await target.waitFor()
  assert.ok(
    await target.evaluate((el) => el === document.activeElement),
    'Expected focus at the source action or status',
  )
}
const options = (ru) => ({
  width: 390,
  lang: ru ? 'ru' : 'en',
  theme: ru ? 'light' : 'dark',
  profile: 'team',
  role: 'admin',
})
const local = (ru) => (en, other) => (ru ? other : en)
const writes = (model) => model.calls.filter((c) => c.body)
const pending = (id) => ({
  id,
  mode: 'live',
  format: 'linux',
  resource: 'host',
  trusted_request_id: false,
  status: 'revoked',
  accepted: 0,
  duplicates: 0,
  invalid: 0,
  conflicts: 0,
  version: 'linux/1',
  first_at: '',
  last_at: '',
  checked_at: '',
  lag_ms: 0,
})

function history(model) {
  const [shop, second] = model.services
  shop.sources[1].status = 'paused'
  shop.sources[2].status = 'revoked'
  second.sources = [pending('old-device')]
}

export async function sourceHistory(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = local(ru)
    const { page, model } = await open(ctx, { ...options(ru), beforeOpen: history })
    await view(page).selectOption('infrastructure')
    const section = page.locator('details.svc-retired')
    const summary = section.locator('summary')
    await page
      .getByText(t('Current sources · 2', 'Действующие источники · 2'), { exact: true })
      .waitFor()
    await page
      .getByText(t('Source IDs used · 3 / 32', 'Занято ID источников · 3 / 32'), { exact: true })
      .waitFor()
    assert.equal(await section.evaluate((e) => e.open), false)
    await article(page, 'app').waitFor()
    const active = article(page, 'nginx')
    const initiate = pick(active, t('Revoke source', 'Отозвать источник'))
    const confirm = pick(active, t('Confirm revocation', 'Подтвердить отзыв'))
    await initiate.press('Enter')
    await focused(pick(active, t('Cancel', 'Отмена')))
    await page.keyboard.press('Escape')
    await focused(initiate)
    assert.equal(writes(model).length, 0)
    await initiate.press('Enter')
    await active.getByText(ru ? /устройства Fleet/ : /Fleet devices separately/).waitFor()
    await page.keyboard.press('Tab')
    await focused(confirm)
    await page.keyboard.press('Enter')
    const retired = article(section, 'nginx')
    await focused(
      retired.getByRole('status', { name: t('nginx · Revoked', 'nginx · Доступ отозван'), exact: true }),
    )
    assert.equal(await section.evaluate((e) => e.open), true)
    assert.equal(await summary.textContent(), t('Revoked sources · 2', 'Отозванные источники · 2'))
    assert.equal(await retired.getByRole('button').count(), 1)
    assert.equal(await initiate.count(), 0)
    assert.deepEqual(
      writes(model).map((c) => [c.path, c.body]),
      [['/services/shop/sources/nginx/revoke', {}]],
    )
    await layout(page, t('source-revoked', 'source-revoked-ru'))
    await pick(page, t('Refresh services', 'Обновить сервисы')).press('Enter')
    await retired.waitFor()
    await pick(retired, t('View logs', 'К записям')).press('Enter')
    await page.locator('.svc-records li').first().waitFor()
    const params = model.calls.filter((c) => c.path === '/services/shop/events').at(-1).params
    assert.equal(params.source_id, 'nginx')
    assert.equal(await page.locator('.svc-records li').count(), 1)
    await view(page).selectOption('infrastructure')
    if (!(await section.evaluate((e) => e.open))) await summary.press('Enter')
    await retired.waitFor()
    const service = page.getByRole('combobox', { name: t('Service', 'Сервис'), exact: true })
    await service.selectOption('second')
    await page.locator('label.svc-tools select:has(option[value="overview"]:checked)').waitFor()
    await view(page).selectOption('infrastructure')
    await page.getByText(ru ? /Все источники отозваны/ : /All sources are revoked/).waitFor()
    assert.equal(
      await section.evaluate((e) => e.open),
      false,
      'Do not carry expanded state between services',
    )
    await summary.press('Enter')
    await article(section, 'old-device').waitFor()
    assert.equal(await retired.count(), 0)
    assert.equal(writes(model).length, 1)
    await page.close()
  }
}

export async function sourceReadOnly(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, { ...options(true), role: 'viewer', beforeOpen: history })
  await view(page).selectOption('infrastructure')
  const retired = page.locator('details.svc-retired')
  const summary = retired.locator('summary')
  await summary.press('Enter')
  const linux = article(retired, 'linux')
  await linux.waitFor()
  await layout(page, 'retired-viewer-ru')
  assert.equal(await pick(page, 'Отозвать источник').count(), 0)
  assert.equal(await linux.getByRole('button').count(), 1)
  await summary.press('Enter')
  assert.equal(await retired.evaluate((el) => el.open), false)
  // A restored catalog starts collapsed, still carrying the revoked ID.
  await page.reload()
  await view(page).selectOption('infrastructure')
  assert.equal(await retired.evaluate((el) => el.open), false)
  await summary.press('Enter')
  await pick(linux, 'К записям').press('Enter')
  await page.getByText(/За этот интервал совпадений нет/).waitFor()
  assert.equal(
    model.calls.filter((c) => c.path === '/services/shop/events').at(-1).params.source_id,
    'linux',
  )
  assert.equal(writes(model).length, 0)
  await page.close()
}

const connect = '/services/shop/connect'

export function transaction(model, { allowed = true, omitReceipt = false } = {}) {
  const read = model.data
  model.data = (path, params, body, method) => {
    if (path !== connect) {
      const result = read(path, params, body, method)
      return path === '/services' && !body ? { ...result, atomic_connect: allowed } : result
    }
    assert.equal(method, 'POST')
    model.calls.push({ path, params: Object.fromEntries(params), body })
    const { create, service, sources } = body
    const target = create
      ? { ...service, sources: [], open_cases: 0, gateway: 'configured' }
      : model.services.find((item) => item.id === service.id)
    assert.ok(target)
    if (create) model.services.push(target)
    const registered = sources.map((s) => {
      const row = { ...pending(s.id), ...s, status: 'waiting', version: s.format + '/1' }
      delete row.confirm_local_check
      if (s.confirm_file_label) row.file_label = s.confirm_file_label
      delete row.confirm_file_label
      return row
    })
    target.sources.push(...registered)
    return { ...service, sources: omitReceipt ? [] : registered }
  }
}

async function review(page, pick, ru = false) {
  const t = local(ru)
  await pick(page, t('Add Infrastructure', 'Добавить инфраструктуру')).press('Enter')
  await pick(page, t('Review connection', 'Проверить подключение')).press('Enter')
  const submit = pick(page, t('Connect sources', 'Подключить источники'))
  await submit.waitFor()
  return {
    submit,
    approve: page.getByLabel(ru ? /есть разрешение на сбор/ : /I have permission to collect/),
  }
}

export async function atomicSetup(ctx, { open, pick, layout }) {
  const checks = [
    {
      service: 'shop',
      environment: 'production',
      source: 'shop-ready',
      format: 'availability',
      via: 'local-check',
      resource: 'app-node',
      lab: false,
    },
  ]
  const { page, model } = await open(ctx, {
    ...options(false),
    empty: true,
    fleet: true,
    checks,
    beforeOpen: transaction,
  })
  const { submit, approve } = await review(page, pick)
  await page.getByLabel('API · application · app · app-1', { exact: true }).check()
  await page.getByRole('checkbox', { name: /Local application check · shop-ready/ }).check()
  await approve.check()
  assert.ok(await submit.isDisabled())
  await page.getByLabel(/I authorize the recurring/).check()
  await layout(page, 'new-service-one-transaction')
  await submit.press('Enter')
  await article(page, 'nginx').waitFor()
  await article(page, 'app').waitFor()
  await article(page, 'shop-ready').waitFor()
  assert.deepEqual(
    writes(model).map((c) => c.path),
    [connect],
  )
  assert.deepEqual(writes(model)[0].body, {
    create: true,
    service: {
      id: 'shop',
      name: 'shop',
      domain: '',
      environment: 'production',
      owner: '',
      routes: ['/'],
    },
    sources: [
      { id: 'nginx', format: 'nginx', resource: 'nginx-1', mode: 'live', trusted_request_id: false },
      { id: 'app', format: 'app', resource: 'app-1', mode: 'live', trusted_request_id: false },
      {
        id: 'shop-ready',
        format: 'availability',
        resource: 'app-node',
        mode: 'live',
        trusted_request_id: false,
        confirm_local_check: true,
      },
    ],
  })
  await page.close()
}

export async function atomicLimits(ctx, { open, pick, layout }) {
  for (const atomic of [true, false]) {
    const ru = atomic
    const { page, model } = await open(ctx, {
      ...options(ru),
      beforeOpen: (data) => {
        data.services[0].sources = Array.from({ length: 31 }, (_, i) => pending('old-' + i))
        data.services[0].routes = ['/api/orders', '/', '/api/login']
        if (atomic) transaction(data)
      },
    })
    const { submit, approve } = await review(page, pick, ru)
    const app = page.getByLabel(/API · .* · app · app-1/)
    await app.check()
    await page.getByText(ru ? /Сократите выбор/ : /Reduce the selection/).waitFor()
    assert.ok(await approve.isDisabled())
    assert.ok(await submit.isDisabled())
    await layout(page, ru ? 'one-place-ru' : 'one-place')
    assert.equal(writes(model).length, 0)
    await app.uncheck()
    await approve.check()
    await submit.press('Enter')
    await article(page, 'nginx').waitFor()
    assert.equal(writes(model).length, 1)
    const [saved] = writes(model)
    const item = {
      id: 'nginx',
      format: 'nginx',
      resource: 'nginx-1',
      mode: 'live',
      trusted_request_id: true,
    }
    assert.equal(saved.path, atomic ? connect : '/services/shop/sources')
    assert.deepEqual(
      saved.body,
      atomic
        ? {
            create: false,
            service: {
              id: 'shop',
              name: 'Магазин',
              domain: 'shop.test',
              environment: 'production',
              owner: 'team-ops',
              routes: ['/api/orders', '/', '/api/login'],
            },
            sources: [item],
          }
        : item,
    )
    assert.equal(model.services[0].sources.length, 32)
    assert.equal(await page.locator('details.svc-retired').evaluate((e) => e.open), false)
    const full = await review(page, pick, ru)
    await page
      .getByText(ru ? /Все 32 ID этого сервиса заняты/ : /This service has used all 32 IDs/)
      .waitFor()
    assert.ok(await full.submit.isDisabled())
    assert.ok(await full.approve.isDisabled())
    assert.equal(writes(model).length, 1)
    await page.close()
  }
}

export async function atomicUnconfirmed(ctx, { open, pick, layout }) {
  for (const cause of ['lost', 'incomplete', 'unsupported', 'conflict']) {
    const { page, model } = await open(ctx, {
      ...options(false),
      empty: true,
      beforeOpen: (data) => {
        transaction(data, { allowed: cause !== 'unsupported', omitReceipt: cause === 'incomplete' })
        data.interrupt = (path) => cause === 'lost' && path === connect
        data.conflict = (path) => cause === 'conflict' && path === connect
      },
    })
    const requests = []
    page.on('request', (req) => {
      if (req.method() === 'POST') requests.push(new URL(req.url()).pathname)
    })
    const { submit, approve } = await review(page, pick)
    if (cause === 'unsupported') {
      await page.getByText(/service or connection settings changed/).waitFor()
      assert.ok(await approve.isDisabled())
    } else {
      await approve.check()
      await submit.press('Enter')
      await page.getByText(/refresh the list before trying again/).waitFor()
      if (cause === 'lost') await layout(page, 'unconfirmed-registration')
    }
    assert.ok(await submit.isDisabled())
    assert.deepEqual(requests, cause === 'unsupported' ? [] : ['/api/v1' + connect])
    assert.equal(model.services.length, ['lost', 'incomplete'].includes(cause) ? 1 : 0)
    await page.close()
  }
}

export async function sourceDelayed(ctx, { open, pick }) {
  // A read may observe a committed revocation before the POST reply.
  // The revoked row stays discoverable without stealing moved focus.
  const { page, model } = await open(ctx, options(false))
  const data = model.data
  const gate = Promise.withResolvers()
  const committed = Promise.withResolvers()
  model.data = async (path, ...args) => {
    const result = data(path, ...args)
    if (path.endsWith('/revoke')) {
      committed.resolve()
      await gate.promise
    }
    return result
  }
  try {
    await view(page).selectOption('infrastructure')
    const active = article(page, 'nginx')
    await pick(active, 'Revoke source').press('Enter')
    await pick(active, 'Confirm revocation').press('Enter')
    const timer = setTimeout(
      () => committed.reject(new Error('Revocation request did not reach the fixture')),
      4000,
    )
    try {
      await committed.promise
    } finally {
      clearTimeout(timer)
    }
    const refresh = pick(page, 'Refresh services')
    await refresh.press('Enter')
    const target = article(page.locator('details.svc-retired'), 'nginx')
    await target.getByText('Revoked', { exact: true }).waitFor()
    await focused(refresh)
    assert.equal(writes(model).length, 1)
  } finally {
    gate.resolve()
    await page.close()
  }
}

export async function atomicImport(ctx, { open, pick }) {
  const { page, model } = await open(ctx, {
    ...options(true),
    empty: true,
    fleet: true,
    beforeOpen: transaction,
  })
  for (const format of ['nginx', 'app']) {
    const row = await register(page, format, true, pick)
    await row.locator('input[type="file"]').waitFor({ state: 'attached' })
  }
  const changes = writes(model)
  assert.deepEqual(
    changes.map((c) => c.path),
    [connect, connect],
  )
  const input = {
    id: 'shop',
    name: 'Storefront',
    domain: '',
    environment: 'production',
    owner: '',
    routes: ['/api/orders'],
  }
  for (const [index, format] of ['nginx', 'app'].entries()) {
    assert.deepEqual(changes[index].body, {
      create: !index,
      service: input,
      sources: [
        {
          id: format + '-file',
          format,
          resource: format + '-node',
          mode: 'import',
          trusted_request_id: true,
        },
      ],
    })
  }
  await page.close()
}

export async function atomicReview(ctx, { open, pick }) {
  // A route change observed by the ordinary catalog poll invalidates
  // consent. Sending the reviewed definition is still a server check.
  await timed(ctx, async (isolated) => {
    const { page, model } = await open(isolated, {
      ...options(false),
      beforeOpen: (data) => {
        data.services[0].sources = []
        transaction(data)
      },
    })
    const { submit, approve } = await review(page, pick)
    await approve.check()
    assert.ok(await submit.isEnabled())
    model.services[0].routes.push('/new-route')
    await page.clock.fastForward(13000)
    await page.getByText(/service or connection settings changed/).waitFor()
    assert.ok(await submit.isDisabled())
    assert.ok(!(await approve.isChecked()))
    await pick(page, 'Back').press('Enter')
    await pick(page, 'Review connection').press('Enter')
    assert.ok(!(await approve.isChecked()))
    assert.equal(writes(model).length, 0)
  })
}

export async function atomicMany(ctx, { open, pick }) {
  // An operator may preconfigure more readers than any one service can take.
  const extra = Array.from({ length: 32 }, (_, i) => ({
    service: 'shop',
    environment: 'production',
    format: 'linux',
    source: 'reader-' + i,
    resource: 'alias-' + i,
    lab: false,
  }))
  const { page, model } = await open(ctx, {
    ...options(false),
    empty: true,
    fleet: true,
    checks: extra,
    beforeOpen: transaction,
  })
  const { submit, approve } = await review(page, pick)
  const check = (row) =>
    page.getByRole('checkbox', { name: `Linux server · ${row.source} · ${row.resource}`, exact: true })
  for (const row of extra) await check(row).check()
  await page.getByText(/Reduce the selection to 32 source IDs/).waitFor()
  assert.ok(await approve.isDisabled())
  assert.ok(await submit.isDisabled())
  assert.equal(writes(model).length, 0)
  await check(extra[1]).uncheck()
  await approve.check()
  await submit.press('Enter')
  await page.getByText('Current sources · 32', { exact: true }).waitFor()
  assert.deepEqual(
    writes(model).map((c) => c.path),
    [connect],
  )
  assert.deepEqual(
    writes(model)[0].body.sources.map((s) => s.id),
    ['nginx', ...extra.filter((_, i) => i !== 1).map((s) => s.source)],
  )
  await page.close()
}

export async function coverageHistory(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const t = local(ru)
    const retired = ['old-edge', 'old-api', 'old-node']
    const { page, model } = await open(ctx, {
      ...options(ru),
      beforeOpen: (data) => {
        const [nginx, app, linux] = data.services[0].sources
        data.services[0].sources = [
          ...retired.map((id) => ({ ...linux, id })),
          { ...nginx, id: 'archive', mode: 'import', status: 'imported' },
          { ...linux, status: 'paused' },
          { ...app, status: 'quiet' },
          nginx,
        ]
      },
    })
    await view(page).selectOption('infrastructure')
    for (const id of retired) {
      const row = article(page, id)
      await pick(row, t('Revoke source', 'Отозвать источник')).press('Enter')
      await pick(row, t('Confirm revocation', 'Подтвердить отзыв')).press('Enter')
      await row.getByText(t('Revoked', 'Доступ отозван'), { exact: true }).waitFor()
    }
    await view(page).selectOption('overview')
    const links = page
      .locator('aside .svc-links')
      .filter({ has: page.getByText('nginx', { exact: true }) })
    const labels = links.locator('li strong')
    await links.waitFor()
    assert.deepEqual(await labels.allTextContents(), ['nginx', 'app', 'linux'])
    await page
      .getByText(t('Live readers responding · 2', 'Активных источников · 2'), { exact: true })
      .waitFor()
    await layout(page, ru ? 'coverage-history-ru' : 'coverage-history')
    await links.getByRole('button').filter({ hasText: 'nginx' }).press('Enter')
    await page.locator('.svc-records li').first().waitFor()
    const last = model.calls.filter((c) => c.path === '/services/shop/events').at(-1)
    assert.equal(last.params.source_id, 'nginx')
    assert.equal(await page.locator('.svc-records li').count(), 1)
    // A stale source without a record leads to reader diagnostics.
    model.services[0].sources.push({
      ...pending('lagging'),
      status: 'offline',
      reason: 'reader_stopped',
    })
    await view(page).selectOption('overview')
    await pick(page, t('Refresh services', 'Обновить сервисы')).press('Enter')
    await links.getByText('lagging', { exact: true }).waitFor()
    assert.deepEqual(await labels.allTextContents(), ['lagging', 'nginx', 'app'])
    await links.getByRole('button').filter({ hasText: 'lagging' }).press('Enter')
    await article(page, 'lagging').waitFor()
    assert.equal(await view(page).inputValue(), 'infrastructure')
    assert.deepEqual(
      writes(model).map((c) => c.path),
      retired.map((id) => '/services/shop/sources/' + id + '/revoke'),
    )
    await page.close()
  }
}
