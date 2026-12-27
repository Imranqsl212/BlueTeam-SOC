import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const command =
  './app/bin/bluesoc check-pair -nginx "$HOME/blue-pair-sample/nginx.jsonl" -app "$HOME/blue-pair-sample/app.jsonl" -route /api/orders'
const executables = [
  './bin/bluesoc',
  './app/bin/bluesoc',
  './bluesoc-lite',
  '.\\bluesoc.exe',
  '.\\app\\bluesoc.exe',
]

export async function pairGuide(ctx, { open, pick, layout }) {
  for (const ru of [false, true]) {
    const { page, model } = await open(ctx, {
      empty: true,
      fleet: true,
      width: 390,
      lang: ru ? 'ru' : 'en',
      theme: ru ? 'light' : 'dark',
      ...(ru ? { role: 'admin', profile: 'team' } : {}),
    })
    await pick(page, ru ? 'Добавить инфраструктуру' : 'Add Infrastructure').click()
    const form = page.locator('.svc-setup')
    const access = form.getByRole('combobox', {
      name: ru ? 'К чему у вас есть доступ?' : 'What can you access?',
      exact: true,
    })
    const guide = form.locator('details.svc-pair')
    const summary = guide.locator('summary')
    const sample = guide.locator('pre')
    const doc = ru ? 'docs/service-input-pair.ru.md' : 'docs/service-input-pair.md'
    const text = readFileSync(new URL('../../' + doc, import.meta.url), 'utf8')
    const vps = command
      .replace('./app/bin/bluesoc', './bluesoc-lite')
      .replaceAll('$HOME/blue-pair-sample', '$sample')
    assert.ok(text.includes(vps + '\n'), 'Keep the safe example in sync with the source guide')
    assert.equal(await guide.count(), 0)
    await access.selectOption('import')
    for (const format of ['nginx', 'app']) {
      await form.getByRole('radio', { name: format === 'nginx' ? /Nginx/ : /API ·/ }).check()
      await summary.waitFor()
      assert.equal(
        await summary.textContent(),
        ru ? 'Сверить файлы Nginx и приложения локально' : 'Check Nginx and app files locally',
      )
      assert.equal(await sample.isVisible(), false)
      await summary.press('Enter')
      await sample.waitFor()
      assert.equal(await sample.textContent(), command)
      assert.deepEqual(await guide.locator('dd code').allTextContents(), executables)
      await guide.getByText(doc, { exact: true }).waitFor()
      const copy = await guide.innerText()
      assert.match(copy, /1–500/)
      assert.match(copy, /64 (KiB|КиБ)/)
      assert.match(copy, /1 (MiB|МиБ)/)
      assert.match(copy, /next_check\.guidance/)
      assert.match(copy, ru ? /зарегистрировать отдельно/ : /either source on its own/)
      assert.match(copy, ru ? /не учитывает ID запросов/ : /ignores request IDs/)
      assert.doesNotMatch(copy, /-trust-gateway|--confirm|https?:\/\//)
      assert.equal(await guide.locator('a,form,input,button').count(), 0)
      await page.keyboard.press('Tab')
      assert.ok(await sample.evaluate((el) => el === document.activeElement))
      await layout(page, 'pair-guide-' + format + (ru ? '-ru' : '-en'))
      await page.keyboard.press('Shift+Tab')
      assert.ok(await summary.evaluate((el) => el === document.activeElement))
      // Switching the selected source must not preserve an expanded example.
    }
    await access.selectOption('domain')
    assert.equal(await guide.count(), 0)
    await access.selectOption('import')
    await form.getByRole('radio', { name: /Linux/ }).check()
    assert.equal(await guide.count(), 0)
    assert.equal(await form.locator('.svc-prepare').count(), 0)
    await form.getByRole('radio', { name: /Nginx/ }).check()
    await pick(form, ru ? 'Проверить подключение' : 'Review connection').click()
    const trust = form.getByLabel(ru ? /Шлюз заменяет входящие/ : /gateway replaces incoming/)
    assert.equal(await trust.isChecked(), false)
    assert.equal(await guide.count(), 0)
    assert.equal(model.services.length, 0)
    assert.equal(model.calls.filter((call) => call.body).length, 0)
    await page.close()
  }
}
