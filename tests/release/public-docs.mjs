#!/usr/bin/env node

import assert from 'node:assert/strict'
import { readFile, stat } from 'node:fs/promises'
import { dirname, isAbsolute, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const MAX_DOCUMENT_BYTES = 512 * 1024
const REPOSITORY_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')

function issue(code, detail) {
  return { code, detail }
}

async function readBoundedFile(root, path) {
  const absolute = resolve(root, path)
  const withinRoot = relative(root, absolute)
  if (withinRoot === '..' || withinRoot.startsWith(`..${sep}`) || isAbsolute(withinRoot)) {
    throw new Error(`${path} leaves the repository root`)
  }

  const metadata = await stat(absolute)
  if (!metadata.isFile()) {
    throw new Error(`${path} is not a regular file`)
  }
  if (metadata.size > MAX_DOCUMENT_BYTES) {
    throw new Error(`${path} exceeds ${MAX_DOCUMENT_BYTES} bytes`)
  }
  return readFile(absolute, 'utf8')
}

function makeTargets(makefile) {
  const targets = new Set()
  for (const line of makefile.split(/\r?\n/u)) {
    const match = /^([A-Za-z0-9][A-Za-z0-9_.-]*)(?:\s+[^:=\s]+)*\s*:(?!=)/u.exec(line)
    if (match) targets.add(match[1])
  }
  return targets
}

function shellBlocks(markdown) {
  const blocks = []
  const pattern = /```(?:sh|shell|bash)\s*\n([\s\S]*?)```/giu
  for (const match of markdown.matchAll(pattern)) blocks.push(match[1])
  return blocks
}

function commandLines(markdown) {
  return shellBlocks(markdown)
    .flatMap((block) => block.replace(/\\\r?\n[ \t]*/gu, ' ').split(/\r?\n/u))
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith('#'))
}

function firstPathArgument(line, command) {
  const tokens = line.split(/\s+/u)
  if (tokens[0] !== command) return null
  return tokens.find((token, index) => index > 0 && !token.startsWith('-')) ?? null
}

const quickstart = [
  'git clone https://github.com/Imranqsl212/BlueTeam-SOC.git',
  'cd BlueTeam-SOC',
  'make bootstrap',
  'make doctor',
  'make demo PORT=0',
]

async function validateCommands(root, markdown, targets, label) {
  const issues = []
  const team = []
  const isReadme = ['README.md', 'README.ru.md'].includes(label)
  const exact = shellBlocks(markdown).filter(
    (block) => block.trim().replaceAll('\r\n', '\n') === quickstart.join('\n'),
  )
  const setup = commandLines(markdown).filter((line) => /^(?:git|cd)\s/u.test(line))
  const verifiedSetup = isReadme && exact.length === 1 && setup.length === 2
  if (isReadme && !verifiedSetup) {
    issues.push(
      issue('DOC_QUICKSTART', label + ': expected the approved clone and demo block exactly once'),
    )
  }
  for (const [, target] of markdown.matchAll(/`make ([A-Za-z0-9_.-]+)(?: [^`\n]*)?`/gu)) {
    if (!targets.has(target)) issues.push(issue('DOC_MAKE_TARGET_MISSING', label + ': ' + target))
  }
  const pinnedInstaller =
    'curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/b90a12b59626ced5dac3a13a90c7e699abef2903/ops/install/lite.sh | sh -s -- --start'
  for (const line of commandLines(markdown)) {
    if (['README.md', 'README.ru.md'].includes(label) && line === pinnedInstaller) continue
    if (/[;&|]|\$\(|`/u.test(line)) {
      issues.push(issue('DOC_COMMAND_UNBOUNDED', `${label}: ${line}`))
      continue
    }

    const tokens = line.split(/\s+/u)
    if (verifiedSetup && (line === quickstart[0] || line === quickstart[1])) continue
    if (tokens[0] === './bin/bluesoc') {
      team.push(tokens.join(' '))
      continue
    }
    if (tokens[0] === 'make') {
      const target = tokens.find(
        (token, index) => index > 0 && !token.startsWith('-') && !token.includes('='),
      )
      if (!target || !targets.has(target)) {
        issues.push(issue('DOC_MAKE_TARGET_MISSING', `${label}: ${target ?? line}`))
      }
      continue
    }

    let referencedPath = null
    if (tokens[0] === 'node') {
      referencedPath = firstPathArgument(line, 'node')
    } else if (tokens[0] === 'cargo') {
      const manifestIndex = tokens.indexOf('--manifest-path')
      if (manifestIndex >= 0) referencedPath = tokens[manifestIndex + 1] ?? null
    } else {
      issues.push(issue('DOC_COMMAND_UNRECOGNIZED', `${label}: ${tokens[0]}`))
      continue
    }

    if (!referencedPath || isAbsolute(referencedPath) || referencedPath.includes('..')) {
      issues.push(issue('DOC_COMMAND_PATH_INVALID', `${label}: ${line}`))
      continue
    }
    try {
      await readBoundedFile(root, referencedPath)
    } catch {
      issues.push(issue('DOC_COMMAND_PATH_MISSING', `${label}: ${referencedPath}`))
    }
  }
  // Both processes use the same fresh projection, workspace, policy and PG socket.
  // Only the first owns the receiver and loads the isolated lab rule.
  const shared =
    './bin/bluesoc serve -profile team -team-fleet -db ../bluesoc-lab/projection.db ' +
    '-access ../bluesoc-lab/access.json -pg-socket ../bluesoc-lab/pg -fleet-workspace fleet-orchid'
  const primary =
    shared +
    ' -fleet-listen 127.0.0.1:9443 -fleet-dir ../bluesoc-lab/receiver -fleet-rule tests/fleetlab/benign.yml -port 8123'
  if (team.length !== 2 || team[0] !== primary || team[1] !== shared + ' -port 8125') {
    issues.push(
      issue(
        'DOC_TEAM_EXAMPLES',
        label + ': expected one Team Fleet receiver and one UI on the shared projection',
      ),
    )
  }
  return issues
}

function validateEnglish(readme) {
  const issues = []
  if (!/^# Blue SOC\s*$/mu.test(readme.split(/\r?\n/u)[0] ?? '')) {
    issues.push(issue('DOC_ENGLISH_DEFAULT', 'README.md must start with an English title'))
  }
  if (!/\[[^\]]*Русск[^\]]*\]\(README\.ru\.md\)/iu.test(readme)) {
    issues.push(issue('DOC_RUSSIAN_LINK_MISSING', 'README.md must link to README.ru.md'))
  }
  if (!/offline/iu.test(readme) || !/without[^.\n]*(?:cloud|model)/iu.test(readme)) {
    issues.push(issue('DOC_OFFLINE_NO_AI_MISSING', 'README.md must explain offline/no-model use'))
  }
  if (!/Hardware[^.\n]*hosting[^.\n]*third-party[^.\n]*cost money/iu.test(readme)) {
    issues.push(issue('DOC_COST_BOUNDARY_MISSING', 'README.md must distinguish external costs'))
  }
  return issues
}

function validateRussian(readme) {
  const issues = []
  if (!/\[[^\]]*English README[^\]]*\]\(README\.md\)/iu.test(readme)) {
    issues.push(issue('DOC_ENGLISH_LINK_MISSING', 'README.ru.md must link to README.md'))
  }
  if (!/без интернета/iu.test(readme) || !/No AI/iu.test(readme)) {
    issues.push(issue('DOC_RU_OFFLINE_NO_AI_MISSING', 'README.ru.md must explain offline/No AI use'))
  }
  if (!/могут стоить денег/iu.test(readme)) {
    issues.push(issue('DOC_RU_COST_BOUNDARY_MISSING', 'README.ru.md must distinguish external costs'))
  }
  return issues
}

function validateDeployment(markdown, label) {
  const text = markdown.replace(/[*`]/gu, '').replace(/\s+/gu, ' ')
  const ru = label.endsWith('.ru.md')
  const readme = label.startsWith('README.')
  const required = [
    [
      'preparation screen without a receiver',
      /without a receiver[^.]*preparation screen/iu,
      /без при[её]мника[^.]*экран подготовки/iu,
    ],
    [
      'explicit Lite receiver',
      /Lite[^.]*only with -fleet-listen\b/iu,
      /Lite[^.]*только с параметром -fleet-listen\b/iu,
    ],
    ['single-use grant', /single-use grant/iu, /одноразовое приглашение/iu],
    [
      'default Team snapshot',
      /fixed SQLite evidence snapshot by default/iu,
      /по умолчанию Team[^.]*фиксированный снимок SQLite/iu,
    ],
    ['one host', /one trusted host/iu, /одном доверенном хосте/iu],
    ['one receiver', /one receiver/iu, /один при[её]мник/iu],
    ['agent connection', /-fleet-host\b/u],
    ['certificate authentication', /mutual TLS|mTLS/u],
    ['Team opt-in', /serve -profile team -team-fleet\b/u],
    ['Team database', /PostgreSQL/u],
  ]
  if (readme) {
    required.push(
      ['Lite registry choice', /-fleet-indexed\b/u],
      ['isolated Team Fleet exercise', /make verify-team-fleet\b/u],
      ['Team Fleet launcher', /make team-fleet\b/u],
      ['one writer', /one writer/iu, /один процесс записи/iu],
      ['synthetic file test', /synthetic endpoint spool/iu, /синтетическую очередь событий/iu],
      ['no host collection in file test', /no host collector/iu, /не запускает коллектор/iu],
      ['lab rule trigger', /process_start/u],
      ['first sample', /process_observed/u],
      ['prepared sample from source', /make demo PORT=0/u],
      ['local package', /\.\/packages\/darwin-arm64\/bluesoc serve -port 0/u],
      ['specific negative example', /DifferentParent\.exe/u],
      ['test failure', /Missed · e06/u, /Пропущены · e06/u],
      ['restore', /Restore saved rule/u, /Вернуть сохранённый текст/u],
      ['walkthrough', /docs\/screenshots\/case\.mp4/u],
      ['positive and negative examples', /e06[^.]{0,60}e03[^.]{0,15}e04/u],
    )
  }
  const issues = []
  for (const [detail, en, local = en] of required) {
    if (!(ru ? local : en).test(text))
      issues.push(issue('DOC_DEPLOYMENT_MISSING', label + ': ' + detail))
  }
  return issues
}

function validatePortable(markdown) {
  const commands = commandLines(markdown).filter((line) => line.startsWith('./bin/bluesoc-agent '))
  const expected = [
    'check -grant enroll-edge01.json',
    'enroll -state ./device -grant enroll-edge01.json',
    'verify -state ./device',
    'run -state ./device',
    'run -state ./device -process-scope single:$APP_PID',
  ]
  if (
    commands.length !== expected.length ||
    expected.some((args, i) => commands[i] !== './bin/bluesoc-agent ' + args)
  ) {
    return [
      issue(
        'DOC_PORTABLE_COMMANDS',
        'docs/portable.ru.md: check, enroll, verify and bounded run examples must agree',
      ),
    ]
  }
  return []
}

function validatePublicSurface(markdown, label) {
  const issues = []
  const internalPatterns = [
    [/(?:^|[\s('"`])\/Users\//mu, 'absolute macOS developer path'],
    [/[A-Za-z]:\\Users\\/u, 'absolute Windows developer path'],
    [/\bMASTER_PROMPT\.md\b/iu, 'internal master prompt'],
    [/\bAGENTS\.md\b/iu, 'internal agent instructions'],
    [/(?:^|[^A-Za-z0-9_])\.work(?:\/|\\|\b)/mu, 'internal .work path'],
  ]
  for (const [pattern, description] of internalPatterns) {
    if (pattern.test(markdown)) {
      issues.push(issue('DOC_INTERNAL_PATH', `${label}: ${description}`))
    }
  }

  if (/OWNER\/REPOSITORY|YOUR[-_ ]?(?:ORG|REPOSITORY)|example\.com\/OWNER/iu.test(markdown)) {
    issues.push(issue('DOC_PLACEHOLDER', `${label}: repository placeholder`))
  }
  if (/img\.shields\.io|!\[[^\]]*(?:build|coverage|release)[^\]]*\]\(https?:\/\//iu.test(markdown)) {
    issues.push(issue('DOC_UNEARNED_BADGE', `${label}: remote status badge`))
  }
  if (
    /ready for production|production-ready|published (?:release|package)|available (?:now )?on GitHub Releases|готов[ао]? к продакшену|опубликован(?:ный)? релиз/iu.test(
      markdown,
    )
  ) {
    issues.push(issue('DOC_PUBLICATION_PROMISE', `${label}: unsupported publication claim`))
  }
  // A contradictory claim remains invalid even when the document also contains
  // the accurate instructions. Keep the checks scoped to concrete regressions.
  const text = markdown.replace(/[*`]/gu, '').replace(/\s+/gu, ' ')
  const unsupported = [
    /Fleet is (?:only|always) a preparation screen|no fleet management|Add server (?:button )?is always disabled/iu,
    /Серверы\s*[-–—:]\s*только экран подготовки|управление парком устройств отсутствует|Добавить сервер всегда недоступн/iu,
    /Windows agents (?:were )?verified on native machines|агенты Windows проверены на реальных машинах/iu,
    /all 18 providers returned live responses|все 18 провайдеров дали реальные ответы/iu,
    /enrollment[^.]{0,80}(?:unavailable|not integrated)|no authenticated network delivery/iu,
    /(?:зачисление|регистрация)[^.]{0,80}недоступн/iu,
    /Team Fleet (?:is )?(?:on|enabled) by default|Team Fleet (?:включ[её]н|включается) по умолчанию/iu,
    /Team (?:cannot|can never) (?:accept|receive) live events|Team не поддерживает (?:при[её]м событий|Fleet)/iu,
    /(?:Lite|Team) (?:accepts|receives) live events by default|(?:Lite|Team) по умолчанию принимает события/iu,
    /Team Fleet supports (?:multiple hosts|multiple writers|automatic failover)|Team Fleet поддерживает (?:несколько хостов|несколько процессов записи|автоматическое переключение)/iu,
    /(?:Fleet|Add server)[^.]{0,45}automatically (?:installs|enrolls)|(?:Серверы|Добавить сервер)[^.]{0,45}автоматически (?:устанавливает|регистрирует)/iu,
    /(?:browser proof|endpoint-live\.mjs)[^.]{0,140}(?:launches|starts) (?:a |separate )?(?:host collector|collector|benign \/bin\/sleep)/iu,
    /(?:проверка|endpoint-live\.mjs) запускает (?:отдельные процессы коллектора|коллектор на Mac)/iu,
    /(?:verified|guaranteed) for 100[ ,]?000 users|(?:подтверждено|гарантировано) для 100 ?000 пользователей/iu,
  ]
  for (const pattern of unsupported) {
    const claim = pattern.exec(text)
    if (claim) issues.push(issue('DOC_UNSUPPORTED_CLAIM', label + ': ' + claim[0]))
  }
  return issues
}

async function validateRoot(root) {
  const issues = []
  try {
    const targets = makeTargets(await readBoundedFile(root, 'Makefile'))
    await readBoundedFile(root, 'tests/fleetlab/benign.yml')
    for (const path of [
      'README.md',
      'README.ru.md',
      'docs/portable.ru.md',
      'docs/KNOWN_LIMITATIONS.md',
    ]) {
      const markdown = await readBoundedFile(root, path)
      issues.push(...validatePublicSurface(markdown, path), ...validateDeployment(markdown, path))
      if (path.startsWith('README.')) {
        issues.push(...(path === 'README.md' ? validateEnglish(markdown) : validateRussian(markdown)))
        issues.push(...(await validateCommands(root, markdown, targets, path)))
      } else if (path === 'docs/portable.ru.md') {
        issues.push(...validatePortable(markdown))
      }
    }
  } catch (error) {
    issues.push(issue('DOC_REQUIRED_FILE', error.message))
  }
  return issues.sort((left, right) =>
    (left.code + left.detail).localeCompare(right.code + right.detail, 'en'),
  )
}

async function runNegativeSelfTest() {
  const root = REPOSITORY_ROOT
  const readme = await readBoundedFile(root, 'README.md')
  const russian = await readBoundedFile(root, 'README.ru.md')
  const portable = await readBoundedFile(root, 'docs/portable.ru.md')
  const targets = makeTargets(await readBoundedFile(root, 'Makefile'))
  function expect(issues, code, detail) {
    assert.ok(
      issues.some((issue) => issue.code === code),
      'negative self-test missed ' + code + ' for ' + detail,
    )
  }
  expect(
    validatePublicSurface('/' + 'Users/example/.work and MASTER_PROMPT.md', 'sample'),
    'DOC_INTERNAL_PATH',
    'private input',
  )
  expect(
    await validateCommands(root, '```sh\nmake missing\n```', new Set(), 'sample'),
    'DOC_MAKE_TARGET_MISSING',
    'missing command',
  )
  for (const replacement of [
    'git clone https://example.invalid/other.git',
    'git clone --recursive https://github.com/Imranqsl212/BlueTeam-SOC.git',
    quickstart[0] + '\ncd elsewhere',
  ]) {
    expect(
      await validateCommands(root, readme.replace(quickstart[0], replacement), targets, 'README.md'),
      'DOC_QUICKSTART',
      'altered setup',
    )
  }
  for (const [needle, replacement] of [
    ['serve -profile team -team-fleet', 'serve -profile team'],
    ['-fleet-listen 127.0.0.1:9443', '-fleet-listen 0.0.0.0:9443'],
    ['-port 8125', '-fleet-listen 127.0.0.1:9443 -port 8125'],
    ['-port 8125', '-port 8123'],
    ['-db ../bluesoc-lab/projection.db', '-db ../bluesoc-lab/other.db'],
  ]) {
    expect(
      await validateCommands(root, readme.replace(needle, replacement), targets, 'README.md'),
      'DOC_TEAM_EXAMPLES',
      needle,
    )
  }
  expect(
    validatePortable(portable.replace('agent check', 'agent enroll')),
    'DOC_PORTABLE_COMMANDS',
    'skipped check',
  )
  expect(
    validateDeployment(russian.replaceAll('-fleet-listen', ''), 'README.ru.md'),
    'DOC_DEPLOYMENT_MISSING',
    'missing Lite flag',
  )
  for (const [label, source] of [
    ['README.md', readme],
    ['README.ru.md', russian],
  ]) {
    for (const needle of [
      'DifferentParent.exe',
      'case.mp4',
      '/bluesoc serve -port 0',
      'make demo PORT=0',
    ]) {
      expect(
        validateDeployment(source.replaceAll(needle, 'unavailable'), label),
        'DOC_DEPLOYMENT_MISSING',
        label + ' without ' + needle,
      )
    }
  }
  const claims = [
    'Enrollment and connection verification unavailable.',
    'Fleet is only a preparation screen.',
    'No fleet management.',
    'The Add server button is always disabled.',
    'Серверы — только экран подготовки.',
    'Управление парком устройств отсутствует.',
    'Добавить сервер всегда недоступно.',
    'Windows agents were verified on native machines.',
    'Агенты Windows проверены на реальных машинах.',
    'All 18 providers returned live responses.',
    'Все 18 провайдеров дали реальные ответы.',
    'Сервер оставляет зачисление и проверку подключения недоступными.',
    'Team Fleet is enabled by default.',
    'Team Fleet включается по умолчанию.',
    'Team cannot receive live events.',
    'Team не поддерживает приём событий.',
    'Lite accepts live events by default.',
    'Team по умолчанию принимает события.',
    'Team Fleet supports multiple writers.',
    'Team Fleet поддерживает несколько хостов.',
    'Fleet → Add server automatically installs an agent.',
    'Раздел «Серверы» автоматически регистрирует устройство.',
    'The browser proof starts separate collector processes.',
    'Изолированная проверка запускает коллектор на Mac.',
    'Verified for 100,000 users.',
    'Гарантировано для 100 000 пользователей.',
  ]
  for (const claim of claims) {
    const source = /[а-я]/iu.test(claim) ? russian : readme
    expect(validatePublicSurface(source + '\n' + claim, 'sample'), 'DOC_UNSUPPORTED_CLAIM', claim)
  }
}

await runNegativeSelfTest()
const problems = await validateRoot(REPOSITORY_ROOT)
if (problems.length > 0) {
  for (const problem of problems) {
    process.stderr.write(`${problem.code}: ${problem.detail}\n`)
  }
  process.stderr.write(`Public documentation contract: FAIL (${problems.length} issue(s))\n`)
  process.exitCode = 1
} else {
  process.stdout.write(
    'Public documentation contract: PASS (both READMEs, portable.ru, known limitations, command and claim checks)\n',
  )
}
