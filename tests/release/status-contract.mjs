import assert from 'node:assert/strict'
import { lstatSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const statusPath = path.join(repository, 'docs/STATUS.md')
const maxStatusBytes = 512 * 1024
const currentHeading = /^## Current release candidate · (\d{4}-\d{2}-\d{2})$/gmu
const statusValues = ['PASS', 'FAIL', 'BLOCKED', 'NOT_RUN']

// A published preview and a private rehearsal have different distribution
// evidence. Both retain the same verdict, scope and independent gate check.
const privateNotice = 'No push, tag, package, image, or public release was published.'
const previewDate = '2026-12-22'
const previewTag = 'v0.2.0-rc.2'
const previewURL = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/' + previewTag
const previewSource = '080669dc3fc9591f64a8bee89be3b62099e86e7b'
const previewNotice =
  'Published preview [' + previewTag + '](' + previewURL + ') uses source `' + previewSource + '`.'
const signingNotice =
  'Only the checksum list is signed. Authenticode, Developer ID and Apple notarization remain open.'

export class StatusContractError extends Error {
  constructor(issues) {
    super(`release status contract failed:\n- ${issues.join('\n- ')}`)
    this.name = 'StatusContractError'
    this.issues = issues
  }
}

function currentSection(markdown, issues, now) {
  const matches = [...markdown.matchAll(currentHeading)]
  if (matches.length !== 1) {
    issues.push('expected exactly one dated "## Current release candidate · YYYY-MM-DD" section')
    return ''
  }
  const match = matches[0]
  const date = match[1]
  const parsed = new Date(`${date}T00:00:00.000Z`)
  if (Number.isNaN(parsed.valueOf()) || parsed.toISOString().slice(0, 10) !== date) {
    issues.push('current candidate heading has an invalid calendar date')
  } else if (date > now.toISOString().slice(0, 10)) {
    issues.push('current candidate heading date is in the future')
  }
  const start = match.index
  const following = markdown.slice(start + match[0].length)
  const nextHeading = following.search(/^## /mu)
  return markdown.slice(
    start,
    nextHeading === -1 ? markdown.length : start + match[0].length + nextHeading,
  )
}

function requirePattern(section, pattern, message, issues) {
  if (!pattern.test(section)) issues.push(message)
}

export function validateStatus(markdown, options = {}) {
  const now = options.now ?? new Date()
  const issues = []
  if (typeof markdown !== 'string' || markdown.length === 0) {
    throw new StatusContractError(['STATUS.md must be nonempty UTF-8 text'])
  }
  if (Buffer.byteLength(markdown, 'utf8') > maxStatusBytes) {
    issues.push(`STATUS.md exceeds the ${maxStatusBytes}-byte bound`)
  }
  if (markdown.includes('\u0000')) issues.push('STATUS.md contains a NUL byte')

  const section = currentSection(markdown, issues, now)
  if (section.length > 0) {
    requirePattern(
      section,
      /^Verdict: PREVIEW ONLY$/mu,
      'current candidate verdict must be PREVIEW ONLY',
      issues,
    )
    requirePattern(
      section,
      /^Actual agent concurrency: 4 \(lead \+ 3 workers\)\.$/mu,
      'current candidate must state actual concurrency as 4 (lead + 3 workers)',
      issues,
    )
    requirePattern(
      section,
      /authenticated (?:device )?enrollment/iu,
      'current candidate must describe the scope of authenticated enrollment',
      issues,
    )
    requirePattern(
      section,
      /TLS (?:receiver|transport|network profile)/u,
      'current candidate must identify the authenticated TLS boundary',
      issues,
    )
    requirePattern(
      section,
      /clean public history/iu,
      'current candidate must name the clean public history blocker',
      issues,
    )
    requirePattern(
      section,
      /internal instructions/iu,
      'current candidate must explain that internal instructions remain in tracked history',
      issues,
    )
    requirePattern(
      section,
      /no live (?:AI|model)[^.\n]*provider|no live provider[^.\n]*(?:AI|model)/iu,
      'current candidate must state that no live AI/provider pair was tested',
      issues,
    )
    const date = section.match(/\d{4}-\d{2}-\d{2}/u)[0]
    if (date < previewDate) {
      if (!section.includes(privateNotice) || section.includes('Published preview [')) {
        issues.push('private candidate must state that nothing was published externally')
      }
    } else {
      const notices = section.split('\n').filter((line) => line.startsWith('Published preview '))
      if (notices.length !== 1 || notices[0] !== previewNotice) {
        issues.push('current preview must identify the exact release link and source revision')
      }
      if (section.includes(privateNotice)) issues.push('conflicting publication claims')
      if (!section.includes(signingNotice)) issues.push('missing preview signing limits')
      requirePattern(
        section,
        /^\| `make release-check` \| FAIL \| Valid register, 0\/25 credited\./mu,
        'current preview must report the failed production gate check',
        issues,
      )
    }

    for (const status of statusValues) {
      const row = new RegExp(`^\\|[^\\n|]+\\|\\s*${status}\\s*\\|`, 'mu')
      if (!row.test(section))
        issues.push(`current candidate evidence table is missing an exact ${status} row`)
    }
    const commands = section.match(/`[^`\n]+`/gu) ?? []
    if (new Set(commands).size < 4) {
      issues.push('current candidate must record at least four exact commands or command targets')
    }

    const forbidden = [
      [/\/(?:Users|home)\/[^\s)`]+/u, 'absolute POSIX developer path'],
      [/[A-Za-z]:\\Users\\[^\s)`]+/u, 'absolute Windows developer path'],
      [/Verdict:\s*(?:READY FOR OWNER REVIEW|READY|BLOCKED)/iu, 'unsupported ready or blocked verdict'],
      [/\b(?:pushed|published) to (?:GitHub|a public repository)\b/iu, 'external publication claim'],
      [/\bpublic release is available\b/iu, 'public availability claim'],
      [
        /\b(?:workers?|agents?) (?:are|remain) (?:active|running)|\bwork continues? (?:in the background|after handoff)/iu,
        'claim that work continues after execution stops',
      ],
    ]
    for (const [pattern, label] of forbidden) {
      if (pattern.test(section)) issues.push(`current candidate contains ${label}`)
    }
  }

  if (issues.length > 0) throw new StatusContractError(issues)
  return {
    valid: true,
    verdict: 'PREVIEW ONLY',
    concurrency: 4,
    status_values: statusValues,
  }
}

function validFixture() {
  return `# Blue SOC status

## Current release candidate · 2026-12-18

Verdict: PREVIEW ONLY

Actual agent concurrency: 4 (lead + 3 workers).

Authenticated device enrollment used a TLS receiver on an isolated test network. A clean public history still requires removing internal instructions from tracked publication content. No live AI or provider pair was tested for this candidate.

No push, tag, package, image, or public release was published.

| Check | Status | Observation |
| --- | --- | --- |
| \`make test\` | PASS | Synthetic test passed. |
| \`node tests/release/hygiene.mjs\` | FAIL | Internal instructions remain tracked. |
| Independent installation | BLOCKED | No signed archive was supplied. |
| \`make verify-team\` | NOT_RUN | No disposable database was started. |

Verification also used \`make release-test\`.
`
}

function expectFailure(name, markdown, pattern, now = new Date('2026-12-18T23:59:59.000Z')) {
  assert.throws(
    () => validateStatus(markdown, { now }),
    (error) => error instanceof StatusContractError && error.issues.some((issue) => pattern.test(issue)),
    name,
  )
}

export function runStatusContractSelfTest() {
  const fixture = validFixture()
  assert.deepEqual(validateStatus(fixture, { now: new Date('2026-12-18T23:59:59.000Z') }), {
    valid: true,
    verdict: 'PREVIEW ONLY',
    concurrency: 4,
    status_values: statusValues,
  })
  const cases = [
    [
      'missing current section',
      fixture.replace('## Current release candidate', '## Candidate'),
      /exactly one dated/u,
    ],
    ['future date', fixture.replace('2026-12-18', '2999-01-01'), /future/u],
    ['wrong verdict', fixture.replace('PREVIEW ONLY', 'READY'), /verdict/u],
    [
      'wrong concurrency',
      fixture.replace('4 (lead + 3 workers)', '3 (lead + 2 workers)'),
      /concurrency/u,
    ],
    [
      'missing enrollment',
      fixture.replaceAll(/authenticated (?:device )?enrollment/giu, 'device setup'),
      /enrollment/u,
    ],
    ['missing TLS boundary', fixture.replace('TLS receiver', 'local service'), /TLS boundary/u],
    [
      'missing clean history',
      fixture.replace('clean public history', 'source tree'),
      /clean public history/u,
    ],
    [
      'missing provider boundary',
      fixture.replace('No live AI or provider pair', 'No optional pair'),
      /AI\/provider/u,
    ],
    ['missing NOT_RUN', fixture.replace('NOT_RUN', 'BLOCKED'), /NOT_RUN/u],
    [
      'developer path',
      fixture.replace('Synthetic test passed.', 'Checked /' + 'Users/example/project.'),
      /developer path/u,
    ],
    ['publication claim', `${fixture}\nPublished to GitHub.\n`, /publication claim/u],
    ['background claim', `${fixture}\nWorkers remain running.\n`, /execution stops/u],
  ]
  for (const [name, markdown, pattern] of cases) expectFailure(name, markdown, pattern)
  const now = new Date('2026-12-22T23:59:59.000Z')
  const preview = fixture
    .replace('2026-12-18', previewDate)
    .replace(privateNotice, previewNotice + '\n\n' + signingNotice)
    .replace(
      '`node tests/release/hygiene.mjs` | FAIL | Internal instructions remain tracked.',
      '`make release-check` | FAIL | Valid register, 0/25 credited.',
    )
  assert.equal(validateStatus(preview, { now }).valid, true)
  const releaseCases = [
    ['unpublished RC2', fixture.replace('2026-12-18', previewDate), /exact release link/u],
    ['published rehearsal', fixture + previewNotice, /nothing was published/u],
    ['previous source', preview.replace(previewSource, '0'.repeat(40)), /source revision/u],
    ['changed tag', preview.replace(previewURL, previewURL + '0'), /exact release link/u],
    ['duplicate releases', preview + previewNotice, /exact release link/u],
    ['conflicting publication', preview + privateNotice, /conflicting publication/u],
    ['missing signing scope', preview.replace(signingNotice, ''), /signing limits/u],
    ['changed gate count', preview.replace('0/25', '1/25'), /failed production gate/u],
    ['false gate success', preview.replace('FAIL', 'PASS'), /failed production gate/u],
  ]
  for (const [name, markdown, pattern] of releaseCases) expectFailure(name, markdown, pattern, now)
  return cases.length + releaseCases.length
}

function loadStatus() {
  const info = lstatSync(statusPath)
  if (!info.isFile() || info.isSymbolicLink() || info.size === 0 || info.size > maxStatusBytes) {
    throw new StatusContractError([
      'docs/STATUS.md must be a nonempty bounded regular file, not a symlink',
    ])
  }
  return readFileSync(statusPath, 'utf8')
}

function main() {
  const args = process.argv.slice(2)
  if (args.some((argument) => argument !== '--self-test')) {
    throw new StatusContractError(['usage: node tests/release/status-contract.mjs [--self-test]'])
  }
  const result = validateStatus(loadStatus())
  const negativeCases = args.includes('--self-test') ? runStatusContractSelfTest() : 0
  process.stdout.write(`${JSON.stringify({ ...result, negative_cases: negativeCases })}\n`)
}

const invokedDirectly =
  process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)

if (invokedDirectly) {
  try {
    main()
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    process.stderr.write(`${message}\n`)
    process.exitCode = 2
  }
}
