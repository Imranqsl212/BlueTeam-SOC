import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { renderGuide } from '../../ops/rules-kit/guide-content.mjs'

const ids = [
  'local-trial',
  'rule-impact',
  'daily-service',
  'one-site-folder',
  'one-site',
  'service-vps',
  'rules-ci',
  'service-inbox',
]

function decode(code) {
  return code.replaceAll('&lt;', '<').replaceAll('&gt;', '>').replaceAll('&amp;', '&')
}

for (const locale of ['en', 'ru']) {
  const ru = locale === 'ru'
  const chapters = await renderGuide(locale)
  const html = chapters.map((part) => part.html).join('\n')

  test(locale + ' preserves the guide structure and every example from the source', async () => {
    assert.deepEqual(
      chapters.map((part) => part.id),
      ids,
    )
    for (const { id, title, html } of chapters) {
      const file = ru ? (id === 'rules-ci' ? 'rules-ci-ru' : id + '.ru') : id
      const md = await readFile(new URL('../../docs/' + file + '.md', import.meta.url), 'utf8')
      assert.equal('# ' + title, md.split('\n')[0])
      assert.doesNotMatch(html, /<(?:h[12]|section|article)\b|>(?:English|Русский)<\/a>/u)
      const headings = [...md.matchAll(/^(#{2,4}) /gm)].map((m) => m[1].length + 1)
      assert.deepEqual(
        [...html.matchAll(/<h(\d) /g)].map((m) => Number(m[1])),
        headings,
        id,
      )
      const tables = md.match(/^\| *:?-{3,}/gm) ?? []
      const wrapped = html.match(/<div class="table-wrap"><table><thead><tr><th scope="col">/g) ?? []
      assert.equal(wrapped.length, tables.length, id)

      // Read the original fenced text independently of the Markdown parser. Keep
      // the exact continuation lines, redirections, indentation and terminal LF.
      const source = /^```(sh|jsonl?)\n([\s\S]*?)^```$/gm
      const rendered = /<pre><code class="language-(\w+)">([^<]*)<\/code><\/pre>/g
      const expected = [...md.matchAll(source)].map(([, lang, code]) => [lang, code])
      const actual = [...html.matchAll(rendered)].map(([, lang, code]) => [lang, decode(code)])
      assert.deepEqual(actual, expected, id)
    }
    assert.match(html, /<pre><code class="language-sh">umask 077 &amp;&amp;\n/)
    assert.match(html, /<code>case-&lt;[^<]+&gt;\.json<\/code>/)
    assert.doesNotMatch(html, /<!--|<script|<iframe|<img\b/iu)
  })

  test(locale + ' links resolve inside the same guide and references stay plain text', () => {
    const targets = new Set(ids)
    for (const part of chapters) {
      for (const [, anchor] of part.html.matchAll(/ id="([^"]+)"/g)) {
        assert.ok(anchor.startsWith(part.id + '--'))
        assert.ok(!targets.has(anchor), 'Duplicate target ' + anchor)
        targets.add(anchor)
      }
    }
    for (const [, href] of html.matchAll(/ href="([^"]*)"/g)) {
      assert.ok(href.startsWith('#') && targets.has(href.slice(1)), href)
    }
    assert.ok(html.includes('href="#one-site-folder"'))
    assert.ok(html.includes('href="#rules-ci"'))
    const local = ru ? 'как-вернуться-к-сайту' : 'return-to-an-existing-site'
    const remote = ru ? 'локальная-проверка-приложения' : 'optional-local-application-check'
    assert.ok(html.includes('href="#one-site--' + local + '"'))
    assert.ok(html.includes('href="#service-vps--' + remote + '"'))
    assert.ok(html.includes('<code class="ref">docs/API.md#rule-impact</code>'))
    assert.ok(html.includes('<code class="ref">internal/detect/MATRIX.md</code>'))
    assert.ok(html.includes('<code class="ref">https://go.dev/doc/install/source</code>'))
    assert.ok(html.includes('<code>127.0.0.1:8123</code>'))
  })
}

test('the guide accepts only the two supported languages', async () => {
  await assert.rejects(renderGuide('fr'), /Unsupported guide language/)
})
