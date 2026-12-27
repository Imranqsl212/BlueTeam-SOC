import assert from 'node:assert/strict'
import { test } from 'node:test'
import { buildGuide } from '../../ops/rules-kit/offline-guide.mjs'

const revision = '0123456789abcdef'.repeat(2) + '01234567'
for (const locale of ['en', 'ru']) {
  const ru = locale === 'ru'
  const alternate = ru ? 'START-HERE.html' : 'START-HERE.ru.html'
  const report = ru ? 'VERIFICATION.ru.md' : 'VERIFICATION.md'
  const html = await buildGuide(locale, revision)
  test(locale + ' operator guide is deterministic and identifies its local build', async () => {
    assert.ok(html.includes('<html lang="' + locale + '">'))
    assert.ok(html.includes('<code>' + revision.slice(0, 8) + '</code>'))
    assert.ok(html.includes('<code>' + revision + '</code>'))
    assert.ok(html.includes(ru ? 'Локальная сборка без подписи' : 'Unsigned local build'))
    assert.ok(html.includes(ru ? 'К содержанию' : 'Skip to contents'))
    assert.ok(html.includes('href="' + alternate + '"'))
    assert.ok(html.includes(ru ? 'hreflang="en"' : 'hreflang="ru"'))
    assert.match(html, /^<!doctype html>/)
    assert.equal(await buildGuide(locale, revision), html)
  })
  test(locale + ' local guide is passive and references only accompanying files', () => {
    assert.match(html, /Content-Security-Policy" content="default-src 'none';/)
    assert.doesNotMatch(
      html,
      /<(?:iframe|object|embed|script|img|form|base|link)\b|\son\w+\s*=\s*"|@import\b|url\(\s*["']?(?:[./]|https?:)/iu,
    )
    assert.deepEqual(
      [...html.matchAll(/\ssrc="([^"]*)"/g)].map((m) => m[1]),
      ['demo.mp4'],
    )
    assert.match(html, /<video [^>]* controls [^>]*src="demo\.mp4">/u)
    assert.doesNotMatch(html, /<video [^>]*autoplay/iu)
    const ids = [...html.matchAll(/ id="([^"]+)"/g)].map((m) => m[1])
    assert.equal(new Set(ids).size, ids.length)
    const files = new Set()
    for (const [, href] of html.matchAll(/\shref="([^"]*)"/g)) {
      if (href.startsWith('#')) assert.ok(ids.includes(href.slice(1)), href)
      else files.add(href)
    }
    assert.deepEqual(
      files,
      new Set([
        alternate,
        report,
        'demo.mp4',
        'SHA256SUMS',
        'SOURCE_REVISION',
        'release/blue-soc-source.tar.gz',
        'sbom.spdx.json',
        'LICENSE',
        'NOTICE',
      ]),
    )
  })
  test(locale + ' silent video has a readable, localized alternative', () => {
    assert.match(html, /<video [^>]*aria-details="movie-text"/)
    const text = html.match(/<details id="movie-text">([\s\S]*?)<\/details>/)[1]
    assert.ok(text.includes(ru ? 'Прочитать демонстрацию' : 'Read the demo in English'))
    const scenes = [...text.matchAll(/<li>([^<]+)<\/li>/g)].map((m) => m[1])
    assert.equal(scenes.length, 5)
    assert.match(scenes[0], /e03.*e04.*e06.*SheetViewer.*GridReader/)
    assert.match(scenes[1], /e06.*Blue SOC.*SheetViewer\.exe/)
    assert.match(scenes[2], /e06.*e03.*e04/)
    assert.match(scenes[3], /sh try\.sh test.*HTTP.*0/)
    assert.ok(scenes[4].includes(ru ? 'контрольную сумму' : 'checksum'))
  })
  test(locale + ' operator paths lead to the reviewed chapters in order', () => {
    const body = html.split('<body>')[1]
    assert.ok(body.trimStart().startsWith('<a class="skip" href="#contents"'))
    const articles = [
      ...body.matchAll(/<article id="([^"]+)" tabindex="-1" aria-labelledby="([^"]+)">/g),
    ]
    assert.equal(articles.length, 8)
    const index = body.match(/<nav [^>]*>([\s\S]*?)<\/nav>/)[1]
    assert.deepEqual(
      [...index.matchAll(/ href="#([^"]+)"/g)].map((m) => m[1]),
      articles.map((m) => m[1]),
    )
    for (const [, id, heading] of articles) {
      assert.equal(heading, id + '-title')
      assert.ok(body.includes('<h2 id="' + heading + '">'))
    }
    const commands = body.match(/<dl>([\s\S]*?)<\/dl>/)[1]
    assert.deepEqual(
      [...commands.matchAll(/<code>([^<]+)<\/code>/g)].map((m) => m[1]),
      ['sh try.sh start', 'sh try.sh test', 'sh try.sh stop'],
    )
  })
}
test('reject unsupported locale and invalid source revision', async () => {
  for (const args of [
    ['fr', revision],
    ['en', '12345678'],
    ['ru', revision + '<'],
    ['en', revision.toUpperCase()],
  ]) {
    await assert.rejects(buildGuide(...args), /full source revision/)
  }
})
