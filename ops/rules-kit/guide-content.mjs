import { readFile } from 'node:fs/promises'
import { posix } from 'node:path'

const chapters = [
  'local-trial',
  'rule-impact',
  'daily-service',
  'one-site-folder',
  'one-site',
  'service-vps',
  'rules-ci',
  'service-inbox',
]

function source(id, locale) {
  const suffix = locale === 'en' ? '' : id === 'rules-ci' ? '-ru' : '.ru'
  return 'docs/' + id + suffix + '.md'
}

const targets = new Map()
for (const id of chapters) {
  for (const locale of ['en', 'ru']) targets.set(source(id, locale), id)
}

function escape(text) {
  return text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
}

function plain(node) {
  return node.value ?? node.children.map(plain).join('')
}

function slug(text) {
  return text
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N} _-]/gu, '')
    .replaceAll(' ', '-')
}

function navigation(node) {
  return (
    node?.type === 'paragraph' &&
    node.children.some((n) => n.type === 'link') &&
    node.children.every((n) => n.type === 'link' || (n.type === 'text' && /^[\s·]*$/u.test(n.value)))
  )
}

// Only the fixed chapter set can create links. Other references remain searchable
// in the source archive, including the path for files outside docs/.
function link(id, url, label) {
  let reference = url
  if (!/^(?:[a-z][a-z\d+.-]*:|\/\/)/iu.test(url)) {
    const [file, fragment] = url.split('#')
    const path = posix.join('docs', file)
    const target = file ? targets.get(path) : id
    if (target) {
      const anchor = fragment ? '--' + slug(decodeURIComponent(fragment)) : ''
      return '<a href="#' + target + anchor + '">' + label + '</a>'
    }
    reference = path + (fragment ? '#' + fragment : '')
  }
  return label + ' <code class="ref">' + escape(reference) + '</code>'
}

function chapter(id, tree) {
  const [heading, ...blocks] = tree.children
  if (heading?.type !== 'heading' || heading.depth !== 1) throw Error('Missing guide title in ' + id)
  if (navigation(blocks[0])) blocks.shift()
  const anchors = new Set()
  const children = (node) => node.children.map(render).join('')
  function row(node, header) {
    const cells = node.children.map((cell) =>
      header ? '<th scope="col">' + children(cell) + '</th>' : '<td>' + children(cell) + '</td>',
    )
    return '<tr>' + cells.join('') + '</tr>'
  }
  function render(node) {
    switch (node.type) {
      case 'text':
        return escape(node.value)
      case 'html':
        return node.value === '<!-- manual-profile -->' ? '' : escape(node.value)
      case 'heading': {
        if (node.depth < 2 || node.depth > 5) throw Error('Unsupported heading in ' + id)
        const tag = 'h' + (node.depth + 1)
        const base = id + '--' + slug(plain(node))
        let anchor = base
        for (let n = 1; anchors.has(anchor); n++) anchor = base + '-' + n
        anchors.add(anchor)
        return '<' + tag + ' id="' + anchor + '">' + children(node) + '</' + tag + '>'
      }
      case 'paragraph':
        return '<p>' + children(node) + '</p>'
      case 'strong':
        return '<strong>' + children(node) + '</strong>'
      case 'inlineCode':
        return '<code>' + escape(node.value) + '</code>'
      case 'code':
        if (!['sh', 'json', 'jsonl'].includes(node.lang)) throw Error('Unsupported code in ' + id)
        // The parser omits the newline immediately before the closing fence.
        return '<pre><code class="language-' + node.lang + '">' + escape(node.value) + '\n</code></pre>'
      case 'link':
        return link(id, node.url, children(node))
      case 'list': {
        const tag = node.ordered ? 'ol' : 'ul'
        const start = node.ordered && node.start !== 1 ? ' start="' + node.start + '"' : ''
        return '<' + tag + start + '>' + children(node) + '</' + tag + '>'
      }
      case 'listItem': {
        const [first] = node.children
        const tight = node.children.length === 1 && first.type === 'paragraph'
        return '<li>' + (tight ? children(first) : children(node)) + '</li>'
      }
      case 'table': {
        const [head, ...body] = node.children
        return (
          '<div class="table-wrap"><table><thead>' +
          row(head, true) +
          '</thead><tbody>' +
          body.map((line) => row(line, false)).join('') +
          '</tbody></table></div>'
        )
      }
      default:
        throw Error('Unsupported guide content in ' + id + ': ' + node.type)
    }
  }
  return { id, title: plain(heading), html: blocks.map(render).join('\n') }
}

export async function renderGuide(locale) {
  if (locale !== 'en' && locale !== 'ru') throw Error('Unsupported guide language')
  const { parsers } = await import('prettier/plugins/markdown')
  return Promise.all(
    chapters.map(async (id) => {
      const text = await readFile(new URL('../../' + source(id, locale), import.meta.url), 'utf8')
      return chapter(id, await parsers.markdown.parse(text, {}))
    }),
  )
}
