// Capture the application viewport only. No screen, desktop, authentication
// forms, network traces, browser chrome, audio devices or persistent profile.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { environment } from '../../ops/protection/processes.mjs'
import { withBrowser } from './browser.mjs'

// A failed page action closes its context. An outstanding screenshot can
// then fail too. Always finish both resources and keep the first error.
export async function withRecording(run, film, lab, result) {
  let failed = false
  let first
  const attempt = async (stage, operation) => {
    try {
      await operation()
    } catch (error) {
      if (!failed) first = error
      failed = true
      if (stage) (result.cleanupFailures ??= []).push(stage)
    }
  }
  await attempt('', run)
  await attempt('stop-recording', () => film.stop())
  await attempt('close-lab', async () => {
    await lab.close()
    result.cleaned = true
  })
  if (failed) throw first
}

export const viewport = { width: 1664, height: 848 }
const band = 88
const frameMs = 40
const finish = 120000
const maxBytes = 256 * 1024 ** 2

// Quantize absolute timestamps. Rounding each frame duration separately
// accumulates drift between the captions and the actual clicks.
export function playlist(samples, length) {
  const lines = ['ffconcat version 1.0']
  assert.equal(samples[0]?.at, 0)
  assert.ok(length > 0 && length <= finish)
  for (const [i, row] of samples.entries()) {
    assert.match(row.name, /^[a-z0-9-]+\.(jpg|png)$/)
    const next = samples[i + 1]?.at ?? length
    assert.ok(row.at >= 0 && next > row.at && next <= length)
    const frames = Math.round(next / frameMs) - Math.round(row.at / frameMs)
    if (!frames) continue
    lines.push('file ' + row.name, 'duration ' + ((frames * frameMs) / 1000).toFixed(3))
  }
  lines.push('file ' + samples.at(-1).name)
  return lines.join('\n') + '\n'
}

export function digest(path) {
  return createHash('sha256').update(readFileSync(path)).digest('hex')
}

export class Recorder {
  samples = []
  captions = []
  length = 0
  bytes = 0
  active = null
  constructor(work) {
    this.work = work
  }
  async start(page) {
    assert.ok(!this.active)
    assert.equal(await page.locator('input[type=password]').count(), 0)
    assert.ok(await page.locator('.svc').isVisible())
    assert.deepEqual(page.viewportSize(), viewport)
    const handle = { begin: performance.now(), running: true }
    this.active = handle
    // Resolve errors on stop so no abandoned promise survives a failed test.
    handle.sampling = this.sample(page, handle).catch((error) => {
      handle.error = error
    })
  }
  elapsed() {
    if (!this.active) return this.length
    if (this.active.error) throw this.active.error
    return this.length + performance.now() - this.active.begin
  }
  async sample(page, h) {
    let first = true
    while (h.running) {
      const start = performance.now()
      const at = first ? this.length : this.length + start - h.begin
      first = false
      if (at > finish || this.samples.length > 1600) throw new Error('Recording time budget')
      const name = 'frame-' + this.samples.length + '.jpg'
      const frame = await page.screenshot({ type: 'jpeg', quality: 94, timeout: 4000 })
      this.bytes += frame.length
      if (this.bytes > maxBytes) throw new Error('Recording storage budget')
      writeFileSync(join(this.work, name), frame, { flag: 'wx' })
      this.samples.push({ at, name })
      await delay(Math.max(1, 90 - (performance.now() - start)))
    }
  }
  title(id) {
    this.captions.push({ at: this.captions.length ? this.elapsed() : 0, id })
  }
  async stop() {
    const h = this.active
    if (!h) return
    h.running = false
    await h.sampling
    this.active = null
    this.length += performance.now() - h.begin
    if (h.error) throw h.error
  }
}

function tool(bin, args, cwd) {
  const run = spawnSync(bin, args, {
    cwd,
    stdio: ['ignore', 'pipe', 'ignore'],
    env: environment(),
    encoding: 'utf8',
    maxBuffer: 128 * 1024,
    timeout: 180000,
  })
  if (run.status !== 0) throw new Error('Local encoder check failed')
  return run.stdout
}
export function checkEncoder() {
  assert.match(tool('ffmpeg', ['-hide_banner', '-encoders']), /\blibx264\b/)
  assert.match(tool('ffprobe', ['-version']), /ffprobe version/)
}

// The caption is a separate strip below the viewport. It cannot obscure
// controls. Render local text only, after the two services are stopped.
async function labels(film, descriptions) {
  const shots = []
  await withBrowser(async (browser) => {
    const page = await browser.newPage({ viewport: { width: viewport.width, height: band } })
    await page.route('**/*', (route) => route.abort())
    await page.setContent(`<!doctype html><html><meta charset="UTF-8"><style>
      body{margin:0;box-sizing:border-box;height:88px;background:#080f19;color:#f2f8ff;
        font-family:-apple-system,BlinkMacSystemFont,Arial,sans-serif;display:flex;
        align-items:center;gap:24px;padding:0 38px;border-top:1px solid #2f4156}
      b{font-size:22px;letter-spacing:-.5px} b span{color:#58ddc6}
      em{min-width:40px;border-left:1px solid #445468;padding-left:26px;
        font:600 22px ui-monospace,monospace;color:#58ddc6}
      p{margin:0 auto 0 0;font-size:24px;font-weight:500;white-space:nowrap}
      aside{text-align:right;font-weight:600;font-size:17px;min-width:185px}
      small{display:block;margin-top:4px;color:#9baec4;font-size:15px;font-weight:400}
      div{position:absolute;bottom:0;left:0;height:3px;background:#54d9c2}
    </style><body><b>Blue <span>SOC</span></b><em></em><p></p>
    <aside><span></span><small></small></aside><div></div></body></html>`)
    for (const [i, { at, id }] of film.captions.entries()) {
      const info = descriptions[id]
      const name = 'title-' + i + '.png'
      const fits = await page.evaluate(
        ({ info, i, count }) => {
          document.querySelector('em').textContent = String(i + 1).padStart(2, '0')
          document.querySelector('p').textContent = info.title
          document.querySelector('aside span').textContent = info.role
          document.querySelector('small').textContent = info.note
          document.querySelector('div').style.width = (100 * (i + 1)) / count + '%'
          return document.body.scrollWidth <= innerWidth && document.body.scrollHeight <= innerHeight
        },
        { info, i, count: film.captions.length },
      )
      assert.ok(fits, 'Caption cannot fit at original size')
      await page.screenshot({ path: join(film.work, name) })
      shots.push({ at, name })
    }
    await page.close()
  })
  return shots
}

export async function encode(film, descriptions, out) {
  const wd = film.work
  const titles = await labels(film, descriptions)
  writeFileSync(join(wd, 'capture.txt'), playlist(film.samples, film.length), { flag: 'wx' })
  writeFileSync(join(wd, 'labels.txt'), playlist(titles, film.length), { flag: 'wx' })
  const path = join(out, 'blue-soc.mp4')
  tool(
    'ffmpeg',
    [
      '-nostdin',
      '-n',
      '-v',
      'error',
      '-filter_complex_threads',
      '1',
      '-f',
      'concat',
      '-safe',
      '1',
      '-threads',
      '1',
      '-i',
      'capture.txt',
      '-f',
      'concat',
      '-safe',
      '1',
      '-threads',
      '1',
      '-i',
      'labels.txt',
      '-filter_complex',
      '[0:v]fps=25,scale=iw:ih:in_range=full:out_range=limited,format=yuv420p[app];[1:v]fps=25,format=yuv420p[bar];[app][bar]vstack=shortest=1[demo]',
      '-map',
      '[demo]',
      '-an',
      '-map_metadata',
      '-1',
      '-c:v',
      'libx264',
      '-crf',
      '16',
      '-preset',
      'veryfast',
      '-threads',
      '2',
      '-pix_fmt',
      'yuv420p',
      '-movflags',
      '+faststart',
      path,
    ],
    wd,
  )
  const { streams } = JSON.parse(
    tool(
      'ffprobe',
      [
        '-v',
        'error',
        '-show_entries',
        'stream=codec_name,width,height,duration,nb_frames',
        '-of',
        'json',
        path,
      ],
      wd,
    ),
  )
  assert.equal(streams.length, 1)
  const meta = streams[0]
  assert.equal(meta.codec_name, 'h264')
  assert.equal(meta.width, viewport.width)
  assert.equal(meta.height, viewport.height + band)
  assert.ok(Math.abs(Number(meta.duration) * 1000 - film.length) <= 120)
  assert.ok(Number(meta.nb_frames) > 0)
  return {
    ...meta,
    sha256: digest(path),
    sampled_frames: film.samples.length,
    captured_ms: Math.round(film.length),
  }
}
