// Exercise the CI decision itself with real CLI results from disposable suites.
// Keep captured diagnostics and JSON out of test output, including failures.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import test from 'node:test'
import { isDeepStrictEqual as same } from 'node:util'

const cli = resolve(process.env.BLUE_SOC_RULES_CLI ?? 'bin/bluesoc')

function run(program, args) {
  const result = spawnSync(program, args, { encoding: 'utf8', timeout: 60_000, windowsHide: true })
  assert.ok(!result.error && !result.signal, 'Failed to run the local process.')
  return result
}

test('the offline CI check requires the intended regression', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'rules ci '))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  for (const file of ['check.mjs', 'checkout.yaml', 'third-export.yaml']) {
    copyFileSync(new URL(file, import.meta.url), join(dir, file))
  }
  const check = (program) => run(process.execPath, [join(dir, 'check.mjs'), program])
  const third = join(dir, 'third-export.yaml')
  const parts = readFileSync(third, 'utf8').split('broken: |\n')
  assert.equal(parts.length, 2)
  const [reviewed, broken] = parts
  const good = check(cli)
  assert.ok(good.status === 0 && good.stdout.startsWith('PASS') && !good.stderr)

  function rejected(program) {
    const result = check(program)
    assert.equal(result.status, 1)
    assert.ok(!result.stdout && result.stderr, 'Expected a failed CI check without a summary.')
    assert.ok(!/GridReader|SheetViewer|LedgerExport|"attrs"|"suites"/u.test(result.stderr))
  }
  await t.test('a missing executable fails the check', () => rejected(join(dir, 'absent')))

  const repaired = broken.replace('GridReader.exe', 'SheetViewer.exe')
  const wrongField = repaired.replace('LedgerExport.exe', 'Other.exe')
  const extraHits = broken.replace('GridReader.exe', 'Scheduler.exe')
  const tooBroad = broken.replace(/^ +ParentImage\|endswith: .*\n/mu, '')
  const unsupported = broken.replace('ParentImage|endswith', 'ParentImage|regex')
  const negatives = ['e03', 'e04']
  for (const [name, variant, code, missed, unexpected, reason] of [
    ['invalid rule', unsupported, 2],
    ['no regression', repaired, 0, [], []],
    ['wrong field', wrongField, 1, ['e06'], [], 'Failed predicate on Image.'],
    ['negative hits without losing e06', tooBroad, 1, [], negatives],
    ['also matched negatives', extraHits, 1, ['e06'], negatives, 'Failed predicate on ParentImage.'],
  ]) {
    await t.test(name, () => {
      // The initial A/B run must still pass. Only the broken draft changes.
      assert.ok(variant !== broken)
      writeFileSync(third, reviewed + 'broken: |\n' + variant)
      const args = ['rules', 'test', '--suite', third, '--format', 'json']
      assert.equal(run(cli, args).status, 0)
      const result = run(cli, [...args, '--variant', 'broken'])
      assert.equal(result.status, code)
      assert.ok(!result.stderr)
      let output
      try {
        output = JSON.parse(result.stdout)
      } catch {
        assert.fail('The CLI returned invalid JSON.')
      }
      assert.ok(output.status === ['pass', 'regression', 'error'][code])
      if (code === 2) {
        assert.ok(same(output.suites, []))
      } else {
        const [suite] = output.suites
        assert.ok(same(suite.missed, missed) && same(suite.unexpected, unexpected))
        assert.ok(suite.changes.find((c) => c.id === 'e06')?.reason === reason)
      }
      rejected(cli)
    })
  }
})
