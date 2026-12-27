// Identical node and source aliases can appear on two authorized sites.
// The fixture never connects to a proxy or reads a real file.
import assert from 'node:assert/strict'

const field = (page, name) => page.getByLabel(name, { exact: true })
const selector = (page, name) => page.getByRole('combobox', { name, exact: true })
const writes = (model) => model.calls.filter((call) => call.body)

export async function sharedProxy(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'admin',
    profile: 'team',
    fleet: true,
    width: 1280,
    checks: [
      {
        service: 'shop',
        environment: 'production',
        source: 'shop-only',
        resource: 'app-1',
        format: 'app',
        lab: false,
      },
    ],
  })
  const second = selector(page, 'Service').locator('option[value="second"]')
  await second.waitFor({ state: 'attached' })
  model.services.splice(1, 1)
  await pick(page, 'Refresh services').click()
  await second.waitFor({ state: 'detached' })
  const first = structuredClone(model.services[0])
  await pick(page, 'Add Infrastructure').press('Enter')
  await page.getByRole('radio', { name: /Website · Nginx/ }).check()
  await selector(page, 'Service and source').selectOption({ label: 'second · production · nginx' })
  await page.locator('#svc-reader-binding').getByText('nginx-1', { exact: true }).waitFor()
  await pick(page, 'Review connection').press('Enter')
  const destination = page.getByRole('region', { name: 'HTTP record destination' })
  await destination.getByText('svc-lab / second / production', { exact: true }).waitFor()
  await destination.getByText('nginx → nginx-1', { exact: true }).waitFor()
  await destination.getByText(/Never import a shared proxy log/).waitFor()
  await destination.getByText(/Several sites behind one proxy/).press('Enter')
  await destination.getByText(/default Lite VPS profile covers one site/).waitFor()
  assert.equal(await page.getByLabel(/shop-only/).count(), 0)
  assert.equal(await field(page, 'Service ID').inputValue(), 'second')
  assert.ok(await field(page, 'Service ID').evaluate((input) => input.readOnly))
  assert.equal(await field(page, 'Environment').inputValue(), 'production')
  await field(page, 'Service name').fill(first.name)
  await field(page, 'Domain (optional)').fill('second.test')
  await page.getByRole('textbox', { name: /Route templates, one per line/ }).fill('/api/login')
  const consent = page.getByLabel(/I have permission/)
  await consent.check()
  await field(page, 'API · application · app · app-1').check()
  assert.ok(!(await consent.isChecked()))
  await destination.getByText('app → app-1', { exact: true }).waitFor()
  const trust = page.getByLabel(/Only this gateway can reach the application/)
  assert.ok(!(await trust.isChecked()))
  await consent.check()
  await trust.check()
  assert.ok(!(await consent.isChecked()))
  assert.ok(await pick(page, 'Connect sources').isDisabled())
  await layout(page, 'same-proxy-review')
  assert.equal(writes(model).length, 0)
  await consent.check()
  await pick(page, 'Connect sources').press('Enter')
  await second.waitFor({ state: 'attached' })
  await page.getByText(/Waiting for the first accepted record/).waitFor()
  assert.deepEqual(model.services[0], first)
  assert.deepEqual(
    writes(model).map(({ path, body }) => [path, body.id, body.resource, body.trusted_request_id]),
    [
      ['/services', 'second', undefined, undefined],
      ['/services/second/sources', 'nginx', 'nginx-1', true],
      ['/services/second/sources', 'app', 'app-1', true],
    ],
  )
  assert.equal(writes(model)[0].body.domain, 'second.test')
  assert.deepEqual(writes(model)[0].body.routes, ['/api/login'])

  const request = structuredClone(model.activity[0])
  request.id = 'c'.repeat(32) + ':svc-' + 'f'.repeat(64)
  request.attrs.service = 'second'
  request.attrs.latency_ms = 0
  model.activity.push(request)
  await pick(page, 'Log Explorer').click()
  await page.locator('.svc-records li button').first().click()
  const details = page.locator('.svc-context .svc-values')
  await details.getByText(request.id, { exact: true }).waitFor()
  await details.getByText('HTTP latency', { exact: true }).waitFor()
  await details.getByText('0 ms', { exact: true }).waitFor()
  assert.equal(await page.locator('.svc-records li').count(), 1)
  assert.ok(!model.calls.some(({ path }) => path === '/services/shop/events'))
  assert.equal(writes(model).length, 3)
  await page.close()
}

export async function matchingNames(ctx, { open, pick, layout }) {
  const { page, model } = await open(ctx, {
    role: 'admin',
    profile: 'team',
    fleet: true,
    lang: 'ru',
    theme: 'light',
    width: 390,
  })
  const services = selector(page, 'Сервис')
  const name = model.services[0].name
  model.services[1].name = name
  await pick(page, 'Обновить сервисы').click()
  await services
    .locator('option[value="second"]')
    .filter({ hasText: name })
    .waitFor({ state: 'attached' })
  await pick(page, 'Добавить инфраструктуру').press('Enter')
  await selector(page, 'К чему у вас есть доступ?').selectOption('import')
  assert.deepEqual(await services.locator('option').allTextContents(), [
    'Создать сервис',
    'shop · production · ' + name,
    'second · production · ' + name,
  ])
  await services.selectOption('second')
  await pick(page, 'Проверить подключение').press('Enter')
  await field(page, 'Псевдоним узла').fill('nginx-1')
  const destination = page.getByRole('region', { name: 'Получатель записей HTTP' })
  await destination.getByText('svc-lab / second / production', { exact: true }).waitFor()
  await destination.getByText('nginx-file → nginx-1', { exact: true }).waitFor()
  await destination.getByText(/Не загружайте общий журнал прокси/).waitFor()
  await destination.getByText(/Несколько сайтов за одним прокси/).press('Enter')
  await destination.getByText('docs/service-input.ru.md', { exact: true }).waitFor()
  await layout(page, 'same-names-import')
  await pick(page, 'Закрыть').press('Enter')
  assert.equal(writes(model).length, 0)
  await page.close()
}
