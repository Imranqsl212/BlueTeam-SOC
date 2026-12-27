// Build two static, script-free field guides for the complete offline folder.
// All Markdown, styles and icon paths come from the reviewed local checkout.
import { execFileSync } from 'node:child_process'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { ShieldHalf } from 'lucide-react'
import { renderGuide } from './guide-content.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))

function escape(text) {
  return text
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
}

const pages = {
  en: {
    name: 'START-HERE.html',
    report: 'VERIFICATION.md',
    language: 'English',
    title: 'Blue SOC · Local operator guide',
    guide: 'Operator guide',
    nav: 'Guide contents',
    skip: 'Skip to contents',
    edition: 'Unsigned local build',
    video: 'Open MP4',
    videoName: 'Rule comparison, terminal tests and a live training stream. Russian captions.',
    transcript: 'Read the demo in English',
    scenes: [
      'The current rule matches e03, e04 and e06. The test requires e06. Change the parent process from SheetViewer to GridReader in the draft.',
      'The draft misses e06. Blue SOC blocks activation. Open e06 to see why the condition failed. The recorded parent is SheetViewer.exe.',
      'Restore the process name and run the test on the same eight records. The draft keeps e06 and excludes e03 and e04. The test passes.',
      'Run “sh try.sh test” in the terminal. Both the saved case and the HTTP example pass. The exit code is 0.',
      'New training events arrive in a separate workspace. Open one record, verify the checksum of the original and return to the live stream. Ingestion continues.',
    ],
    headline: 'Which events will your rule miss?',
    intro:
      'An edit to one condition can hide a required event. Compare both versions on eight training records and see why the draft misses e06.',
    desktop: 'Try on macOS or Linux',
    server: 'Install on a VPS',
    verify: 'Verify the folder before running commands',
    note: 'Compare the hash of SHA256SUMS with the value you received separately. Follow the first chapter to verify every file. Stop at the first error.',
    start: 'Start in one terminal',
    test: 'Test in a second terminal',
    stop: 'Stop this trial',
    menu: [
      'Local trial',
      'Rule changes',
      'Investigate a service',
      'Unpack the VPS kits',
      'Install one website',
      'VPS reference',
      'Rules in CI',
      'Blue Inbox',
    ],
    top: 'Back to contents',
    directory: 'Files in this folder',
    validation: 'Verification report',
    packages: 'Checksum list',
    source: 'Source archive',
    sbom: 'Source SBOM',
    attribution: 'Icon license',
    revision: 'Source revision',
  },
  ru: {
    name: 'START-HERE.ru.html',
    report: 'VERIFICATION.ru.md',
    language: 'Русский',
    title: 'Blue SOC · Руководство по локальной сборке',
    guide: 'Руководство',
    nav: 'Содержание',
    skip: 'К содержанию',
    edition: 'Локальная сборка без подписи',
    video: 'Открыть MP4',
    videoName: 'Проверка правила, тесты в терминале и поток учебных событий. Русские субтитры.',
    transcript: 'Прочитать демонстрацию по шагам',
    scenes: [
      'Действующее правило находит e03, e04 и e06. Тест требует сохранить e06. В черновике заменим имя родительского процесса SheetViewer на GridReader.',
      'Черновик пропустил e06. Blue SOC блокирует активацию. Откроем e06 и проверим условие. В записи указан родительский процесс SheetViewer.exe.',
      'Вернём имя процесса и повторим тест на тех же восьми записях. Черновик сохранил e06 и исключил e03 и e04. Тест пройден.',
      'Выполним «sh try.sh test» в терминале. Сохранённое дело и пример с HTTP прошли проверку. Код завершения 0.',
      'В отдельное рабочее пространство поступают учебные события. Откроем запись, проверим контрольную сумму оригинала и вернёмся к потоку. Приём событий продолжается.',
    ],
    headline: 'Какие события пропустит правило?',
    intro:
      'Правка одного условия может скрыть важное событие. Сравните две версии на восьми учебных записях и узнайте, почему черновик пропустил e06.',
    desktop: 'Запуск на macOS и Linux',
    server: 'Установка на VPS',
    verify: 'Сначала проверьте файлы',
    note: 'Сверьте хеш SHA256SUMS со значением, полученным отдельно. Затем проверьте все файлы по инструкции из первой главы. При первой ошибке остановитесь.',
    start: 'В первом терминале',
    test: 'Во втором терминале',
    stop: 'Остановить пробный запуск',
    menu: [
      'Пробный запуск',
      'Правка правила',
      'Разбор инцидента',
      'Распаковка для VPS',
      'Установка одного сайта',
      'Справочник по VPS',
      'Проверка правил в CI',
      'Blue Inbox',
    ],
    top: 'К содержанию',
    directory: 'Файлы в этой папке',
    validation: 'Отчёт о проверке',
    packages: 'Контрольные суммы',
    source: 'Архив исходников',
    sbom: 'Состав исходников',
    attribution: 'Лицензия на значок',
    revision: 'Ревизия исходников',
  },
}

export async function buildGuide(locale, revision) {
  if (!['en', 'ru'].includes(locale) || !/^[0-9a-f]{40}$/u.test(revision))
    throw Error('Expected en or ru and the full source revision.')
  const text = pages[locale]
  const other = locale === 'en' ? 'ru' : 'en'
  const [chapters, style, license] = await Promise.all([
    renderGuide(locale),
    readFile(new URL('./offline-guide.css', import.meta.url), 'utf8'),
    readFile(join(root, 'third_party/lucide-react.LICENSE'), 'utf8'),
  ])
  if (chapters.length !== text.menu.length) throw Error('Review the chapter index.')
  const icon = renderToStaticMarkup(
    createElement(ShieldHalf, { size: 30, strokeWidth: 2.25, 'aria-hidden': true }),
  )
  const chapterNumber = (i) => String(i + 1).padStart(2, '0')
  const menu = chapters
    .map(
      ({ id }, i) =>
        `<a href="#${id}"><span aria-hidden="true">${chapterNumber(i)}</span>${text.menu[i]}</a>`,
    )
    .join('\n')
  const contents = chapters
    .map(
      ({ id, title, html }, i) => `
    <article id="${id}" tabindex="-1" aria-labelledby="${id}-title">
      <h2 id="${id}-title"><span aria-hidden="true">${chapterNumber(i)}</span>${escape(title)}</h2>
      ${html}
      <a class="back" href="#contents">${text.top} <span aria-hidden="true">↑</span></a>
    </article>`,
    )
    .join('\n')
  const commands = ['start', 'test', 'stop']
    .map((key) => `<div><dt>${text[key]}</dt><dd><code>sh try.sh ${key}</code></dd></div>`)
    .join('\n')
  return `<!doctype html>
<html lang="${locale}">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; media-src 'self' file:; base-uri 'none'; form-action 'none'">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="description" content="${escape(text.intro)}">
<meta name="theme-color" content="#0c1b28">
<title>${text.title}</title>
<style>${style}</style>
</head>
<body>
<a class="skip" href="#contents">${text.skip}</a>
<header id="top" tabindex="-1">
  <div class="wrap">
    <div class="bar">
      <div class="brand">${icon}Blue SOC <span>${text.guide}</span></div>
      <div class="tools">
        <a href="${text.report}">${text.validation}</a>
        <a href="demo.mp4">${text.video}</a>
        <a href="${pages[other].name}" lang="${other}" hreflang="${other}">${pages[other].language}</a>
      </div>
    </div>
    <div class="intro">
      <div>
        <p class="edition">${text.edition} <code>${revision.slice(0, 8)}</code></p>
        <h1>${text.headline}</h1>
        <p class="lead">${text.intro}</p>
        <div class="actions">
          <a href="#local-trial">${text.desktop}</a>
          <a href="#one-site-folder">${text.server} <span aria-hidden="true">↓</span></a>
        </div>
      </div>
      <div class="demo">
        <video width="1920" height="1080" aria-label="${text.videoName}" aria-details="movie-text" controls playsinline preload="metadata" src="demo.mp4">
          <a href="demo.mp4">${text.video}</a>
        </video>
        <details id="movie-text">
          <summary>${text.transcript}</summary>
          <ol>${text.scenes.map((scene) => `<li>${escape(scene)}</li>`).join('\n')}</ol>
        </details>
      </div>
    </div>
  </div>
</header>
<main>
  <div class="quick">
    <div class="wrap">
      <div><h2>${text.verify}</h2><p>${text.note}</p></div>
      <dl>${commands}</dl>
    </div>
  </div>
  <div class="wrap reference">
    <nav id="contents" tabindex="-1" aria-label="${text.nav}">
      <h2>${text.nav}</h2>
      ${menu}
    </nav>
    <div>${contents}</div>
  </div>
</main>
<footer>
  <div class="wrap">
    <h2>${text.directory}</h2>
    <div class="links">
      <a href="${text.report}">${text.validation}</a>
      <a href="SHA256SUMS">${text.packages}</a>
      <a href="release/blue-soc-source.tar.gz">${text.source}</a>
      <a href="sbom.spdx.json">${text.sbom}</a>
      <a href="LICENSE">LICENSE</a>
      <a href="NOTICE">NOTICE</a>
    </div>
    <p>${text.revision} <a href="SOURCE_REVISION"><code>${revision}</code></a></p>
    <details><summary>${text.attribution} · Lucide</summary><pre>${escape(license)}</pre></details>
  </div>
</footer>
</body>
</html>
`
}

async function main() {
  if (process.argv.length !== 3) throw Error('Usage: node ops/rules-kit/offline-guide.mjs NEW_DIRECTORY')
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
  const head = () => git('rev-parse', '--verify', 'HEAD^{commit}')
  const clean = () => !git('status', '--porcelain', '--untracked-files=all')
  if (git('rev-parse', '--show-prefix') || !clean()) throw Error('Use a clean source checkout.')
  const revision = head()
  const files = await Promise.all(
    Object.entries(pages).map(async ([locale, { name }]) => [name, await buildGuide(locale, revision)]),
  )
  if (head() !== revision || !clean()) throw Error('Source changed while generating the guide.')
  const path = resolve(process.argv[2])
  await mkdir(path, { mode: 0o700 })
  for (const [name, html] of files) await writeFile(join(path, name), html, { flag: 'wx', mode: 0o600 })
  console.log('Built English and Russian guides for ' + revision)
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().catch((error) => {
    console.error(
      error?.code ? 'Unable to build guides. Use a new directory in a clean checkout.' : error.message,
    )
    process.exitCode = 1
  })
}
