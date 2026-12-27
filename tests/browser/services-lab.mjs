// Check read-only journeys first, then one deliberate assignment through
// the Team lab after its training case is created and before any proposal. No mocks, browser profiles or tokens
// are shared between visits.
import assert from 'node:assert/strict'
import { browse, withBrowser } from '../protection/browser.mjs'
import { editFromServices } from '../protection/case-edit.mjs'

const select = (base, name) => base.getByRole('combobox', { name, exact: true })
const expected = (field, present) => field.count().then((count) => assert.equal(count, present ? 1 : 0))
const scroll = (page) => page.locator('#main').evaluate((main) => main.scrollTop)

async function checkWorkspace(page, workspace) {
  const menu = select(page, 'Workspace')
  assert.equal(await menu.inputValue(), workspace)
  assert.deepEqual(await menu.locator('option').allTextContents(), [workspace])
}

// Take a read-only path into the existing case editor and then back via the
// application shell. This exercises a full page-component unmount and restore.
async function checkReturn({ page, service, button, label }) {
  await button('Log Explorer').click()
  await select(service, 'Route').selectOption('/api/login')
  await label('HTTP status').fill('401')
  await button('Apply filters').click()
  const rows = service.locator('.svc-records li')
  await rows.nth(11).waitFor()
  assert.equal(await rows.count(), 12, 'Six refused requests have two observations each')
  await button('Pause live updates').click()
  const chosen = rows.nth(6).getByRole('button')
  await chosen.click()
  await button('Open incident').click()
  const dialog = page.getByRole('dialog')
  await button('Investigate', dialog).waitFor()
  const offset = await scroll(page)
  assert.ok(offset > 0, 'The case must be opened from a scrolled record list')
  await button('Investigate', dialog).click()
  await service.waitFor({ state: 'hidden' })
  await page.locator('#main').getByRole('heading').first().waitFor()
  await button('Services', page).click()
  await button('Open incident').waitFor()
  assert.equal(await label('HTTP status').inputValue(), '401')
  assert.equal(await select(service, 'Route').inputValue(), '/api/login')
  assert.equal(await chosen.getAttribute('aria-current'), 'true')
  await button('Resume live').waitFor()
  // The related button can arrive after the list. A transient position
  // before focus restoration must not pass as a successful return.
  const entry = button('Open incident').and(page.locator(':focus'))
  await entry.waitFor()
  await page.waitForFunction(
    (top) => Math.abs(document.querySelector('#main').scrollTop - top) <= 2,
    offset,
  )
  assert.ok(
    await entry.evaluate((button) => {
      const box = button.getBoundingClientRect()
      return box.top >= 0 && box.bottom <= innerHeight
    }),
    'The keyboard target must stay in view without recentering the log',
  )
  const restored = await scroll(page)
  return { observations: await rows.count(), offset, restored }
}

async function checkRole(visit, user, caseID) {
  const { page, service, button } = visit
  const admin = user === 'admin'
  const analyst = user === 'analyst'
  const writes = []
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(request.method())
  })
  await checkWorkspace(page, 'svc-lab')
  const dialog = page.getByRole('dialog')
  await button('Review protection', dialog).waitFor()
  const href = '#services?workspace=svc-lab&service=shop&case=' + caseID
  assert.equal(await dialog.getByRole('link').getAttribute('href'), href)
  assert.equal(new URL(page.url()).hash, href)
  await expected(button('Compare rules and save a test', dialog), analyst || admin)
  await expected(dialog.getByText('Regression test', { exact: true }), analyst)
  if (user === 'viewer') {
    const scope = dialog.locator('.svc-analysis')
    const disclosure = scope.getByText('Case summary and evidence links', { exact: true })
    await disclosure.click()
    const paired = scope
      .locator('.svc-analysis-fact')
      .filter({ hasText: 'Sign-in refusals confirmed by the app and gateway' })
    await paired.locator('summary').click()
    assert.equal(await paired.locator('strong').innerText(), '6')
    assert.match(await paired.locator('small').innerText(), /Linked records · 12/)
    assert.equal(await paired.getByRole('link').count(), 4)
    assert.equal(await button('Ask local model', scope).count(), 0)
    await disclosure.click()
    await button('Inspect trigger record', dialog).click()
    const context = service.getByRole('complementary', { name: 'Event context' })
    const link = await context
      .getByRole('link', { name: 'Open record in a new tab' })
      .getAttribute('href')
    const params = new URLSearchParams(link.split('?')[1])
    const event = params.get('event')
    assert.match(event, /^[0-9a-f]{32}:svc-[0-9a-f]{64}$/)
    assert.equal(link, '#services?workspace=svc-lab&service=shop&event=' + encodeURIComponent(event))
    await context.getByText(event, { exact: true }).waitFor()
    await button('Back to incident', context).focus()
    await page.keyboard.press('Escape')
    await button('Review protection', dialog).waitFor()
    assert.equal(await dialog.getByRole('link').getAttribute('href'), href)
  }
  await button('Review protection', dialog).click()
  await service.getByRole('heading', { name: 'Login rate limit', exact: true }).waitFor()
  await expected(button('Propose limit'), analyst)
  await expected(button('Approve and apply'), false)
  await expected(button('Roll back limit'), false)
  await expected(button('Check in observation mode'), admin)
  if (analyst) {
    await button('Propose limit').click()
    assert.ok(await button('Confirm decision', dialog).isDisabled())
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
  }
  await expected(button('Add Infrastructure'), admin)
  await button('Infrastructure').click()
  const proxy = service.getByRole('article', { name: 'nginx', exact: true })
  await proxy.waitFor()
  await expected(button('Pause reader', proxy), admin)
  await expected(button('Revoke source', proxy), admin)
  await expected(button('Send test request'), admin)
  for (const name of ['example-nginx', 'example-app']) {
    const example = service.getByRole('article', { name, exact: true })
    await example.getByText(/Synthetic exercise/).waitFor()
    await expected(example.locator('input[type=file]'), false)
  }
  await button('Notifications').click()
  await service.getByText('duty · webhook', { exact: true }).waitFor()
  await expected(button('Preview route'), admin)
  await expected(button('Save route'), admin)
  await expected(button('Send test notification'), admin)
  if (user === 'viewer') await expected(button('Acknowledge'), false)
  const navigation = analyst ? await checkReturn(visit) : undefined
  await select(service, 'Service').selectOption('second')
  await service.getByText(/Paired requests counted once/).waitFor()
  await expected(button('Open incident'), false)
  await button('Active protection').click()
  await service.getByRole('heading', { name: 'Observation only', exact: true }).waitFor()
  await expected(button('Propose limit'), false)
  await expected(button('Check in observation mode'), false)
  assert.deepEqual(writes, [], 'Reading or dismissing a review must never submit it')
  return navigation
}

export async function verifyServiceRoles(lab, caseID) {
  assert.ok(lab.team, 'The role journey requires a disposable Team lab')
  assert.match(caseID, /^case-[a-f0-9]{24}$/)
  return withBrowser(async (browser) => {
    const roles = ['admin', 'analyst', 'approver', 'viewer']
    let recall
    for (const user of roles) {
      process.stderr.write('Checking isolated browser role ' + user + '\n')
      const result = await browse(lab, user, (visit) => checkRole(visit, user, caseID), {
        id: 'shop',
        browser,
        caseID,
      })
      if (user === 'analyst') recall = result
    }
    process.stderr.write('Checking isolated browser role other\n')
    await browse(
      lab,
      'other',
      async ({ page, service, button }) => {
        await checkWorkspace(page, 'svc-other')
        await service.getByRole('heading', { name: 'Services', exact: true }).waitFor()
        await expected(select(service, 'Service'), false)
        await expected(button('Open incident'), false)
        await expected(service.getByText(/shop\.test|second\.test|Sign-in refusals/), false)
        assert.ok(!(await service.innerText()).includes(caseID))
      },
      { browser },
    )
    const handoff = await editFromServices(lab, browser, caseID)
    return { roles: [...roles, 'other'], recall, handoff }
  })
}
