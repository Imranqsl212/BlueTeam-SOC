// One private Team lab, same browser steps and independent checks as
// acceptance. No retakes within a run and no pre-rendered application data.
import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, statfsSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { Lab } from '../../ops/protection/runtime.mjs'
import { api, shop } from './client.mjs'
import { browse, register } from './browser.mjs'
import { exerciseIncident } from './incident.mjs'
import { manualJourney } from './journey.mjs'
import { revision } from './revision.mjs'
import { Recorder, digest, viewport, checkEncoder, encode, withRecording } from './film.mjs'
import { checkTour } from './tour-check.mjs'
import { titles, stops, subtitles, gallery } from './tour.mjs'

process.umask(0o077)
if (process.argv.length !== 2) throw new Error('Use make protection-film')
const captions = titles(process.env.TOUR_LANG || 'en')
checkEncoder()
const root = resolve(process.env.TOUR_DIR || '.work')
mkdirSync(root, { recursive: true, mode: 0o700 })
const free = statfsSync(root)
assert.ok(free.bavail * free.bsize >= 1024 ** 3, 'Keep 1 GiB free before recording')
const out = mkdtempSync(join(root, 'blue-soc-tour-'))
const film = new Recorder(mkdtempSync(join(out, 'frames-')))
const measured = {}
const record = (id, result) => {
  measured[id] = result
}
const result = {
  profile: 'private-service-demo-v1',
  started: new Date().toISOString(),
  system: [process.platform, process.arch],
  source: { start: revision() },
  status: 'FAIL',
  synthetic: true,
  caption_language: process.env.TOUR_LANG || 'en',
  measured,
  screenshots: [],
  cleaned: false,
}
let phase = 'setup'
const mark = (stage) => {
  phase = stage
  process.stderr.write(stage + '\n')
}
const holds = {
  connect: 2200,
  consent: 3000,
  request: 2000,
  overview: 3600,
  trace: 1800,
  paired: 3000,
  infrastructure: 2400,
  received: 2300,
  receipt: 3100,
  case: 4000,
  assignment: 2500,
  observation: 3000,
  proposal: 2400,
  pending: 2300,
  approval: 1000,
  review: 2400,
  active: 4500,
  effect: 4200,
  rollback: 2300,
  restored: 5000,
}

async function center(locator) {
  await locator.evaluate((row) => row.scrollIntoView({ behavior: 'smooth', block: 'center' }))
  await delay(660)
}

async function capture(id, { page, button, service }) {
  mark(id)
  assert.equal(Object.keys(captions)[film.captions.length], id)
  if (!film.active) await film.start(page)
  film.title(id)
  switch (id) {
    case 'consent':
      await center(service.getByLabel(/API · application · app · app/))
      break
    case 'trace':
      await center(button('Follow request'))
      break
    case 'paired':
      await center(service.locator('.svc-records'))
      break
    case 'received': {
      const item = service.locator('[data-delivery-id]')
      await item.getByText(/No human acknowledgement/).waitFor()
      await center(item)
      break
    }
    case 'assignment':
      await center(page.getByRole('form', { name: 'Edit case' }))
      break
    case 'receipt': {
      const item = service.locator('[data-delivery-id]')
      await item.getByText(/Acknowledged by analyst/).waitFor()
      await center(item)
      break
    }
    case 'case':
      await button('Review protection', page.getByRole('dialog')).waitFor()
      break
    case 'active': {
      const controls = service.getByRole('heading', { name: 'Gateway checks' }).locator('..')
      await controls.getByText(/429/).first().waitFor()
      assert.equal((await controls.innerText()).match(/\b200\b/g)?.length, 2)
      break
    }
    case 'effect': {
      const table = service.locator('.svc-effect')
      const limited = table.getByRole('row', { name: /^Limited / })
      await limited.getByRole('cell').last().filter({ hasText: /^1$/ }).waitFor()
      assert.equal(await limited.getByRole('cell').first().innerText(), '0')
      await center(table)
      break
    }
    case 'restored':
      await center(service.getByRole('region', { name: 'Verified state' }))
      await service
        .getByText(/REJECTED_DRY_RUN/)
        .first()
        .waitFor()
      break
  }
  const number = stops.indexOf(id)
  if (number >= 0) {
    await delay(450)
    const name = String(number + 1).padStart(2, '0') + '-' + id + '.png'
    const path = join(out, name)
    await page.screenshot({ path })
    result.screenshots.push({ id, name, sha256: digest(path) })
  }
  await delay(holds[id])
  if (id === 'effect') await center(button('Roll back limit'))
  if (['infrastructure', 'receipt', 'pending', 'restored'].includes(id)) await film.stop()
}

async function run(lab) {
  await lab.start()
  mark('register')
  await browse(
    lab,
    'admin',
    async (ui) => {
      const one = await register(ui, 'shop', capture)
      const two = await register(ui, 'second')
      assert.notEqual(one, two)
    },
    viewport,
  )
  mark('closed browser')
  const id = await exerciseIncident(lab, record, async (delivery) => {
    await browse(
      lab,
      'analyst',
      async (ui) => {
        await ui.button('Notifications').click()
        const item = ui.service.locator('[data-delivery-id]')
        const acknowledge = ui.button('Acknowledge', item)
        await acknowledge.waitFor()
        assert.equal(await item.getAttribute('data-delivery-id'), delivery)
        await capture('received', ui)
        await acknowledge.click()
        await item.getByText(/Acknowledged by analyst/).waitFor()
        await capture('receipt', ui)
      },
      { id: 'shop', ...viewport },
    )
  })
  const read = api(lab, 'viewer')
  const path = shop + '/cases/' + id
  const before = (await read(path)).case
  mark('manual')
  await manualJourney(lab, id, record, capture, viewport, async (ui) => {
    const dialog = ui.page.getByRole('dialog')
    const owner = 'shop-duty'
    const note = 'Both logs confirm the denied sign-ins. Check that orders still work.'
    mark('open editor')
    await ui.button('Edit case', dialog).click()
    const form = dialog.getByRole('form', { name: 'Edit case', exact: true })
    mark('fill assignment')
    await form.getByRole('textbox', { name: 'Owner', exact: true }).fill(owner)
    await form.getByRole('combobox', { name: 'Disposition', exact: true }).selectOption('investigating')
    await form.getByRole('textbox', { name: 'Case note', exact: true }).fill(note)
    await capture('assignment', ui)
    mark('confirm assignment')
    await ui.button('Save case', form).click()
    await dialog.getByText(/Case saved/).waitFor()
    await dialog.getByText(note, { exact: true }).waitFor()
    const saved = (await read(path)).case
    assert.equal(saved.version, before.version + 1)
    assert.deepEqual(saved.event_ids, before.event_ids)
    assert.equal(saved.owner, owner)
    assert.equal(saved.disposition, 'investigating')
    assert.deepEqual(saved.notes, [...(before.notes || []), note])
    record('assignment', { version: saved.version, editedInBrowser: true, readByViewer: true })
    await delay(1200)
  })
  assert.equal(measured.A05.seconds, 600)
  assert.equal(measured.A06.effect.after.limited, 1)
  assert.equal(measured.manual.status, 'rolled_back')
  assert.equal(measured.manual.restored, 200)
  assert.deepEqual(
    result.screenshots.map((s) => s.id),
    stops,
  )
  assert.deepEqual(
    film.captions.map((c) => c.id),
    Object.keys(captions),
  )
}

function save(name, value) {
  writeFileSync(join(out, name), value, { flag: 'wx', mode: 0o600 })
}

let lab
const stop = () => {
  process.exitCode = 1
  void lab?.close().catch(() => {})
}
process.once('SIGINT', stop)
process.once('SIGTERM', stop)
try {
  lab = new Lab({ team: true, duration: 600 })
  await withRecording(
    async () => {
      result.sha256 = Object.fromEntries(
        Object.entries(lab.commands).map(([name, path]) => [name, digest(path)]),
      )
      await run(lab)
    },
    film,
    lab,
    result,
  )
  mark('encode')
  result.video = await encode(film, captions, out)
  result.chapters = film.captions.map(({ at, id }) => ({ at: Math.round(at), id }))
  for (const lang of ['en', 'ru']) {
    save('tour.' + lang + '.vtt', subtitles(result.chapters, film.length, lang))
    save('tour.' + lang + '.html', gallery(result, lang))
  }
  mark('verify local files')
  result.tour = await checkTour(out, mark)
  result.status = 'PASS'
} catch (err) {
  const sites = String(err.stack || '').match(
    /(?:browser|film|tour(?:-check)?|journey|incident|record)\.mjs:\d+:\d+/g,
  )
  result.failure = {
    phase,
    kind: ['TimeoutError', 'Error', 'TypeError', 'AssertionError'].includes(err?.name)
      ? err.name
      : 'failure',
    sites: sites?.slice(0, 5),
    browserStep: ['new-context', 'new-page', 'route', 'close-context', 'close-browser'].includes(
      err?.browserStep,
    )
      ? err.browserStep
      : undefined,
  }
  process.exitCode = 1
} finally {
  process.off('SIGINT', stop)
  process.off('SIGTERM', stop)
  rmSync(film.work, { force: true, recursive: true })
  result.finished = new Date().toISOString()
  result.source.end = revision()
  if (process.exitCode) result.status = 'FAIL'
  save('result.json', JSON.stringify(result, null, 2) + '\n')
  process.stdout.write(result.status + ' · ' + out + '\n')
}
