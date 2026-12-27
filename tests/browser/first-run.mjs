// Run with node tests/browser/first-run.mjs [binary] [chromium|firefox|webkit].
// Uses temporary, isolated homes. No network apart from the loopback app.
import { chromium, firefox, webkit } from 'playwright-core'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { resolve, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'
process.umask(0o077)
const binary = resolve(process.argv[2] || 'bin/bluesoc')
const engine = { chromium, firefox, webkit }[process.argv[3] || 'chromium']
assert(engine, 'Expected chromium, firefox or webkit')
assert(existsSync(binary), 'Build Lite before this test')
const browser = await engine.launch({
  headless: true,
  ...(engine === chromium
    ? {
        executablePath:
          process.env.BROWSER_PATH ||
          [
            '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
            '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
            '/usr/bin/chromium',
            '/usr/bin/google-chrome',
            chromium.executablePath(),
          ].find(existsSync),
      }
    : {}),
})
console.log('Browser', engine.name(), browser.version())
async function boot(home, receiver, indexed) {
  const args = ['start', '-port', '0', '-home', join(home, 'state')]
  if (receiver) {
    args.push('-fleet-listen', '127.0.0.1:0')
    if (receiver !== 'fleet-main') args.push('-fleet-workspace', receiver)
    if (indexed) args.push('-fleet-indexed')
  }
  const win = process.platform === 'win32'
  if (win) args.push('-control', 'ctl.sock')
  const opts = {
    cwd: home,
    stdio: ['ignore', 'pipe', 'pipe'],
    env: {
      PATH: process.env.PATH,
      HOME: home,
      XDG_CONFIG_HOME: home,
      TMPDIR: home,
      USERPROFILE: home,
      LOCALAPPDATA: home,
      TMP: home,
      TEMP: home,
      ...(process.platform === 'win32' ? { SystemRoot: process.env.SystemRoot } : {}),
    },
  }
  const proc = spawn(binary, args, opts)
  const done = once(proc, 'exit')
  async function stop() {
    const timer = setTimeout(() => proc.kill('SIGKILL'), 6500)
    try {
      if (proc.exitCode === null && proc.signalCode === null) {
        // On Windows SIGTERM terminates the process without running the Go
        // shutdown handlers. Use the same private control socket as lite.ps1.
        if (win) {
          const stop = spawnSync(binary, ['stop', '-control', 'ctl.sock'], {
            ...opts,
            timeout: 6000,
          })
          if (stop.status !== 0) proc.kill('SIGKILL')
          await done
          assert.equal(stop.status, 0, 'Lite control socket did not acknowledge shutdown')
        } else proc.kill('SIGTERM')
      }
      assert.equal((await done)[0], 0)
    } finally {
      clearTimeout(timer)
    }
  }
  let output = ''
  try {
    const url = await new Promise((ok, bad) => {
      const t = setTimeout(() => bad(new Error('Lite missed its startup deadline')), 12000)
      proc.stdout.on('data', (chunk) => {
        output += String(chunk)
        const found = output.match(/http:\/\/127\.0\.0\.1:\d+\/#start/)
        if (found) {
          clearTimeout(t)
          ok(new URL(found[0]))
        }
      })
      proc.stderr.resume()
      proc.once('exit', () => {
        clearTimeout(t)
        bad(new Error('Unexpected Lite exit'))
      })
      proc.once('error', bad)
    })
    return { url, stop }
  } catch (e) {
    await stop().catch(() => {})
    throw e
  }
}
async function check({ ru, width, height, zoom, receiver, indexed = false }) {
  const start = performance.now()
  const home = await mkdtemp(join(tmpdir(), 'soc-first-'))
  let context,
    app,
    stage = 'startup'
  const errors = []
  const external = []
  const seen = []
  const tr = (en, local) => (ru ? local : en)
  const label =
    engine.name() +
    ' ' +
    tr('EN', 'RU') +
    ' ' +
    width +
    'x' +
    height +
    ' ' +
    (zoom ? '2x scale' : '100%')
  async function open(workspace = receiver) {
    app = await boot(home, workspace, indexed)
    context = await browser.newContext({
      viewport: { width, height },
      deviceScaleFactor: zoom ? 2 : 1,
      locale: tr('en-US', 'ru-RU'),
      serviceWorkers: 'block',
    })
    const origin = app.url.origin
    await context.route('**/*', (route) => {
      const req = route.request()
      const target = new URL(req.url())
      if (target.origin !== origin) {
        external.push(target.protocol)
        return route.abort()
      }
      seen.push([req.method(), target.pathname])
      return route.continue()
    })
    const page = await context.newPage()
    page.setDefaultTimeout(6000)
    page.on('pageerror', (e) => errors.push(e.name))
    await page.goto(app.url.href)
    if (zoom) assert.equal(await page.evaluate(() => devicePixelRatio), 2)
    await page.locator('#welcome').waitFor()
    if (ru) await page.getByRole('button', { name: 'Русский', exact: true }).press('Enter')
    assert.equal(await page.locator('html').getAttribute('lang'), tr('en', 'ru'))
    return page
  }
  async function close() {
    try {
      if (context) {
        await context.close()
        context = undefined
      }
    } finally {
      if (app) {
        const prev = app
        app = undefined
        await prev.stop()
      }
    }
  }
  try {
    let page = await open()
    const button = (en, local) => page.getByRole('button', { name: tr(en, local), exact: true })
    const text = (en, local) => page.getByText(tr(en, local), { exact: true })
    const key = async (en, local) => {
      stage = en
      const narrow = width <= 720 && ['Fleet', 'Tests', 'Data'].includes(en)
      const menu = button('Main menu', 'Основное меню')
      const nav = page.locator('#main-navigation')
      if (narrow) {
        await menu.waitFor()
        assert.equal(await menu.getAttribute('aria-expanded'), 'false')
        await menu.press('Enter')
        await nav.locator('button:focus').waitFor()
        assert.equal(await menu.getAttribute('aria-expanded'), 'true')
        await page.keyboard.press('Escape')
        await nav.waitFor({ state: 'hidden' })
        assert.ok(await menu.evaluate((el) => el === document.activeElement))
        await menu.press('Enter')
        await nav.locator('button:focus').waitFor()
      }
      await button(en, local).press('Enter')
      if (narrow) await nav.waitFor({ state: 'hidden' })
    }
    const fit = async (name) => {
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
      assert(overflow <= 1, name + ' overflows by ' + overflow + ' px')
    }
    await fit('welcome')
    if (!receiver) {
      await key('Restore a backup', 'Восстановить копию')
      const help = page.locator('.bs-more section')
      assert(
        !(await help.textContent()).includes(' -home ./restored'),
        'Restore must stay outside the removable application directory',
      )
      for (const summary of await help.locator('summary').all()) await summary.press('Enter')
      const examples = await help.innerText()
      for (const prefix of [
        '"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc-restored"',
        String.raw`& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite-Restored"`,
        './bin/bluesoc start -home "$HOME/.blue-soc-restored"',
      ])
        assert(examples.includes(prefix + ' -restore '), 'Missing explicit restore destination')
      await fit('restore help')
    }
    await key('Connect a server', 'Подключить сервер')
    if (receiver) {
      await key('Add server', 'Добавить сервер')
      await page.locator('.fc-strip').filter({ hasText: receiver }).waitFor()
      const add = page.locator('.fc-add')
      await add.waitFor()
      await fit('grant')
      const alias = add.locator('[name=alias]')
      const consent = add.getByRole('checkbox')
      const issue = button('Create single-use grant', 'Создать одноразовый файл')
      await alias.fill('lab-one')
      assert(await issue.isDisabled())
      await consent.press('Space')
      assert(await issue.isEnabled())
      await alias.fill('lab-two')
      assert(await issue.isDisabled(), 'Changing the authorized device must clear consent')
      assert(!(await consent.isChecked()))
      await add.getByText(/^https:\/\/127\.0\.0\.1:\d+$/).waitFor()
      const panel = await add.innerText()
      assert.match(panel, ru ? /на той же машине/ : /loopback/i)
      assert.match(panel, /https:\/\/127\.0\.0\.1:\d+/)
      assert.match(panel, /bluesoc-setup/)
      assert.match(panel, /pause/)
      const target = add.getByLabel(tr('Operating system', 'Операционная система'))
      const source = add.getByText(
        tr('Build the endpoint package from source', 'Сборка пакета из исходников'),
        { exact: true },
      )
      await source.press('Enter')
      for (const [os, arch, platform] of [
        ['linux', 'arm64', 'linux-arm64'],
        ['windows', 'amd64', 'windows-amd64'],
        ['macos', 'arm64', 'darwin-arm64'],
      ]) {
        await target.selectOption(os)
        await add.locator('[name=arch]').selectOption(arch)
        assert((await add.innerText()).includes('platform.mjs ' + platform + ' '))
        await fit('source requirements')
        assert(await issue.isDisabled())
      }
      // Stop only this temporary process. Reopen the same home with the
      // receiver off to confirm we never suggest creating a new workspace.
      await close()
      page = await open('')
      await key('Connect a server', 'Подключить сервер')
      const existing = page.locator('.bs-more section')
      const note = await existing.innerText()
      assert(note.includes(receiver), 'Missing original receiver workspace ' + receiver)
      for (const option of [
        '-home',
        'receiver',
        '-fleet-workspace',
        '-fleet-host',
        '-fleet-listen',
        '-fleet-indexed',
      ])
        assert(note.includes(option), 'Missing reconnect guidance for ' + option)
      assert.equal(await existing.locator('details').count(), 0)
      assert(!note.includes('start -home'))
      await fit('reconnecting a receiver')
      await text('Try the sample', 'Открыть пример').locator('..').press('Enter')
      await page.getByTestId('event-e08').waitFor()
      await key('Fleet', 'Серверы')
      const preparation = page.locator('.fleet-detail').first()
      const message = await preparation.innerText()
      assert(!message.includes('./private'), 'Fleet must not redirect an installation to a new home')
      assert(message.includes('-home') && message.includes('-fleet-workspace'))
      assert(message.includes(tr('Getting started', 'Начало работы')))
      await page.keyboard.press('Control+k')
      await key('Getting started', 'Начало работы')
      await key('Connect a server', 'Подключить сервер')
      assert((await existing.innerText()).includes(receiver))
      assert(!seen.some(([, path]) => path.endsWith('/fleet/grants')))
      assert.deepEqual(external, [])
      assert.deepEqual(errors, [])
      console.log(
        'PASS',
        label,
        receiver,
        'setup before grant, consent resets, reconnect guidance, no enrollment',
      )
      return
    }
    await text('Enable the receiver', 'Включить приёмник').waitFor()
    const setup = page.locator('.bs-more section')
    for (const summary of await setup.locator('summary').all()) await summary.press('Enter')
    const install = await setup.innerText()
    for (const command of await setup.locator('details code').allTextContents()) {
      assert(
        !command.includes('-fleet-workspace'),
        'First setup should keep the default receiver workspace',
      )
      assert(!command.includes('-fleet-indexed'), 'First setup should not migrate an existing registry')
    }
    assert(install.includes('fleet-main'))
    for (const prefix of [
      '"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc/data"',
      String.raw`& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data"`,
      './bin/bluesoc start -home ./private',
    ])
      assert(
        install.includes(prefix + ' -port 0 -fleet-listen '),
        'Missing same-home receiver instructions for ' + prefix,
      )
    await fit('receiver help')
    stage = 'sample'
    await text('Try the sample', 'Открыть пример').locator('..').press('Enter')
    await page.getByTestId('event-e08').waitFor()
    const state = async () => {
      const r = await fetch(new URL('/api/v1/state', app.url), {
        headers: { 'X-Workspace': 'demo-third-export' },
      })
      assert.equal(r.status, 200)
      return r.json()
    }
    for (let id = 1; id <= 8; id++) assert.equal(await page.getByTestId('event-e0' + id).count(), 1)
    const s = await state()
    assert.equal(s.count, 8)
    assert.equal(s.cases.flatMap((c) => c.alerts).length, 3)
    assert.ok(!s.fleet_workspace)
    assert.ok(!s.local_model)
    assert.equal(s.profile, 'lite')
    await fit('case')
    await key('Compare rules', 'Сравнить правила')
    await page.locator('.rules-group').first().waitFor()
    assert.deepEqual(
      await page
        .locator('.rules-group')
        .evaluateAll((groups) =>
          groups.map((g) => [...g.querySelectorAll('button')].map((b) => b.textContent)),
        ),
      [['e03', 'e04'], ['e06'], []],
    )
    await fit('comparison')
    await key('Save regression', 'Сохранить тест')
    const dialog = page.getByRole('dialog')
    await dialog.waitFor()
    assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 3)
    await key('Confirm & save', 'Подтвердить и сохранить')
    await button('Download bundle', 'Скачать пакет').waitFor()
    await page.keyboard.press('Escape')
    await key('Tests', 'Тесты')
    const run = async () => {
      await key('Run test', 'Запустить тест')
      await text('Passed · e06', 'Пройден · e06').waitFor()
    }
    await run()
    const elapsed = Math.round(performance.now() - start)
    await text('Try a revision', 'Проверить правку').press('Enter')
    const edit = page.getByLabel(tr('Draft rule', 'Черновик правила'))
    const original = await edit.inputValue()
    assert.ok(original.includes('SheetViewer.exe'))
    await edit.fill(original.replace('SheetViewer.exe', 'DifferentParent.exe'))
    await key('Test draft', 'Проверить черновик')
    await text('Missed · e06', 'Пропущены · e06').waitFor()
    await key('Restore saved rule', 'Вернуть сохранённый текст')
    assert.equal(await edit.inputValue(), original)
    await run()
    await fit('regression')
    await close()
    stage = 'restart'
    page = await open()
    await text('Try the sample', 'Открыть пример').locator('..').press('Enter')
    await page.getByTestId('event-e08').waitFor()
    await key('Tests', 'Тесты')
    await run()

    // Follow the README after the saved test has survived a restart.
    const workspace = page.getByRole('combobox', {
      name: tr('Workspace', 'Рабочее пространство'),
      exact: true,
    })
    assert.equal(await workspace.inputValue(), 'demo-third-export')
    await key('Import', 'Импорт')
    const importDialog = page.getByRole('dialog', {
      name: tr('Import evidence', 'Импорт доказательств'),
      exact: true,
    })
    await importDialog.getByText(tr('Choose a file', 'Выберите файл'), { exact: true }).waitFor()
    const fixture = fileURLToPath(new URL('../../testdata/held-out/events.jsonl', import.meta.url))
    await importDialog.locator('#import-file').setInputFiles(fixture)
    const format = importDialog.getByLabel(tr('Input format', 'Формат данных'))
    assert.equal(await format.inputValue(), 'jsonl')
    assert.equal(await format.locator('option:checked').textContent(), 'Blue SOC JSONL')
    stage = 'Import held-out JSONL'
    await button('Import events', 'Импортировать события').click()
    await importDialog.waitFor({ state: 'hidden' })
    assert.match(await workspace.inputValue(), /^local-/)
    await key('Data', 'Данные')
    await text('local-file · 10 stored events', 'local-file · Событий в хранилище — 10').waitFor()
    await text(
      'Last import · 10 accepted · 1 duplicates · 0 conflicts · 0 invalid',
      'Последний импорт · принято 10 · повторов 1 · конфликтов 0 · ошибок 0',
    ).waitFor()
    assert.equal((await state()).count, 8, 'The sample workspace must remain unchanged')

    assert.deepEqual(external, [])
    assert.deepEqual(errors, [])
    assert.equal(
      seen.some(
        ([method, path]) =>
          method !== 'GET' &&
          /(model|question|answer|ask|provider|assist|chat|suggest|generate)/i.test(path),
      ),
      false,
    )
    console.log(
      'PASS',
      label,
      '8 rows, 3 alerts, rule 3→1, missed e06, restore, restart, no external requests, no model. First pass',
      elapsed,
      'ms. README JSONL import in a new workspace, 10 accepted, 1 duplicate.',
    )
  } catch (err) {
    console.log('FAIL', label, stage, err.message.split('\n')[0].slice(0, 180))
    process.exitCode = 1
  } finally {
    try {
      await close()
    } finally {
      await rm(home, { recursive: true, force: true })
    }
  }
}
try {
  for (const row of [
    { width: 1366, height: 850, ru: false },
    { width: 390, height: 844, ru: true },
    // A 1440 × 960 display at double scale, including media-query reflow.
    { width: 720, height: 480, ru: true, zoom: true },
    { width: 1200, height: 880, ru: false, receiver: 'fleet-main' },
    { width: 390, height: 844, ru: true, receiver: 'fleet-lab' },
    { width: 720, height: 480, ru: true, receiver: 'fleet-private', indexed: true, zoom: true },
  ])
    await check(row)
} finally {
  await browser.close()
}
