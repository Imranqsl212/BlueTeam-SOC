// Exercise the same static files the recipient will open. No web server,
// remote requests, microphone, desktop, persistent browser or live account.
import assert from 'node:assert/strict'
import { pathToFileURL } from 'node:url'
import { join } from 'node:path'
import { withBrowser } from './browser.mjs'
import { browserStep, usingBrowserResource } from './browser-step.mjs'
import { stops, titles } from './tour.mjs'

const widths = [320, 390, 768, 820, 1024, 1440]

async function visit(page, link, locale, mark) {
  await page.goto(link, { waitUntil: 'load' })
  assert.equal(await page.locator('html').getAttribute('lang'), locale)
  const frames = page.locator('figure img')
  assert.equal(await frames.count(), stops.length)
  assert.ok(
    await frames.evaluateAll((list) =>
      list.every((pic) => pic.complete && pic.naturalWidth === 1664 && pic.naturalHeight === 848),
    ),
  )
  const summary = page.locator('summary')
  await summary.focus()
  await page.keyboard.press('Enter')
  assert.equal(await page.locator('details[open] li').count(), Object.keys(titles(locale)).length)
  for (const width of widths) {
    mark('tour ' + locale + ' ' + width)
    await page.setViewportSize({ width, height: 880 })
    assert.ok(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          [...document.querySelectorAll('table, li, figcaption, a, summary')].every(
            (item) =>
              item.getBoundingClientRect().right <= innerWidth + 1 &&
              item.scrollWidth <= item.clientWidth + 1,
          ),
      ),
    )
  }
  for (const id of stops) {
    const item = page.locator('nav a[href="#' + id + '"]')
    await item.focus()
    await page.keyboard.press('Enter')
    await page.locator('figure#' + id + ':target').waitFor()
  }
  await page.emulateMedia({ media: 'print' })
  assert.ok(await page.locator('video').isHidden())
  assert.ok(await page.locator('table').isVisible())
  assert.equal(await page.locator('figure:visible').count(), stops.length)
  await page.emulateMedia({ media: 'screen' })
  return page.locator('video').evaluate((video) => ({
    canPlayMP4: !!video.canPlayType('video/mp4; codecs="avc1.42E01E"'),
    loadedMetadata: video.readyState >= 1,
  }))
}

export async function checkTour(folder, mark) {
  return withBrowser(async (browser) => {
    const context = await browserStep('new-context', () =>
      browser.newContext({ serviceWorkers: 'block', offline: true }),
    )
    return usingBrowserResource(
      async () => {
        const errors = []
        const url = (name) => pathToFileURL(join(folder, name)).href
        const local = new Set(
          [
            'tour.en.html',
            'tour.ru.html',
            'blue-soc.mp4',
            ...stops.map((id, i) => '0' + (i + 1) + '-' + id + '.png'),
          ].map(url),
        )
        await browserStep('route', () =>
          context.route('**/*', (route) => {
            if (local.has(route.request().url().split('#')[0])) return route.continue()
            errors.push('unexpected path')
            return route.abort()
          }),
        )
        const page = await browserStep('new-page', () => context.newPage())
        page.on('pageerror', () => errors.push('page error'))
        page.setDefaultTimeout(6000)
        const results = {}
        for (const locale of ['en', 'ru']) {
          mark('open tour ' + locale)
          results[locale] = await visit(page, url('tour.' + locale + '.html'), locale, mark)
        }
        assert.deepEqual(errors, [])
        return { widths, offline: true, keyboard: true, printLayout: true, media: results }
      },
      'close-context',
      () => context.close(),
    )
  })
}
