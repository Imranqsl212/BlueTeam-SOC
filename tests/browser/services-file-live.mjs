// Invoked by make verify-protection-file. Every API response comes from
// the disposable Lite server. The receiver submits original synthetic data.
import assert from 'node:assert/strict'
import { browse, singleConnection } from '../protection/browser.mjs'

const [origin, step] = process.argv.slice(2)
let stage = 'start'
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
assert.ok(['register', 'review', 'restored'].includes(step))
const source = 'release_node'
const alias = 'release_marker'
const match = 'Matches approved value'
const different = 'Differs from approved value'
try {
  await browse(
    { origin },
    'admin',
    async ({ page, service, button }) => {
      const card = service.getByRole('article', { name: source, exact: true })
      if (step === 'register') {
        stage = 'select the approved reader'
        await button('Add Infrastructure').press('Enter')
        const wizard = service.locator('.svc-setup')
        await wizard.getByRole('radio', { name: /Linux server/ }).check()
        await wizard
          .getByRole('combobox', { name: 'Service and source' })
          .selectOption({ label: 'shop · production · release_node · Fleet' })
        await wizard.getByText(alias, { exact: true }).waitFor()
        stage = 'review separate consent'
        await button('Review connection').press('Enter')
        await wizard.getByLabel('Service name', { exact: true }).fill('Store')
        await wizard.getByLabel(/I have permission to collect/).check()
        const submit = button('Connect sources')
        assert.ok(await submit.isDisabled())
        await wizard.getByRole('checkbox', { name: /I authorize file checks/ }).check()
        stage = 'register without past observations'
        await singleConnection(page, 'shop', async () => {
          await submit.press('Enter')
          await card.getByText('Waiting for the first file check', { exact: true }).waitFor()
        })
      } else {
        stage = 'open infrastructure'
        if (step === 'review') {
          await page.locator('label.svc-tools select').selectOption('infrastructure')
        } else {
          const nav = service.getByRole('navigation', { name: 'Service tools' })
          await button('Infrastructure', nav).press('Enter')
        }
        stage = 'read the persisted observation'
        await card.getByText(step === 'review' ? different : match, { exact: true }).waitFor()
        await button('File check results', card).press('Enter')
        stage = 'check the scoped journal after duplicate submissions'
        const records = service.locator('.svc-records')
        const rows = records.locator('li[data-event-id]')
        const count = step === 'review' ? 2 : 3
        await rows.nth(count - 1).waitFor()
        assert.equal(await rows.count(), count)
        const ids = await rows.evaluateAll((list) => list.map((row) => row.dataset.eventId))
        assert.equal(new Set(ids).size, count)
        await rows
          .first()
          .getByText(alias + ' · ' + (step === 'review' ? different : match), { exact: true })
          .waitFor()
        const trigger = rows.filter({ hasText: alias + ' · ' + different })
        assert.equal(await trigger.count(), 1)
        stage = 'follow the original trigger on a new visit'
        await trigger.getByRole('button').press('Enter')
        const context = page.locator('.svc-context')
        await context.locator('.svc-values').getByText(alias, { exact: true }).waitFor()
        await button('Open incident', context).press('Enter')
        const summary = page.getByRole('dialog').locator('.svc-case-summary')
        await summary.getByRole('heading', { name: /File review/ }).waitFor()
        stage = 'read the assessment'
        await summary
          .getByText(
            step === 'review' ? /The observed file digest differs/ : /A later file observation matched/,
          )
          .waitFor()
      }
      stage = 'check viewport and minimized text'
      const visible = await page.locator('body').innerText()
      assert.ok(
        !visible.includes('blue-control.txt') &&
          !visible.includes('release=other') &&
          !visible.includes('release=blue'),
      )
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    },
    { id: step === 'register' ? '' : 'shop', width: step === 'review' ? 390 : 1366 },
  )
  console.log('PASS Fleet file ' + step)
} catch (error) {
  console.error('Fleet file browser stopped at ' + stage + ' (' + error.name + ')')
  process.exitCode = 1
}
