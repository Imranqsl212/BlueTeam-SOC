import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const folder = 'docs/contribute/issues'
const read = (path) => readFileSync(join(root, path), 'utf8')
const files = readdirSync(join(root, folder)).sort()
const index = read('docs/contribute/README.md')

test('the contributor index links once to each numbered draft with its GitHub title', () => {
  assert.ok(files.length >= 5 && files.length <= 10)
  const links = [...index.matchAll(/\[([^\]]+)\]\(issues\/([^)]+)\)/g)]
  assert.deepEqual(links.map(([, , file]) => file).sort(), files)
  const titles = new Set()
  for (const [, title, file] of links) {
    assert.match(file, /^\d{2}-[a-z0-9-]+\.md$/)
    assert.equal(read(join(folder, file)).split('\n')[0], '# ' + title)
    assert.ok(!titles.has(title.toLowerCase()), title)
    titles.add(title.toLowerCase())
  }
})

// Check targets without executing any text from a Markdown document.
function checkTarget(command) {
  const go =
    /^GOPROXY=off go test -count=1(?: -run '\^(Test\w+)\$(?:\/\^[\w-]+\$)?')? \.\/([\w/-]+)$/.exec(
      command,
    )
  if (go) {
    const [, name, dir] = go
    const tests = readdirSync(join(root, dir)).filter((file) => file.endsWith('_test.go'))
    assert.ok(tests.length, command)
    if (name) {
      assert.ok(
        tests.some((file) => read(join(dir, file)).includes('func ' + name + '(')),
        command,
      )
    }
    return
  }
  if (command === 'npm run typecheck') {
    assert.ok(JSON.parse(read('package.json')).scripts.typecheck)
    return
  }
  const node = /^node (?:--test )?([\w/-]+)\/(\*\.test\.mjs|[\w.-]+\.mjs)$/.exec(command)
  assert.ok(node, command)
  const [, dir, name] = node
  if (name === '*.test.mjs') {
    assert.ok(
      readdirSync(join(root, dir)).some((file) => file.endsWith('.test.mjs')),
      command,
    )
  } else {
    assert.ok(statSync(join(root, dir, name)).isFile(), name)
  }
}

for (const file of files) {
  test(file + ' has a starting point, measurable outcomes and local checks', () => {
    const body = read(join(folder, file))
    assert.match(body, /^# [^\n]+\n\n\*\*Labels\*\* · `(good first issue|help wanted)`\n\n/)
    const sections = body.split(/^## (?:Where to start|Done when|Check)\n/m)
    assert.equal(sections.length, 4)
    const paths = [...body.matchAll(/`((?:internal|web|docs|tests|testdata)\/[\w./-]+)`/g)]
    assert.ok(paths.length, 'Provide an existing file path')
    for (const [, path] of paths) assert.ok(statSync(join(root, path)).isFile(), path)
    assert.ok((sections[2].match(/^- \[ \] .+/gm) || []).length >= 3)
    const shell = sections[3].match(/^```sh\n([^`]+)\n```$/m)
    assert.ok(shell, 'Provide a focused command')
    for (const command of shell[1].split('\n')) checkTarget(command)
  })
}
