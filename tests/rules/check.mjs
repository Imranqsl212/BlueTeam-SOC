// Exercise the shipped process and its exit codes. Do not print the captured
// output, even when a CLI error contains data that does not belong in CI.
import { spawnSync } from 'node:child_process'
import { isDeepStrictEqual as same } from 'node:util'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const program = resolve(process.argv[2] ?? 'bin/bluesoc')
const suites = fileURLToPath(new URL('.', import.meta.url))
const third = resolve(suites, 'third-export.yaml')

function check(condition, message) {
  if (!condition) throw new Error(message)
}

function run(path, code, status, ...extra) {
  const args = ['rules', 'test', '--suite', path, '--format', 'json', ...extra]
  const result = spawnSync(program, args, {
    timeout: 40_000,
    encoding: 'utf8',
    maxBuffer: 1024 * 1024,
    windowsHide: true,
  })
  check(!result.error && !result.signal, 'The rules process failed to run.')
  check(result.status === code && !result.stderr, 'Unexpected rules exit code or diagnostics.')
  let output
  try {
    output = JSON.parse(result.stdout)
  } catch {
    throw new Error('The rules process did not return JSON.')
  }
  check(output.schema === 'blue-soc-rules-result/1' && output.status === status, 'Wrong verdict.')
  check(Array.isArray(output.suites), 'Missing suite results.')
  check(
    !/SheetViewer|LedgerExport|GridReader|\/checkout|"actual"|"expected"/u.test(result.stdout),
    'Unreviewed values appeared in the output.',
  )
  return output.suites
}

const good = run(suites, 0, 'pass')
check(good.length === 2 && good.every((s) => s.status === 'pass'), 'Both examples must pass.')
const demo = good.find((s) => s.name === 'third-export')
const shop = good.find((s) => s.name === 'checkout')
check(
  demo?.total === 8 &&
    demo.base_matches === 3 &&
    demo.candidate_matches === 1 &&
    same(demo.retained, ['e06']) &&
    same(demo.removed, ['e03', 'e04']) &&
    same(demo.added, []),
  'The export comparison changed.',
)
check(
  shop?.total === 4 &&
    same(shop.retained, ['cart-57']) &&
    same(shop.removed, ['catalog-31', 'pack-86']) &&
    same(
      shop.buckets.map((b) => [b.base, b.candidate]),
      [
        [1, 0],
        [2, 1],
      ],
    ),
  'The storefront comparison changed.',
)

const [bad] = run(third, 1, 'regression', '--variant', 'broken')
check(
  bad?.name === demo.name &&
    bad.status === 'regression' &&
    same(bad.missed, ['e06']) &&
    same(bad.unexpected, []) &&
    same(bad.limitations, []) &&
    bad.snapshot === demo.snapshot &&
    bad.base_digest === demo.base_digest &&
    bad.candidate_digest !== demo.candidate_digest &&
    bad.changes.some(
      (c) => c.id === 'e06' && c.kind === 'removed' && c.reason === 'Failed predicate on ParentImage.',
    ),
  'Expected the broken parent condition to miss e06 on the same evidence.',
)
check(
  run(resolve(suites, 'absent.yaml'), 2, 'error').length === 0,
  'A missing suite must be an execution error.',
)
check(same(run(third, 0, 'pass'), [demo]), 'Restoring B must reproduce the full result.')
console.log(
  'PASS   Two local suites, one verified regression, one execution error, identical restored result.',
)
