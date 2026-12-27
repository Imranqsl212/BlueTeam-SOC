import test from 'node:test'
import assert from 'node:assert/strict'
import { conditionLabel, issueLine, lineSelection, ruleDiagnostic } from './diagnostic.ts'

test('rule diagnostics preserve the original contract and locate a failed modifier', () => {
  const problem =
    'line 12: unsupported modifier "regex", use a plain field, |endswith, |startswith or |contains'
  assert.equal(issueLine(problem), 12)
  assert.equal(ruleDiagnostic(problem, false), problem)
  assert.match(ruleDiagnostic(problem, true), /^Строка 12\. Модификатор "regex".*\|contains\./u)
  assert.equal(issueLine('line 0: invalid'), undefined)
  assert.equal(issueLine('unrelated line 2: diagnostic'), undefined)
  assert.equal(issueLine('provide one YAML rule: yaml: line 11: invalid'), 11)
  assert.equal(issueLine('candidate rule: line 6: invalid'), 6)
})

test('offer the source category and selection correction without guessing a replacement', () => {
  for (const [message, expected] of [
    [
      'unsupported detection: provide one named selection and set condition to its name',
      /один именованный набор условий.*condition/u,
    ],
    [
      'line 8: unsupported logsource.category "reports", use a mapped event category',
      /Строка 8.*"reports".*logsource\.category/u,
    ],
    ['line 7: invalid predicate value, wildcards are unsupported', /Строка 7.*Знаки подстановки/u],
    ['line 4: duplicate rule key "id"', /Ключ "id" .*повторяется/u],
    [
      'line 3: invalid predicate value, provide a non-empty string of up to 1024 bytes',
      /непустая строка/u,
    ],
    ['logsource.product must be a literal product name', /logsource\.product/u],
    ['keep the same rule ID when comparing revisions', /исходный id/u],
  ])
    assert.match(ruleDiagnostic(message, true), expected)
  for (const key of ['constructor', '__proto__', 'unknown error'])
    assert.equal(ruleDiagnostic(key, true), key)
  assert.equal(conditionLabel('equals', true), 'равно')
  assert.equal(conditionLabel('endswith', true), 'оканчивается на')
  assert.equal(conditionLabel('startswith', false), 'startswith')
  assert.equal(conditionLabel('custom', true), 'custom')
})

test('a textarea selects the exact requested row even after non-BMP and empty lines', () => {
  const text = 'title: тест 🔷\n\n  name: test\nlast'
  for (const n of [1, 2, 3, 4]) {
    const range = lineSelection(text, n)
    assert.ok(range)
    assert.equal(text.slice(...range), text.split('\n')[n - 1])
  }
  for (const n of [undefined, -1, 0, 0.5, 5, NaN, Number.MAX_VALUE])
    assert.equal(lineSelection(text, n), undefined)
})
