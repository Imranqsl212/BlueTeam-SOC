import { lstat, opendir, readFile, readdir, realpath } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const limits = Object.freeze({
  files: 2_048,
  file_bytes: 2 * 1024 * 1024,
  total_bytes: 32 * 1024 * 1024,
  directory_entries: 10_000,
  depth: 32,
  links: 20_000,
})

const ignoredDirectories = new Set(['.git', '.work', 'node_modules', 'release', 'target'])
const internalPlanning = new Set(['AGENTS.md', 'MASTER_PROMPT.md'])
const publicNames = new Set([
  'README',
  'RUN',
  'SECURITY',
  'CONTRIBUTING',
  'CHANGELOG',
  'VERSIONING',
  'CODE_OF_CONDUCT',
  'MAINTAINERS',
])
const publicNameExtensions = new Set(['', '.md', '.markdown', '.txt'])
const localRunDocs = [
  /^README(?:\.ru)?\.md$/,
  /^RUN\.md$/,
  /^docs\/(?:quickstart\/|API\.md$|team\.md$|local-model\.md$|troubleshooting\.md$|privacy\.md$|STATUS\.md$)/,
  /^tests\/evaluation\/README\.md$/,
]
const localContext =
  /(?:^|[^a-zа-яё])(?:api|curl|demo|evaluation|listener|local|loopback|make|model|ollama|port|printed|same[- ]?(?:host|machine)|serve|server|team|test|verify|демо|локальн\w*|порт|сервер|тест|провер\w*)(?:$|[^a-zа-яё])/iu

class LimitError extends Error {}

function portable(relative) {
  return relative.split(path.sep).join('/')
}

function isWithin(root, candidate) {
  const relative = path.relative(root, candidate)
  return (
    relative === '' ||
    (!relative.startsWith('..' + path.sep) && relative !== '..' && !path.isAbsolute(relative))
  )
}

function isGitHubTemplate(relative) {
  if (!relative.startsWith('.github/')) return false
  const extension = path.posix.extname(relative).toLowerCase()
  if (!new Set(['.md', '.markdown', '.yml', '.yaml']).has(extension)) return false
  return (
    relative.includes('/ISSUE_TEMPLATE/') ||
    relative.includes('/DISCUSSION_TEMPLATE/') ||
    /(?:^|\/)PULL_REQUEST_TEMPLATE(?:\/|\.|$)/i.test(relative) ||
    /(?:^|\/)ISSUE_TEMPLATE(?:\/|\.|$)/i.test(relative)
  )
}

function isPublicDocument(relative) {
  const basename = path.posix.basename(relative)
  if (internalPlanning.has(basename)) return false
  const extension = path.posix.extname(basename).toLowerCase()
  if (extension === '.md' || extension === '.markdown') return true
  const stem = extension ? basename.slice(0, -extension.length) : basename
  if (publicNames.has(stem.toUpperCase()) && publicNameExtensions.has(extension)) return true
  return isGitHubTemplate(relative)
}

async function discoverDocuments(root) {
  const files = []
  let visitedEntries = 0

  async function walk(absolute, relative, depth) {
    if (depth > limits.depth) throw new LimitError(`directory depth exceeds ${limits.depth}`)
    const handle = await opendir(absolute)
    const entries = []
    for await (const entry of handle) {
      visitedEntries++
      if (visitedEntries > limits.directory_entries) {
        throw new LimitError(`repository walk exceeds ${limits.directory_entries} entries`)
      }
      entries.push(entry)
    }
    entries.sort((left, right) => left.name.localeCompare(right.name))
    for (const entry of entries) {
      const childRelative = relative ? relative + '/' + entry.name : entry.name
      const childAbsolute = path.join(absolute, entry.name)
      if (entry.isSymbolicLink()) continue
      if (entry.isDirectory()) {
        if (!ignoredDirectories.has(entry.name)) await walk(childAbsolute, childRelative, depth + 1)
        continue
      }
      if (!entry.isFile() || !isPublicDocument(childRelative)) continue
      files.push({ absolute: childAbsolute, relative: childRelative })
      if (files.length > limits.files)
        throw new LimitError(`public document count exceeds ${limits.files}`)
    }
  }

  await walk(root, '', 0)
  return files
}

function lineStarts(content) {
  const starts = [0]
  for (let index = 0; index < content.length; index++) {
    if (content[index] === '\n') starts.push(index + 1)
  }
  return starts
}

function locationAt(starts, index) {
  let low = 0
  let high = starts.length
  while (low + 1 < high) {
    const middle = Math.floor((low + high) / 2)
    if (starts[middle] <= index) low = middle
    else high = middle
  }
  return { line: low + 1, column: index - starts[low] + 1 }
}

function lineAt(content, index) {
  const start = content.lastIndexOf('\n', Math.max(0, index - 1)) + 1
  const end = content.indexOf('\n', index)
  return content.slice(start, end < 0 ? content.length : end)
}

function maskFencedCode(content) {
  const lines = content.split(/(?<=\n)/)
  let fence = ''
  return lines
    .map((line) => {
      const marker = line.match(/^\s{0,3}(`{3,}|~{3,})/)
      if (!fence && marker) {
        fence = marker[1][0]
        return line.replace(/[^\n]/g, ' ')
      }
      if (fence) {
        const closing = new RegExp('^\\s{0,3}' + fence + '{3,}\\s*$').test(line.trimEnd())
        if (closing) fence = ''
        return line.replace(/[^\n]/g, ' ')
      }
      return line
    })
    .join('')
}

function maskInlineCode(content) {
  return content.replace(/(`+)([^\n]*?)\1/g, (value) => value.replace(/[^\n]/g, ' '))
}

function unescaped(text, index) {
  let slashes = 0
  for (let cursor = index - 1; cursor >= 0 && text[cursor] === '\\'; cursor--) slashes++
  return slashes % 2 === 0
}

function destinationFrom(raw) {
  const trimmed = raw.trim()
  if (trimmed.startsWith('<')) {
    const end = trimmed.indexOf('>')
    return end < 0 ? trimmed : trimmed.slice(1, end)
  }
  let escaped = false
  for (let index = 0; index < trimmed.length; index++) {
    const character = trimmed[index]
    if (escaped) {
      escaped = false
      continue
    }
    if (character === '\\') {
      escaped = true
      continue
    }
    if (/\s/.test(character)) return trimmed.slice(0, index)
  }
  return trimmed
}

function extractLinks(content) {
  const visible = maskInlineCode(maskFencedCode(content))
  const links = []
  for (let index = 0; index < visible.length - 1; index++) {
    if (visible[index] !== ']' || visible[index + 1] !== '(' || !unescaped(visible, index)) continue
    let depth = 1
    let escaped = false
    let cursor = index + 2
    for (; cursor < visible.length; cursor++) {
      const character = visible[cursor]
      if (escaped) {
        escaped = false
        continue
      }
      if (character === '\\') {
        escaped = true
        continue
      }
      if (character === '(') depth++
      if (character === ')' && --depth === 0) break
    }
    if (depth !== 0) continue
    links.push({ destination: destinationFrom(content.slice(index + 2, cursor)), index: index + 2 })
    index = cursor
  }

  const reference = /^\s{0,3}\[[^\]\n]+\]:\s*(?:<([^>\n]+)>|(\S+))/gm
  for (const match of visible.matchAll(reference)) {
    const destination = match[1] || match[2]
    const offset = match[0].indexOf(destination)
    links.push({ destination, index: match.index + Math.max(0, offset) })
  }

  const html = /\b(?:href|src)\s*=\s*(["'])(.*?)\1/gi
  for (const match of visible.matchAll(html)) {
    const offset = match[0].indexOf(match[2])
    links.push({ destination: match[2], index: match.index + Math.max(0, offset) })
  }

  const unique = new Map()
  for (const link of links) unique.set(link.index + '\u0000' + link.destination, link)
  return [...unique.values()].sort((left, right) => left.index - right.index)
}

function decodeEntity(value) {
  return value.replaceAll('&amp;', '&').replaceAll('&#35;', '#')
}

function splitDestination(raw) {
  const destination = decodeEntity(raw.trim())
  const hash = destination.indexOf('#')
  const query = destination.indexOf('?')
  const end = Math.min(...[hash, query, destination.length].filter((value) => value >= 0))
  return {
    destination,
    pathname: destination.slice(0, end),
    fragment: hash >= 0 ? destination.slice(hash + 1) : '',
  }
}

function markdownFile(filename) {
  const extension = path.extname(filename).toLowerCase()
  return extension === '.md' || extension === '.markdown'
}

function headingText(value) {
  return value
    .replace(/\{#([^}]+)\}\s*$/, '')
    .replace(/<[^>]*>/g, '')
    .replace(/!?\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/[`*_~]/g, '')
    .replace(/&amp;/g, '&')
    .trim()
}

function headingSlug(value) {
  return headingText(value)
    .toLowerCase()
    .replace(/[^\p{Letter}\p{Number}\p{Mark} _-]/gu, '')
    .trim()
    .replace(/\s+/g, '-')
}

function markdownAnchors(content) {
  const visible = maskFencedCode(content)
  const anchors = new Set()
  const counts = new Map()
  const addHeading = (raw) => {
    const explicit = raw.match(/\{#([^}]+)\}\s*$/)
    if (explicit) anchors.add(explicit[1].toLowerCase())
    const base = headingSlug(raw)
    if (!base) return
    const count = counts.get(base) || 0
    anchors.add(count === 0 ? base : `${base}-${count}`)
    counts.set(base, count + 1)
  }

  const lines = visible.split(/\r?\n/)
  for (let index = 0; index < lines.length; index++) {
    const atx = lines[index].match(/^\s{0,3}#{1,6}\s+(.+?)\s*#*\s*$/)
    if (atx) {
      addHeading(atx[1])
      continue
    }
    if (index + 1 < lines.length && /^(?:=+|-+)\s*$/.test(lines[index + 1]) && lines[index].trim()) {
      addHeading(lines[index])
      index++
    }
  }
  for (const match of visible.matchAll(/\b(?:id|name)\s*=\s*(["'])([^"']+)\1/gi)) {
    anchors.add(match[2].toLowerCase())
  }
  return anchors
}

function safeLoopbackContext(relative, line) {
  return localRunDocs.some((pattern) => pattern.test(relative)) && localContext.test(line)
}

async function main() {
  const root = await realpath(path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..'))
  const documents = await discoverDocuments(root)
  const contexts = new Map()
  const directoryNames = new Map()
  const anchorCache = new Map()
  const issues = []
  const issueKeys = new Set()
  let scannedBytes = 0
  let checkedLinks = 0
  let checkedAnchors = 0
  let externalLinks = 0

  function addIssue(context, index, code, severity, message, target) {
    const location = locationAt(context.starts, Math.max(0, index))
    const key = [context.relative, location.line, location.column, code, target || ''].join('\u0000')
    if (issueKeys.has(key)) return
    issueKeys.add(key)
    const issue = { code, severity, file: context.relative, ...location, message }
    if (target) issue.target = target.slice(0, 512)
    issues.push(issue)
  }

  async function load(absolute, relative) {
    const cached = contexts.get(absolute)
    if (cached) return cached
    const stat = await lstat(absolute)
    if (!stat.isFile()) throw new Error('document is not a regular file')
    if (stat.size > limits.file_bytes)
      throw new LimitError(`${relative} exceeds ${limits.file_bytes} bytes`)
    scannedBytes += stat.size
    if (scannedBytes > limits.total_bytes)
      throw new LimitError(`public documents exceed ${limits.total_bytes} bytes`)
    const buffer = await readFile(absolute)
    let content
    try {
      content = new TextDecoder('utf-8', { fatal: true }).decode(buffer)
    } catch {
      content = ''
    }
    const context = {
      absolute,
      relative,
      content,
      starts: lineStarts(content),
      utf8: content !== '' || buffer.length === 0,
    }
    contexts.set(absolute, context)
    return context
  }

  async function exactCase(absolute) {
    const relative = path.relative(root, absolute)
    let current = root
    for (const segment of relative.split(path.sep)) {
      let names = directoryNames.get(current)
      if (!names) {
        names = new Set(await readdir(current))
        directoryNames.set(current, names)
      }
      if (!names.has(segment)) return false
      current = path.join(current, segment)
    }
    return true
  }

  async function anchors(absolute, relative) {
    const cached = anchorCache.get(absolute)
    if (cached) return cached
    const context = await load(absolute, relative)
    const found = markdownAnchors(context.content)
    anchorCache.set(absolute, found)
    return found
  }

  for (const document of documents) {
    const context = await load(document.absolute, document.relative)
    if (!context.utf8) {
      addIssue(context, 0, 'invalid_utf8', 'error', 'Public documentation must be valid UTF-8.')
      continue
    }

    for (const match of context.content.matchAll(/file:\/\/[^\s<>'")\]]*/gi)) {
      addIssue(
        context,
        match.index,
        'file_uri',
        'error',
        'file:// links cannot work for repository readers.',
        'file://…',
      )
    }
    for (const match of context.content.matchAll(/\/Users\/(?:[^\s<>'"`)\]]+)/g)) {
      addIssue(
        context,
        match.index,
        'absolute_developer_path',
        'error',
        'Absolute developer paths must not appear in public documentation.',
        '/' + 'Users/…',
      )
    }
    let workspaceOffset = context.content.indexOf(root)
    while (workspaceOffset >= 0) {
      // In the Linux verifier the root is /work. It is a complete path
      // component in /work/docs, but only a prefix in .github/workflows.
      const next = context.content[workspaceOffset + root.length] || ''
      if (!/[\p{L}\p{N}_-]/u.test(next)) {
        addIssue(
          context,
          workspaceOffset,
          'absolute_developer_path',
          'error',
          'The current workspace path must not appear in public documentation.',
          '<current-workspace>',
        )
      }
      workspaceOffset = context.content.indexOf(root, workspaceOffset + root.length)
    }
    for (const match of context.content.matchAll(/OWNER\/REPOSITORY/g)) {
      addIssue(
        context,
        match.index,
        'publication_placeholder',
        'blocker',
        'Replace OWNER/REPOSITORY only after the publication owner chooses the canonical repository.',
        match[0],
      )
    }
    for (const match of context.content.matchAll(
      /https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?(?:\/[^\s<>'")\]}]*)?/gi,
    )) {
      const line = lineAt(context.content, match.index)
      if (!safeLoopbackContext(context.relative, line)) {
        addIssue(
          context,
          match.index,
          'undocumented_loopback_link',
          'error',
          'Loopback URLs are allowed only in explicit local quickstart, API, demo, or test contexts.',
          match[0].replace(/[.,;:]+$/, ''),
        )
      }
    }

    for (const link of extractLinks(context.content)) {
      checkedLinks++
      if (checkedLinks > limits.links) throw new LimitError(`documentation links exceed ${limits.links}`)
      const split = splitDestination(link.destination)
      if (/^file:/i.test(split.destination)) {
        addIssue(
          context,
          link.index,
          'file_uri',
          'error',
          'file:// links cannot work for repository readers.',
          'file://…',
        )
        continue
      }
      if (/^[a-z][a-z\d+.-]*:/i.test(split.destination) || split.destination.startsWith('//')) {
        externalLinks++
        continue
      }
      if (split.pathname.startsWith('/')) continue

      let decodedPath
      let decodedFragment
      try {
        decodedPath = decodeURIComponent(split.pathname || '')
        decodedFragment = decodeURIComponent(split.fragment || '')
      } catch {
        addIssue(
          context,
          link.index,
          'invalid_link_encoding',
          'error',
          'Relative link contains invalid percent encoding.',
          link.destination,
        )
        continue
      }
      if (decodedPath.includes('\u0000')) {
        addIssue(
          context,
          link.index,
          'invalid_link_path',
          'error',
          'Relative link contains a NUL byte.',
          link.destination,
        )
        continue
      }
      const target = decodedPath
        ? path.resolve(path.dirname(context.absolute), decodedPath)
        : context.absolute
      if (!isWithin(root, target)) {
        addIssue(
          context,
          link.index,
          'outside_repository',
          'error',
          'Relative link resolves outside the repository.',
          link.destination,
        )
        continue
      }

      let stat
      try {
        stat = await lstat(target)
      } catch (error) {
        if (error?.code === 'ENOENT') {
          addIssue(
            context,
            link.index,
            'missing_target',
            'error',
            'Relative link target does not exist.',
            link.destination,
          )
          continue
        }
        throw error
      }
      if (!stat.isFile()) {
        addIssue(
          context,
          link.index,
          'non_regular_target',
          'error',
          'Relative links must resolve to regular in-repository files.',
          link.destination,
        )
        continue
      }
      if (!(await exactCase(target))) {
        addIssue(
          context,
          link.index,
          'path_case_mismatch',
          'error',
          'Relative link does not match the target path case exactly.',
          link.destination,
        )
        continue
      }

      if (decodedFragment && markdownFile(target)) {
        checkedAnchors++
        const targetRelative = portable(path.relative(root, target))
        const available = await anchors(target, targetRelative)
        const requested = decodedFragment.toLowerCase().replace(/^user-content-/, '')
        if (!available.has(requested) && !/^l\d+(?:-l\d+)?$/i.test(requested)) {
          addIssue(
            context,
            link.index,
            'missing_anchor',
            'error',
            'Local Markdown anchor does not match a heading or explicit ID.',
            link.destination,
          )
        }
      }
    }
  }

  issues.sort(
    (left, right) =>
      left.file.localeCompare(right.file) ||
      left.line - right.line ||
      left.column - right.column ||
      left.code.localeCompare(right.code),
  )
  const blockers = issues.filter((issue) => issue.severity === 'blocker').length
  const errors = issues.filter((issue) => issue.severity === 'error').length
  const result = {
    schema_version: 1,
    status: blockers ? 'BLOCKED' : errors ? 'FAIL' : 'PASS',
    scanned_files: documents.length,
    scanned_bytes: scannedBytes,
    checked_links: checkedLinks,
    checked_anchors: checkedAnchors,
    external_links: externalLinks,
    errors,
    blockers,
    limits,
    issues,
  }
  console.log(JSON.stringify(result, null, 2))
  if (issues.length) process.exitCode = 1
}

try {
  await main()
} catch (error) {
  const message = error instanceof Error ? error.message : 'unknown checker failure'
  console.log(
    JSON.stringify(
      {
        schema_version: 1,
        status: 'ERROR',
        errors: 1,
        blockers: 0,
        limits,
        issues: [
          {
            code: error instanceof LimitError ? 'limit_exceeded' : 'checker_error',
            severity: 'error',
            message: message.replace(/\/Users\/[^\s]+/g, '<absolute-path>'),
          },
        ],
      },
      null,
      2,
    ),
  )
  process.exitCode = 2
}
