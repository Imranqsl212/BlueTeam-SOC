// Rehearse the actual Lite case in a fresh database and browser profile.
// See docs/gallery.md for the optional media toolchain. Never writes over reviewed media.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { existsSync } from 'node:fs'
import { mkdtemp, mkdir, writeFile, rm, stat } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'
import { chromium } from 'playwright-core'

process.umask(0o077)
const binary = path.resolve('bin/bluesoc')
const executablePath = [
  process.env.BROWSER_PATH,
  '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium',
  '/usr/bin/google-chrome',
  chromium.executablePath(),
].find((p) => p && existsSync(p))
assert(existsSync(binary), 'Run make build first')
assert(executablePath, 'Set BROWSER_PATH to a Chromium executable')
const base = path.resolve(process.argv[2] ?? '.work/shots')
await mkdir(base, { recursive: true })
const out = await mkdtemp(path.join(base, 'walkthrough-'))
const tmp = await mkdtemp(path.join(tmpdir(), 'bluesoc-film-'))
const view = { width: 1240, height: 924 }
const density = 2
const failures = []
let server, browser, page
async function start() {
  const child = spawn(binary, ['serve', '-port', '0', '-db', path.join(tmp, 'case.db')], {
    cwd: tmp,
    env: { HOME: tmp, PATH: process.env.PATH },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  server = child
  let log = ''
  for (const stream of [child.stdout, child.stderr]) stream.on('data', (d) => (log += d))
  for (let i = 0; i < 200; i++) {
    if (child.exitCode !== null) throw Error('Sample server failed to start')
    const origin = log.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0]
    if (origin) return origin
    await wait(50)
  }
  throw Error('Timed out starting offline sample')
}
async function stop() {
  if (!server || server.exitCode !== null || server.signalCode !== null) return
  const done = once(server, 'close')
  const timer = setTimeout(() => server.kill('SIGKILL'), 5000)
  try {
    server.kill('SIGTERM')
    await done
  } finally {
    clearTimeout(timer)
  }
}
async function open(origin) {
  const ctx = await browser.newContext({
    viewport: view,
    timezoneId: 'UTC',
    deviceScaleFactor: density,
    locale: 'en',
    reducedMotion: 'reduce',
    serviceWorkers: 'block',
  })
  await ctx.route('**/*', (r) => {
    if (new URL(r.request().url()).origin === origin) return r.continue()
    failures.push('Unexpected non-local request')
    return r.abort()
  })
  page = await ctx.newPage()
  page.setDefaultTimeout(7500)
  page.on('pageerror', (e) => failures.push(e.message))
  await page.goto(origin)
  await page.getByTestId('event-e08').waitFor()
}
const button = (name) => page.getByRole('button', { name, exact: true })
const click = async (name) => button(name).click()
const see = (name) => page.getByText(name, { exact: true }).first().waitFor()
const stills = {}
const coords = {}
async function snap(name, controls = {}) {
  await page.mouse.move(0, 0)
  await page.evaluate(() => document.fonts.ready)
  stills[name] = await page.screenshot({ animations: 'disabled', caret: 'hide' })
  coords[name] = {}
  for (const [key, locator] of Object.entries(controls)) {
    const box = await locator.boundingBox()
    assert(box, 'Missing ' + key)
    coords[name][key] = box
  }
}

async function shoot() {
  await page.getByTestId('event-e06').click()
  await snap('selected', { raw: button('Raw') })
  await click('Raw')
  const raw = page.getByTestId('raw-evidence')
  await raw.waitFor()
  const row = JSON.parse(await raw.textContent())
  assert.equal(row.id, 'e06')
  assert(row.ParentImage.endsWith('\\SheetViewer.exe'))
  await snap('raw', {
    raw,
    drawer: page.locator('.inv-evidence'),
    compare: button('Compare rules'),
    event: page.getByTestId('event-e06'),
  })
  await click('Compare rules')
  await see('3 original alerts unchanged')
  const matches = await page
    .locator('.rules-group')
    .evaluateAll((groups) =>
      groups.map((g) => [...g.querySelectorAll('button')].map((b) => b.textContent)),
    )
  assert.deepEqual(matches, [['e03', 'e04'], ['e06'], []])
  const controls = {
    output: page.locator('.rules-output'),
    changes: page.locator('.rules-changes'),
    parent: page.locator('.rules-delta'),
    condition: page.locator('.rules-trace').last(),
    save: button('Save regression'),
  }
  const states = () => controls.condition.locator('.rules-predicate > span').allTextContents()
  await click('e03')
  assert.deepEqual(await states(), ['pass', 'fail'])
  await snap('trace', controls)
  await click('e06')
  assert.deepEqual(await states(), ['pass', 'pass'])
  await snap('comparison', controls)

  await click('Save regression')
  const review = page.getByRole('dialog', { name: 'Review expectations' })
  await review.waitFor()
  assert.equal(await review.getByRole('checkbox', { checked: true }).count(), 3)
  await snap('review', { review, confirm: button('Confirm & save') })
  await click('Confirm & save')
  await button('Download bundle').waitFor()
  await page.keyboard.press('Escape')
  await snap('closed', { tests: button('Tests') })
  await click('Tests')
  const test = page.locator('.saved-test')
  await test.waitFor()
  assert.match(await test.innerText(), /Required · e06\s+Excluded · e03, e04/)
  await snap('saved', { test, run: button('Run test') })
  await click('Run test')
  await see('Passed · e06')
  const edit = page.getByText('Try a revision', { exact: true })
  await snap('initial', { edit })
  await edit.click()
  const draft = page.getByLabel('Draft rule')
  const saved = await draft.inputValue()
  assert(saved.includes('SheetViewer.exe'))
  await draft.focus()
  await draft.evaluate((element) => {
    const start = element.value.indexOf('SheetViewer.exe')
    element.setSelectionRange(start, start + 'SheetViewer.exe'.length)
  })
  await snap('select', { draft })
  await page.keyboard.insertText('DifferentParent.exe')
  assert.equal(await draft.inputValue(), saved.replace('SheetViewer.exe', 'DifferentParent.exe'))
  await snap('draft', { draft, run: button('Test draft') })
  await click('Test draft')
  await see('Missed · e06')
  const result = page.locator('.test-result')
  await snap('missed', { result, draft, restore: button('Restore saved rule') })
  await click('Restore saved rule')
  assert.equal(await draft.inputValue(), saved)
  await snap('restored', { draft, run: button('Run test') })
  await click('Run test')
  await see('Passed · e06')
  await snap('passed', { result, draft })
  assert.deepEqual(failures, [])
}

// All rectangles are crops of the recorded browser, in CSS pixels.
// Keep result text and the editorial caption in separate areas.
const captions = [
  [0, 'Three matches. One should stay.', 'Три совпадения. Остаться должно одно.'],
  [3, 'What started this process?', 'Что запустило этот процесс?'],
  [8, 'Check the parent process.', 'Проверьте родительский процесс.'],
  [14, 'Save the case as a test.', 'Сохраните дело как тест.'],
  [19, 'Catch the broken edit.', 'Тест находит ошибку в правиле.'],
  [25, 'Run it locally with Blue SOC.', 'Запустите тест локально в Blue SOC.'],
]
const duration = 31
const fps = 24
function subtitles(column) {
  const stamp = (t) => '00:00:' + String(t).padStart(2, '0') + ',000'
  return captions
    .map(([start, ...words], i) =>
      [i + 1, stamp(start) + ' --> ' + stamp(captions[i + 1]?.[0] ?? duration), words[column], ''].join(
        '\n',
      ),
    )
    .join('\n')
}

function crops() {
  const { output, parent } = coords.comparison
  const { drawer, raw, event } = coords.raw
  const review = coords.review.review
  const edit = ({ draft }) => [148, bottom(draft) - 131, 500, 202]
  const bottom = (box) => Math.ceil(box.y + box.height)
  const right = (top, end) => [output.x, top, output.width, end - top]
  const test = (end) => [140, 80, 960, end - 80]
  return {
    comparison: right(output.y, bottom(parent) + 10),
    raw: [event.x, drawer.y, view.width - event.x, bottom(event) - drawer.y],
    trace: right(371, bottom(coords.trace.condition) + 18),
    saved: test(bottom(coords.saved.test) + 10),
    missed: test(bottom(coords.missed.restore) + 24),
    passed: test(bottom(coords.passed.draft) + 68),
    source: [Math.ceil(raw.x), 218, view.width - Math.ceil(raw.x), bottom(raw) - 218],
    confirmed: right(371, bottom(coords.trace.condition) + 18),
    save: right(62, bottom(coords.comparison.changes) + 10),
    review: [
      Math.ceil(review.x),
      Math.ceil(review.y),
      Math.floor(review.width),
      Math.floor(review.height) - 1,
    ],
    hub: [0, 0, view.width, 121],
    initial: test(bottom(coords.initial.edit) + 20),
    select: edit(coords.select),
    draft: edit(coords.draft),
    restore: edit(coords.missed),
    original: edit(coords.restored),
    failure: [140, 252, 420, bottom(coords.missed.result) - 241],
    restored: test(362),
    success: [140, 252, 420, bottom(coords.passed.result) - 241],
  }
}

// A locator supplies the destination for the playback pointer. The capture
// itself is unmodified, including all timestamps, IDs, rules and test results.
function shots() {
  const c = crops()
  const cx = ({ x, width }) => x + width * 0.7
  const cy = ({ y, height }) => y + height * 0.75
  const aim = (b) => [cx(b), cy(b)]
  return [
    [0, 'comparison', c.comparison, [1045, 316], [782, 294]],
    [3, 'selected', c.raw, [840, 327], aim(coords.selected.raw)],
    [4, 'raw', c.raw, aim(coords.selected.raw), [1040, 406]],
    [5, 'raw', c.source, [1115, 378], [1049, 445]],
    [7, 'raw', c.raw, [1035, 405], aim(coords.raw.compare)],
    [8, 'trace', c.trace, [1080, 608], [910, 716]],
    [11, 'comparison', c.confirmed, [910, 716], [969, 716]],
    [14, 'comparison', c.save, [1005, 171], aim(coords.comparison.save)],
    [14.75, 'review', c.review, [600, 518], aim(coords.review.confirm)],
    [16.75, 'closed', c.hub, [615, 100], aim(coords.closed.tests)],
    [17.4, 'saved', c.saved, [713, 290], aim(coords.saved.run)],
    [18.3, 'initial', c.initial, [431, 386], [252, cy(coords.initial.edit)]],
    [19, 'select', c.select, [543, c.select[1] + 93], [478, c.select[1] + 90]],
    [20.5, 'draft', c.draft, [478, c.draft[1] + 90], aim(coords.draft.run)],
    [22.3, 'missed', c.failure, [435, 346], [268, 376]],
    [25, 'missed', c.restore, [499, 774], aim(coords.missed.restore)],
    [26.2, 'restored', c.original, [367, 738], [561, 646]],
    [27.2, 'restored', c.restored, [681, 272], aim(coords.restored.run)],
    [28.2, 'passed', c.success, [435, 328], [308, 351]],
  ]
}

async function compose(studio) {
  const png = (data) => Buffer.from(data.split(',')[1], 'base64')
  await studio.evaluate(
    ({ density, captions }) => {
      const images = {}
      window.load = async (name, data) => {
        const img = new Image()
        img.src = data
        await img.decode()
        images[name] = img
      }
      const image = (name, [x, y, w, h]) => {
        const source = images[name]
        if (
          x < 0 ||
          y < 0 ||
          w <= 0 ||
          h <= 0 ||
          (x + w) * density > source.width ||
          (y + h) * density > source.height
        ) {
          throw new Error('Invalid browser crop for ' + name)
        }
        const canvas = document.createElement('canvas')
        canvas.width = w * density
        canvas.height = h * density
        canvas.getContext('2d').drawImage(source, -x * density, -y * density)
        return canvas
      }
      window.crop = ([name, rect]) => image(name, rect).toDataURL()
      window.frame = ([name, rect, chapter]) => {
        const picture = image(name, rect)
        const canvas = document.createElement('canvas')
        canvas.width = 1920
        canvas.height = 1080
        const ctx = canvas.getContext('2d')
        const mint = '#54e5ce'
        const bg = ctx.createLinearGradient(0, 0, 1920, 1080)
        bg.addColorStop(0, '#14243a')
        bg.addColorStop(1, '#09131f')
        ctx.fillStyle = bg
        ctx.fillRect(0, 0, 1920, 1080)
        ctx.fillStyle = mint
        ctx.font = 'bold 41px system-ui'
        ctx.fillText('Blue SOC', 90, 104)
        ctx.textAlign = 'center'
        ctx.fillStyle = '#f3f8ff'
        ctx.font = '600 53px system-ui'
        ctx.fillText(captions[chapter][1], 960, 109)
        ctx.font = '500 29px monospace'
        ctx.textAlign = 'right'
        ctx.fillStyle = '#b7c6da'
        ctx.fillText('LOCAL DEMO', 1830, 100)
        const s = Math.min(1740 / picture.width, 840 / picture.height)
        const w = Math.round(picture.width * s),
          h = Math.round(picture.height * s)
        const x = Math.round((1920 - w) / 2),
          y = Math.round(586 - h / 2)
        ctx.imageSmoothingQuality = 'high'
        ctx.save()
        ctx.beginPath()
        ctx.roundRect(x, y, w, h, 26)
        ctx.clip()
        ctx.drawImage(picture, x, y, w, h)
        ctx.restore()
        ctx.strokeStyle = '#38516a'
        ctx.lineWidth = 2
        ctx.stroke()
        return { data: canvas.toDataURL(), x, y, w, h }
      }
      window.pointer = () => {
        const canvas = document.createElement('canvas')
        canvas.width = 78
        canvas.height = 78
        const ctx = canvas.getContext('2d')
        ctx.translate(8, 8)
        const arrow = new Path2D('M0 0 L10 51 L20 37 L32 56 L41 51 L29 32 L46 31 Z')
        ctx.lineJoin = 'round'
        ctx.lineWidth = 5
        ctx.strokeStyle = '#071323'
        ctx.stroke(arrow)
        ctx.fillStyle = '#ffffff'
        ctx.fill(arrow)
        return canvas.toDataURL()
      }
    },
    { density, captions },
  )
  for (const [name, data] of Object.entries(stills)) {
    await studio.evaluate(
      ([name, src]) => window.load(name, src),
      [name, 'data:image/png;base64,' + data.toString('base64')],
    )
  }
  const clips = crops()
  for (const key of ['comparison', 'raw', 'trace', 'saved', 'missed', 'passed']) {
    const data = await studio.evaluate((args) => window.crop(args), [key, clips[key]])
    await writeFile(path.join(out, key + '.png'), png(data))
  }
  await writeFile(path.join(tmp, 'pointer.png'), png(await studio.evaluate(() => window.pointer())))
  const list = shots()
  const cuts = []
  for (const [i, [start, name, rect, from, to]] of list.entries()) {
    const chapter = captions.findLastIndex(([t]) => t <= start)
    const frame = await studio.evaluate((args) => window.frame(args), [name, rect, chapter])
    const move = ([x, y]) => [
      Math.round(frame.x + (frame.w * (x - rect[0])) / rect[2] - 8),
      Math.round(frame.y + (frame.h * (y - rect[1])) / rect[3] - 8),
    ]
    const stop = list[i + 1]?.[0] ?? duration
    const file = i + '.png'
    await writeFile(path.join(tmp, file), png(frame.data))
    if (!i) await writeFile(path.join(out, 'poster.png'), png(frame.data))
    cuts.push({
      start: Math.round(start * fps),
      end: Math.round(stop * fps),
      file,
      from: move(from),
      to: move(to),
    })
  }
  return cuts
}

async function encode(cuts, output) {
  // Repeat the unmodified views between clicks, letting FFmpeg ease a
  // pointer over them. Preserve the exact frame count across cuts.
  const list = ['ffconcat version 1.0']
  const pathFor = (axis) =>
    cuts
      .map(({ start, end, from, to }) => {
        const n = end - start
        const offset = start + Math.floor(n * 0.22)
        const span = Math.min(fps * 1.3, n * 0.65)
        const ease = `(1-cos(PI*clip((t*${fps}-${offset})/${span},0,1)))/2`
        return `between(round(t*${fps}),${start},${end - 1})*(${from[axis]}+(${to[axis] - from[axis]})*${ease})`
      })
      .join('+')
  for (const { file, start, end } of cuts) {
    list.push('file ' + file, 'option framerate ' + fps, 'duration ' + (end - start) / fps)
  }
  list.push('file ' + cuts.at(-1).file, 'option framerate ' + fps, '')
  const filter =
    '[0:v]fps=' +
    fps +
    ",format=yuv444p[bg];[bg][1:v]overlay=format=yuv444:x='" +
    pathFor(0) +
    "':y='" +
    pathFor(1) +
    "',format=yuv420p"
  await writeFile(path.join(tmp, 'film.txt'), list.join('\n'))
  execFileSync(
    'ffmpeg',
    [
      '-v',
      'error',
      '-f',
      'concat',
      '-safe',
      '0',
      '-protocol_whitelist',
      'file',
      '-i',
      'film.txt',
      '-i',
      'pointer.png',
      '-filter_complex',
      filter,
      '-frames:v',
      String(cuts.at(-1).end),
      '-an',
      '-map_metadata',
      '-1',
      '-c:v',
      'libx264',
      '-threads',
      '2',
      '-crf',
      '18',
      '-pix_fmt',
      'yuv420p',
      '-movflags',
      '+faststart',
      '-n',
      path.join(out, output),
    ],
    { cwd: tmp, timeout: 120000 },
  )
}

try {
  const origin = await start()
  browser = await chromium.launch({ executablePath, args: ['--disable-background-networking'] })
  await open(origin)
  await shoot()
  await page.context().close()
  await stop()
  const studio = await browser.newPage()
  const cuts = await compose(studio)
  await browser.close()
  await writeFile(path.join(out, 'case.en.srt'), subtitles(0))
  await writeFile(path.join(out, 'case.ru.srt'), subtitles(1))
  await encode(cuts, 'case.mp4')
  assert(
    (await stat(path.join(out, 'case.mp4'))).size < 2 * 1024 * 1024,
    'Capture over project size limit',
  )
  await encode(
    [0, 13, 14, 18].map((i, k) => ({ ...cuts[i], start: k * 2 * fps, end: (k + 1) * 2 * fps })),
    'teaser.mp4',
  )
  execFileSync(
    'ffmpeg',
    [
      '-v',
      'error',
      '-i',
      'teaser.mp4',
      '-vf',
      'fps=12,scale=768:-1:flags=lanczos,split[a][b];[a]palettegen[p];[b][p]paletteuse=dither=bayer',
      '-loop',
      '0',
      '-n',
      'teaser.gif',
    ],
    { cwd: out, timeout: 60000 },
  )
  console.log(
    'PASS 3 → 1, saved, missed e06 and restored. Review the media in',
    path.relative(process.cwd(), out),
  )
} finally {
  await browser?.close()
  await stop()
  await rm(tmp, { recursive: true, force: true })
}
