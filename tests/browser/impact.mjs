// Real Lite editor, reviewed expectations, impact history and local rule CLI.
// Every run owns a fresh database. The only applied change is a disposable copy.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { child, environment, until } from '../../ops/protection/processes.mjs'
import { withBrowser } from '../protection/browser.mjs'
import { browserStep, withBrowserContext } from '../protection/browser-step.mjs'

const binary = resolve(process.argv[2] || 'bin/bluesoc')
const demo = 'demo-third-export'
const endpoint = '/api/v1/rule-impact'
const wide = { width: 1440, height: 900 }
const mobile = { width: 390, height: 844 }
const button = (root, name) => root.getByRole('button', { name, exact: true })

async function focused(control) {
  assert.ok(
    await control.evaluate((el) => {
      const box = el.getBoundingClientRect()
      const middle = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2)
      return el === document.activeElement && middle && el.contains(middle)
    }),
    'Keyboard focus must be on the expected visible control',
  )
}

function cli(broken) {
  const args = ['rules', 'test', '--suite', 'tests/rules/third-export.yaml', '--format', 'json']
  if (broken) args.push('--variant', 'broken')
  const result = spawnSync(binary, args, { encoding: 'utf8', env: environment(), timeout: 20000 })
  assert.equal(result.status, broken ? 1 : 0, 'CLI verdict')
  assert.equal(result.stderr, '')
  const out = JSON.parse(result.stdout)
  assert.equal(out.status, broken ? 'regression' : 'pass')
  assert.equal(out.suites.length, 1)
  return out.suites[0]
}

function sameReport(report, expected) {
  // The CLI uses a fixed ingestion clock. Lite checks its own frozen snapshot.
  for (const boundary of ['from', 'to'])
    assert.equal(Date.parse(report[boundary]), Date.parse(expected[boundary]))
  for (const key of [
    'status',
    'base_digest',
    'candidate_digest',
    'engine',
    'mapping',
    'total',
    'base_matches',
    'candidate_matches',
    'retained',
    'removed',
    'added',
    'missed',
    'unexpected',
    'limitations',
    'buckets',
  ]) {
    assert.deepEqual(report[key], expected[key], key)
  }
  // CLI summaries deliberately omit predicate operands.
  const predicate = ({ field, op, state }) => ({ field, op, state })
  const reasons = ({ changes }) =>
    changes.map(({ id, kind, reason, before, after }) => ({
      id,
      kind,
      reason,
      before: before.map(predicate),
      after: after.map(predicate),
    }))
  assert.deepEqual(reasons(report), reasons(expected))
}

async function visit(browser, imported, exercise) {
  const dir = await mkdtemp(join(tmpdir(), 'lite-impact-'))
  const lite = child('temporary Lite', binary, ['serve', '-port', '0', '-db', join(dir, 'cases.db')])
  try {
    const origin = await until(
      () => lite.running() && lite.state.output.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0],
      'private Lite',
    )
    await withBrowserContext(
      browser,
      {
        viewport: wide,
        acceptDownloads: false,
        serviceWorkers: 'block',
        timezoneId: 'Asia/Tokyo',
      },
      async (ctx) => {
        const errors = []
        await browserStep('route', () =>
          ctx.route('**/*', (r) => {
            if (new URL(r.request().url()).origin === origin) return r.continue()
            errors.push('external request')
            return r.abort()
          }),
        )
        const page = await browserStep('new-page', () => ctx.newPage())
        page.setDefaultTimeout(8000)
        page.on('pageerror', (e) => errors.push(e.name))
        page.on('response', (r) => {
          if (!r.ok() && r.status() >= 400) errors.push([new URL(r.url()).pathname, r.status()])
        })
        const t = (en, ru) => (imported ? ru : en)
        await page.goto(origin)
        await page.getByTestId('event-e08').waitFor()
        if (imported) {
          await button(page, 'Переключить на русский').press('Enter')
          await importExample(page)
        }
        const selector = page.getByRole('combobox', {
          name: t('Workspace', 'Рабочее пространство'),
          exact: true,
        })
        const workspace = await selector.inputValue()
        if (imported) assert.match(workspace, /^local-/)
        else assert.equal(workspace, demo)
        const api = async (path, { space = workspace, body, status = 200 } = {}) => {
          const res = await fetch(origin + '/api/v1/' + path, {
            method: body ? 'POST' : 'GET',
            body: body ? JSON.stringify(body) : undefined,
            headers: {
              Origin: origin,
              'Content-Type': 'application/json',
              'X-Workspace': space,
            },
            redirect: 'error',
            signal: AbortSignal.timeout(5000),
          })
          assert.equal(res.status, status, path)
          return res.json()
        }
        await exercise({ page, api, origin, workspace, imported, t, errors })
        assert.deepEqual(errors, [])
        lite.running()
      },
    )
  } finally {
    await lite.stop()
    await rm(dir, { recursive: true, force: true })
  }
}

// The second visit uses the public JSONL import and fresh labels, parents and times.
async function importExample(page) {
  const rows = ['ScheduleJob', 'DepotViewer'].map((parent, i) =>
    JSON.stringify({
      id: i ? 'queue-required' : 'queue-normal',
      ts: '2026-03-20T14:03:0' + i + 'Z',
      kind: 'process_start',
      Image: 'C:\\Practice\\LedgerExport.exe',
      ParentImage: 'C:\\Practice\\' + parent + '.exe',
    }),
  )
  await button(page, 'Импорт').press('Enter')
  const dialog = page.getByRole('dialog', { name: 'Импорт доказательств' })
  await dialog.getByLabel('Формат данных').selectOption('jsonl')
  await dialog.locator('#import-file').setInputFiles({
    name: 'dispatch.jsonl',
    mimeType: 'application/x-ndjson',
    buffer: Buffer.from(rows.join('\n') + '\n'),
  })
  await button(dialog, 'Импортировать события').press('Enter')
  await dialog.waitFor({ state: 'hidden' })
  await page.getByTestId('event-queue-required').waitFor()
}

async function submitted(page, path, submit) {
  const [response] = await Promise.all([
    page.waitForResponse((r) => new URL(r.url()).pathname === path && r.request().method() === 'POST'),
    submit.press('Enter'),
  ])
  assert.equal(response.status(), 200, path)
  return response.json()
}

async function review({ page, api, t, imported }) {
  const required = imported ? 'queue-required' : 'e06'
  const excluded = imported ? ['queue-normal'] : ['e03', 'e04']
  const original = await api('state')
  assert.equal(original.tests.length, 0)
  const compare = button(page, t('Compare rules', 'Сравнить правила'))
  await compare.press('Enter')
  const editor = page.getByLabel(t('Candidate rule B', 'Предложенное правило B'))
  const parent = imported ? 'DepotViewer' : 'SheetViewer'
  const proposed = (await editor.inputValue()).replace('SheetViewer', parent)
  const otherParent = imported ? 'Picker' : 'GridReader'
  const broken = proposed.replace(parent, otherParent)
  assert.notEqual(broken, proposed)
  if (imported) {
    await editor.fill(proposed)
    await submitted(page, '/api/v1/preview', button(page, 'Проверить'))
  }
  const groups = page.locator('.rules-group')
  await button(groups.nth(1), required).waitFor()
  assert.deepEqual(await groups.nth(0).getByRole('button').allTextContents(), excluded)
  await button(groups.nth(1), required).press('Enter')
  await button(page, t('Save regression', 'Сохранить тест')).press('Enter')
  const dialog = page.getByRole('dialog', { name: t('Review expectations', 'Ожидаемые результаты') })
  const confirm = button(dialog, t('Confirm & save', 'Подтвердить и сохранить'))
  const positive = dialog
    .getByRole('group', { name: t('Must match', 'Должны совпасть'), exact: true })
    .getByRole('checkbox', { name: required })
  assert.ok(await positive.isChecked())
  await positive.press('Space')
  assert.ok(await confirm.isDisabled())
  await positive.press('Space')
  const saved = await submitted(page, '/api/v1/tests', confirm)
  assert.deepEqual(saved.positive, [required])
  assert.deepEqual(saved.negative, excluded)
  assert.equal(saved.rule, proposed)
  const review = page.getByRole('dialog', {
    name: t('Review sanitized export', 'Проверка обезличенного экспорта'),
  })
  await review.waitFor()
  await page.keyboard.press('Escape')
  await review.waitFor({ state: 'hidden' })
  const state = await api('state')
  assert.equal(state.rule_a, original.rule_a)
  assert.deepEqual(
    state.tests.map((row) => row.id),
    [saved.id],
  )
  assert.deepEqual(state.cases, original.cases)
  return { required, excluded, proposed, broken, saved, compare, editor, parent, otherParent, state }
}

async function fits(page, root) {
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))
  })
  assert.ok(
    await root.evaluate(
      (el) =>
        el.scrollWidth <= el.clientWidth + 1 && document.documentElement.scrollWidth <= innerWidth + 1,
    ),
    'Impact must fit the viewport',
  )
}

async function cancel({ origin, page, t, api }, panel) {
  const before = await api('rule-impact')
  // Wait for the browser's own cancellation while the request is paused.
  // Continuing an aborted route can still send it to the server and occupy
  // the only comparison slot just as the next real check starts.
  const url = origin + endpoint
  const gate = Promise.withResolvers()
  await page.route(
    url,
    async (route) => {
      await gate.promise
      await route.abort('aborted')
    },
    { times: 1 },
  )
  try {
    const [held] = await Promise.all([
      page.waitForRequest((req) => req.url() === url && req.method() === 'POST'),
      panel.locator('.impact-check').press('Enter'),
    ])
    const aborted = page.waitForEvent('requestfailed', (req) => req === held)
    await panel.locator('.impact-cancel').press('Enter')
    const failed = await aborted
    assert.equal(failed.failure()?.errorText, 'net::ERR_ABORTED')
    await panel
      .getByRole('alert')
      .filter({ hasText: t('Comparison cancelled', 'Проверка отменена') })
      .waitFor()
    assert.equal(await panel.locator('.impact-result, .impact-confirm').count(), 0)
    assert.deepEqual(await api('rule-impact'), before, 'Cancellation must not create a report')
  } finally {
    gate.resolve()
  }
}

async function checkImpact(setup, example, status, scope) {
  const { page, workspace, t } = setup
  const { saved, required, excluded, editor, state } = example
  const panel = page.locator('.rules-output .impact-panel')
  const check = await submitted(page, endpoint, panel.locator('.impact-check'))
  assert.equal(check.status, status)
  assert.equal(check.report.status, status)
  assert.equal(check.workspace, workspace)
  assert.equal(check.scope, scope)
  assert.equal(check.input.rule, await editor.inputValue())
  assert.equal(check.case_id, saved.case_id)
  assert.equal(check.required_here, true)
  if (scope === 'test') assert.equal(check.input.test_id, saved.id)
  assert.equal(check.active_rule, state.rule_a)
  assert.deepEqual(check.positive, [required])
  assert.deepEqual(check.negative, excluded)
  assert.deepEqual(
    check.tests.map((test) => test.id),
    [saved.id],
  )
  const [frozen] = check.tests
  assert.equal(frozen.case_id, saved.case_id)
  assert.equal(frozen.snapshot, saved.snapshot)
  assert.equal(frozen.required, 1)
  assert.equal(frozen.excluded, excluded.length)
  assert.equal(frozen.pass, status !== 'regression')
  assert.equal(frozen.status, frozen.pass ? 'pass' : 'regression')
  assert.deepEqual(frozen.limitations, [])
  if (scope !== 'history') assert.equal(check.report.snapshot, saved.snapshot)
  const result = panel.locator('.impact-result[data-status="' + status + '"]')
  const verdict = {
    pass: t('Checks passed', 'Проверка пройдена'),
    regression: t('Regression found', 'Обнаружена регрессия'),
    insufficient_data: t('Insufficient data', 'Недостаточно данных'),
  }
  await result.getByText(verdict[status], { exact: true }).waitFor()
  const row = result.locator('.impact-saved-result')
  assert.equal(await row.getAttribute('data-verdict'), frozen.status)
  assert.equal(await row.locator('.impact-event').count(), 0)
  await row.locator(':scope > summary').press('Enter')
  await row.locator('.impact-test-meta summary').press('Enter')
  await row.getByText(frozen.snapshot, { exact: true }).waitFor()
  await row.getByText(frozen.base_digest, { exact: true }).waitFor()
  if (!frozen.pass) {
    assert.deepEqual(
      frozen.changes.map((change) => change.id),
      [required],
    )
    await button(row, required).press('Enter')
    const evidence = result.locator('.impact-evidence')
    await evidence.locator('summary').press('Enter')
    await evidence
      .locator('details')
      .getByText(t('Saved rule', 'Правило теста'), { exact: true })
      .first()
      .waitFor()
    await evidence.getByText(saved.id, { exact: true }).waitFor()
    assert.equal(await evidence.getByRole('link').count(), 0)
    await button(evidence, t('Close evidence', 'Закрыть доказательство')).press('Enter')
    await evidence.waitFor({ state: 'hidden' })
    await focused(button(row, required))
  }
  await fits(page, result)
  await row.locator(':scope > summary').press('Enter')
  await row.locator('dl').waitFor({ state: 'detached' })
  await fits(page, result)
  if (status === 'pass') {
    assert.equal(check.action, 'copy')
    assert.ok(check.confirmation)
    await result.locator('.impact-decision').waitFor()
  } else {
    assert.equal(check.action, 'inspect')
    assert.equal(check.confirmation, '')
    await result.locator('.impact-blocked').waitFor()
    assert.equal(await result.locator('.impact-decision,.impact-confirm').count(), 0)
    const denial = await setup.api('rule-impact/' + check.id + '/activate', {
      body: { confirm: true, input: check.input },
      status: 409,
    })
    assert.match(denial.error, /review required examples/)
  }
  return check
}

async function details(page, result, check) {
  const [changes, hours, versions] = await result.locator('.impact-details').all()
  for (const section of [changes, hours, versions])
    await section.locator(':scope > summary').press('Enter')
  const report = check.report
  assert.deepEqual(await changes.locator('.impact-event').allTextContents(), [
    ...report.retained,
    ...report.removed,
    ...report.added,
  ])
  assert.equal(await hours.locator('tbody tr').count(), 1)
  assert.deepEqual(
    (await hours.locator('td').allTextContents()).slice(-3),
    [report.base_matches, report.candidate_matches, report.candidate_matches - report.base_matches].map(
      String,
    ),
  )
  await versions.getByText(report.snapshot, { exact: true }).waitFor()
  const rules = versions.locator('details')
  for (const [index, source] of [check.active_rule, check.input.rule].entries()) {
    await rules.nth(index).locator('summary').press('Enter')
    assert.equal(await rules.nth(index).locator('pre').textContent(), source)
  }
  await fits(page, result)
}

async function evidence(page, result, example) {
  const { required, parent } = example
  const failed = result.locator('.impact-critical')
  const reasons = failed.locator('.impact-reasons').filter({ hasText: 'ParentImage' })
  await reasons.waitFor()
  assert.ok((await reasons.innerText()).includes(example.otherParent + '.exe'))
  await button(failed, required).press('Enter')
  const pane = result.locator('.impact-evidence')
  await pane
    .locator('dd')
    .filter({ hasText: parent + '.exe' })
    .waitFor()
  await pane.getByText(required, { exact: true }).waitFor()
  assert.equal(await pane.getByRole('link').count(), 0, 'Static cases have no service log')
  assert.ok(await pane.evaluate((el) => el === document.activeElement))
  await pane.locator('summary').press('Enter')
  const ru = (await page.locator('html').getAttribute('lang')) === 'ru'
  assert.ok(
    (await pane.locator('details').innerText()).includes(
      ru ? 'ParentImage оканчивается на' : 'ParentImage endswith',
    ),
  )
  await fits(page, result)
  await page.keyboard.press('Escape')
  await pane.waitFor({ state: 'hidden' })
  await focused(button(failed, required))
}

async function reopen(setup, example, check) {
  const { page, t, api } = setup
  await page.reload()
  await page.getByTestId('event-' + example.required).waitFor()
  await button(page, t('Tests', 'Тесты')).press('Enter')
  const history = page.locator('.impact-history')
  const row = history
    .locator('.impact-row[data-status="regression"]')
    .filter({ hasText: check.id.slice(0, 9) })
  await row.press('Enter')
  const archived = history.locator('.impact-result[data-status="regression"]')
  await archived.locator('.impact-blocked').waitFor()
  await evidence(page, archived, example)
  const current = await api('rule-impact/' + check.id)
  assert.deepEqual(current.report, check.report)
  assert.equal(current.stage, 'checked')
  await button(page, t('Run test', 'Запустить тест')).press('Enter')
  await page.locator('.test-result[data-result="pass"]').filter({ hasText: example.required }).waitFor()
  await button(page, t('Cases', 'Дела')).press('Enter')
  await example.compare.press('Enter')
  if ((await example.editor.inputValue()) !== example.proposed)
    await example.editor.fill(example.proposed)
}

async function journey(setup) {
  const { page, api, t, imported, workspace } = setup
  const activations = []
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname
    if (req.method() === 'POST' && path.startsWith(endpoint + '/') && path.endsWith('/activate'))
      activations.push(path)
  })
  const example = await review(setup)
  const { editor, proposed, broken, state, required, excluded } = example
  const panel = page.locator('.rules-output .impact-panel')
  const scope = panel.getByRole('combobox', { name: t('Evidence scope', 'Набор событий') })
  const result = panel.locator('.impact-result')
  const sameSource = async () => {
    const source = await api('state')
    for (const key of ['workspace', 'rule_a', 'rule_b', 'active_digest', 'tests', 'cases', 'count'])
      assert.deepEqual(source[key], state[key], key)
    return source.workspaces
  }
  assert.equal(await scope.inputValue(), 'test')
  if (imported) await page.setViewportSize(mobile)
  const unsupported = proposed.replace('ParentImage|endswith', 'ParentImage|regex')
  const index = unsupported.split('\n').findIndex((row) => row.includes('ParentImage|regex'))
  assert.ok(index > 0)
  await editor.fill(unsupported)
  const jump = async (root) => {
    const label = t('Go to line ', 'К строке ') + (index + 1)
    await button(root, label).press('Enter')
    await focused(editor)
    assert.equal(
      await editor.evaluate((field) => field.value.substring(field.selectionStart, field.selectionEnd)),
      unsupported.split('\n')[index],
    )
    assert.equal(await editor.inputValue(), unsupported)
  }
  await button(page, t('Run preview', 'Проверить')).press('Enter')
  await jump(page.locator('.rules-error'))
  await button(page, t('A · Case rule', 'A · Правило дела')).press('Enter')
  await panel
    .locator('.impact-draft-hint')
    .filter({ hasText: /draft B|черновик B/ })
    .waitFor()
  await panel.locator('.impact-check').press('Enter')
  const alert = panel.getByRole('alert')
  await alert.waitFor()
  assert.ok(
    (await alert.innerText()).includes(
      t('unsupported modifier "regex"', 'Модификатор "regex" не поддерживается'),
    ),
  )
  await jump(alert)
  assert.equal(await result.count(), 0)
  assert.deepEqual(setup.errors.splice(0), [
    ['/api/v1/preview', 400],
    [endpoint, 400],
  ])
  assert.deepEqual(await sameSource(), state.workspaces)
  await editor.fill(proposed)
  await submitted(page, '/api/v1/preview', button(page, t('Run preview', 'Проверить')))
  await cancel(setup, panel)
  const first = await checkImpact(setup, example, 'pass', 'test')
  assert.deepEqual(first.report.retained, [required])
  assert.deepEqual(first.report.removed, excluded)
  if (!imported) sameReport(first.report, cli(false))
  await details(page, result, first)
  const start = result.locator('.impact-decision')
  await start.focus()
  for (const cancel of ['Escape', 'Enter']) {
    await page.keyboard.press('Enter')
    const question = result.locator('.impact-question')
    await question.waitFor()
    assert.ok(await question.evaluate((el) => el === document.activeElement))
    // Repeating Enter must not confirm the proposed change.
    await page.keyboard.press('Enter')
    await page.keyboard.press('Tab')
    await focused(result.locator('.impact-confirm'))
    if (cancel === 'Enter') {
      await page.keyboard.press('Tab')
      await focused(button(result, t('Cancel', 'Отмена')))
    }
    await page.keyboard.press(cancel)
    await question.waitFor({ state: 'hidden' })
    await focused(start)
  }
  assert.deepEqual(await sameSource(), state.workspaces)
  await editor.fill(broken)
  await result.waitFor({ state: 'hidden' })
  const bad = await checkImpact(setup, example, 'regression', 'test')
  assert.deepEqual(bad.report.missed, [required])
  assert.deepEqual(bad.tests[0].missed, [required])
  assert.equal(
    bad.report.changes.find((c) => c.id === required)?.reason,
    'Failed predicate on ParentImage.',
  )
  if (!imported) sameReport(bad.report, cli(true))
  await evidence(page, result, example)
  await editor.fill(proposed)
  await scope.selectOption('history')
  const from = panel.getByLabel(t('From UTC', 'С UTC'), { exact: true })
  const to = panel.getByLabel(t('To UTC', 'По UTC'), { exact: true })
  await from.fill('2026-03-01T09:00')
  await to.fill('2026-03-01T10:00')
  const empty = await checkImpact(setup, example, 'insufficient_data', 'history')
  assert.equal(empty.input.from, '2026-03-01T09:00:00.000Z')
  assert.equal(empty.input.to, '2026-03-01T10:00:00.000Z')
  assert.equal(empty.report.total, 0)
  assert.ok(empty.report.limitations.includes('no_events'))
  await result
    .getByText(t('No records in this range.', 'За этот интервал записей нет.'), { exact: true })
    .waitFor()
  await button(panel, t('Clear range', 'Сбросить интервал')).press('Enter')
  await result.waitFor({ state: 'hidden' })
  const full = await checkImpact(setup, example, 'pass', 'history')
  assert.equal(full.report.total, first.report.total)
  assert.deepEqual(full.report.retained, [required])
  assert.deepEqual(await sameSource(), state.workspaces)
  await page.setViewportSize(wide)
  await reopen(setup, example, bad)
  await scope.selectOption('case')
  const restored = await checkImpact(setup, example, 'pass', 'case')
  assert.deepEqual(restored.report, first.report)
  assert.deepEqual(await sameSource(), state.workspaces)
  await result.locator('.impact-decision').press('Enter')
  assert.deepEqual(activations, [])
  const activated = await submitted(
    page,
    endpoint + '/' + restored.id + '/activate',
    result.locator('.impact-confirm'),
  )
  assert.equal(activated.stage, 'active')
  assert.deepEqual(activations, [endpoint + '/' + restored.id + '/activate'])
  assert.ok(activated.destination && activated.destination !== workspace)
  const spaces = await sameSource()
  assert.deepEqual(
    spaces.filter((w) => !state.workspaces.includes(w)),
    [activated.destination],
  )
  const copy = await api('state', { space: activated.destination })
  assert.equal(copy.rule_a, proposed)
  assert.equal(copy.active_digest, restored.report.candidate_digest)
  const openCopy = t('Open the copy', 'Открыть копию')
  await button(result, openCopy).waitFor()
  if (imported) {
    // A reload loses the live confirmation but must not require another replay.
    await page.setViewportSize(mobile)
    await page.reload()
    await page.getByTestId('event-' + required).waitFor()
    await button(page, t('Main menu', 'Основное меню')).press('Enter')
    await button(page, t('Tests', 'Тесты')).press('Enter')
    const history = page.locator('.impact-history')
    await history
      .locator('.impact-row[data-status="pass"]')
      .filter({ hasText: restored.id.slice(0, 9) })
      .press('Enter')
    const archived = history.locator('.impact-result[data-status="pass"]')
    assert.equal((await api('rule-impact/' + restored.id)).destination, activated.destination)
    await button(archived, openCopy).press('Enter')
  } else {
    await button(result, openCopy).press('Enter')
  }
  assert.deepEqual(activations, [endpoint + '/' + restored.id + '/activate'])
  await page.getByTestId('alert-' + required).waitFor()
  assert.equal(
    await page
      .getByRole('combobox', { name: t('Workspace', 'Рабочее пространство'), exact: true })
      .inputValue(),
    activated.destination,
  )
  assert.deepEqual(
    await page
      .locator('[data-testid^="alert-"]')
      .evaluateAll((rows) => rows.map((row) => row.dataset.testid)),
    ['alert-' + required],
  )
  console.log(
    'PASS rule impact, cancellation, blocked regression, recovery and replay copy',
    imported ? 'independent RU import' : 'EN demo and CLI',
  )
}

await withBrowser(async (browser) => {
  await visit(browser, false, journey)
  await visit(browser, true, journey)
})
