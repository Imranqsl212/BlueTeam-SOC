import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

// Offline captions for the real private lab. Each row is tied to a visible
// browser checkpoint in the same run. Names are local synthetic roles.
const scenes = [
  [
    'connect',
    'Admin',
    'Администратор',
    'Choose a configured website reader. A domain alone gives no log access.',
    'Выбираем настроенный источник. Одного домена для доступа к журналам мало.',
  ],
  [
    'consent',
    'Admin',
    'Администратор',
    'Connect the proxy, application and Linux guest with permission.',
    'Подключаем Nginx, приложение и гостевой Linux с разрешения владельца.',
  ],
  [
    'request',
    'Admin',
    'Администратор',
    'Send a normal request to the local orders API.',
    'Отправляем обычный запрос к локальному API заказов.',
  ],
  [
    'overview',
    'Admin',
    'Администратор',
    'Two logs describe the same request. The chart counts it once.',
    'В двух журналах появился один запрос. На графике он учтён один раз.',
  ],
  [
    'trace',
    'Admin',
    'Администратор',
    'Open the request and follow its gateway ID.',
    'Открываем событие и переходим по идентификатору запроса.',
  ],
  [
    'paired',
    'Admin',
    'Администратор',
    'The gateway ID links both records for /api/orders.',
    'Записи Nginx и приложения для /api/orders связаны общим ID.',
  ],
  [
    'infrastructure',
    'Admin',
    'Администратор',
    'All three readers have delivered records. Next, close the browser.',
    'Данные поступили от трёх источников. Закрываем браузер.',
  ],
  [
    'received',
    'Analyst',
    'Аналитик',
    'The receiver accepted one alert. No one has acknowledged it yet.',
    'Получатель принял одно сообщение. Дежурный ещё не подтвердил чтение.',
  ],
  [
    'receipt',
    'Analyst',
    'Аналитик',
    'The receiver came back. An analyst acknowledged the queued alert.',
    'После восстановления канала оповещение доставлено. Аналитик подтвердил чтение.',
  ],
  [
    'case',
    'Analyst',
    'Аналитик',
    'The application confirms six denied sign-ins out of eight in the training case.',
    'Приложение подтвердило шесть отказов из восьми попыток входа в учебном деле.',
  ],
  [
    'assignment',
    'Analyst',
    'Аналитик',
    'Assign the case and record what to check before changing traffic.',
    'Назначаем ответственного и записываем, что проверить перед изменением.',
  ],
  [
    'observation',
    'Analyst',
    'Аналитик',
    'Nginx still admits the checks. Review the forecast before proposing a limit.',
    'Nginx пока пропускает запросы. Проверяем прогноз для /api/login.',
  ],
  [
    'proposal',
    'Analyst',
    'Аналитик',
    'Propose a ten-minute limit on the shop sign-in route only.',
    'Предлагаем на десять минут ограничить только маршрут входа в магазин.',
  ],
  [
    'pending',
    'Analyst',
    'Аналитик',
    'The analyst cannot approve this proposal. Traffic is unchanged.',
    'Аналитик не может утвердить своё предложение. Трафик идёт по прежним правилам.',
  ],
  [
    'approval',
    'Approver',
    'Согласующий',
    'A second person reviews the service, route and time limit.',
    'Другой сотрудник проверяет сервис, маршрут и срок действия.',
  ],
  [
    'review',
    'Approver',
    'Согласующий',
    'Confirm this exact change. Blue SOC waits for live gateway checks.',
    'Подтверждаем выбранную меру и ждём проверки на шлюзе.',
  ],
  [
    'active',
    'Approver',
    'Согласующий',
    'Nginx returned 429 on the second check. Orders and the other site returned 200.',
    'Повторный запрос входа получил 429. Заказы и второй сайт ответили 200.',
  ],
  [
    'effect',
    'Approver',
    'Согласующий',
    'Compare equal windows. The limit applied once. The orders API still works.',
    'За равные интервалы видно одно ограничение. API заказов продолжает отвечать.',
  ],
  [
    'rollback',
    'Approver',
    'Согласующий',
    'Request an early rollback and verify the active version.',
    'Отменяем меру досрочно и сверяем действующую версию.',
  ],
  [
    'restored',
    'Approver',
    'Согласующий',
    'Nginx is observing again. The repeated sign-in check returns 200.',
    'Nginx вернулся в режим наблюдения. Повторная проверка входа снова даёт 200.',
  ],
]

export const stops = ['consent', 'overview', 'receipt', 'case', 'active', 'effect', 'restored']
export function titles(locale) {
  if (!['en', 'ru'].includes(locale)) throw new Error('Use en or ru')
  return Object.fromEntries(
    scenes.map(([id, en, ru, first, second]) => [
      id,
      locale === 'ru'
        ? { role: ru, title: second, note: 'Учебный стенд' }
        : { role: en, title: first, note: 'Synthetic lab' },
    ]),
  )
}

function clock(ms) {
  return new Date(Math.round(ms)).toISOString().slice(11, 23)
}

// Reject an incomplete or reordered capture before linking a subtitle or
// photograph to the wrong step. Offsets come from the recording clock.
function timelineCheck(timeline, end, complete) {
  const ids = scenes.map(([id]) => id)
  assert.ok(Number.isFinite(end) && end > 0 && end <= 120000)
  assert.equal(timeline[0]?.at, 0)
  if (complete)
    assert.deepEqual(
      timeline.map((row) => row.id),
      ids,
    )
  let previous = -1
  let previousTime = -1
  for (const { id, at } of timeline) {
    const i = ids.indexOf(id)
    assert.ok(i > previous && Number.isFinite(at))
    assert.ok(Math.round(at) > previousTime && Math.round(at) < Math.round(end))
    previous = i
    previousTime = Math.round(at)
  }
}
export function subtitles(timeline, end, locale) {
  const labels = titles(locale)
  timelineCheck(timeline, end, false)
  return (
    'WEBVTT\n\n' +
    timeline
      .map(
        ({ id, at }, i) =>
          clock(at) + ' --> ' + clock(timeline[i + 1]?.at ?? end) + '\n' + labels[id].title + '\n',
      )
      .join('\n')
  )
}

const escape = (s) =>
  String(s)
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')

const style = readFileSync(new URL('./tour.css', import.meta.url), 'utf8')

function stamp(ms) {
  return `<time datetime="PT${Math.round(ms) / 1000}S">${clock(ms).slice(3, 8)}</time>`
}

// Keep both equal windows from one sample. The manual rollback has its
// own, later sample. Their widths and traffic counts can differ.
function comparison({ before, after, window_ms }, ru) {
  const ms = ru ? 'мс' : 'ms'
  const window = Math.round(window_ms)
  assert.ok(Number.isFinite(window_ms) && window > 0 && window_ms <= 60000)
  const rows = [
    [ru ? 'Запросы входа, пропущенные Nginx' : 'Sign-in requests passed by Nginx', 'passed'],
    [ru ? 'Ограниченные запросы входа' : 'Sign-in requests limited', 'limited'],
    [ru ? 'Запросы входа с ответом 5xx' : 'Sign-in responses with 5xx', 'errors'],
    [ru ? 'Время ответа при входе, p95' : 'Sign-in response time, p95', 'p95_ms'],
    [ru ? 'Ответы 2xx на запросы заказов' : 'Orders API responses with 2xx', 'order_success'],
  ]
  const value = (side, name) => {
    const n = side[name]
    assert.ok(Number.isFinite(n) && n >= 0)
    if (name === 'order_success') {
      assert.ok(Number.isInteger(side.orders) && side.orders >= n)
      return n + ' / ' + side.orders
    }
    return name === 'p95_ms' ? n + ' ' + ms : n
  }
  const row = ([title, name]) =>
    `<tr><th scope="row">${title}</th><td>${value(before, name)}</td><td>${value(after, name)}</td></tr>`
  return `<table>
<caption>${ru ? 'Первая сверка после включения. Два интервала по ' : 'First check after activation. Two equal intervals of '}${window} ${ms}.</caption>
<thead><tr><th scope="col">${ru ? 'Журнал Nginx' : 'Nginx log'}</th>
<th scope="col">${ru ? 'До' : 'Before'}</th><th scope="col">${ru ? 'После' : 'After'}</th></tr></thead>
<tbody>${rows.map(row).join('\n')}</tbody></table>`
}

const snapshots = {
  en: ['Connect', 'Traffic', 'Delivery', 'Case', 'Limit', 'Effect', 'Rollback'],
  ru: ['Подключение', 'Трафик', 'Доставка', 'Дело', 'Мера', 'Эффект', 'Отмена'],
}

export function gallery(meta, locale) {
  const labels = titles(locale)
  const ru = locale === 'ru'
  const alt = ru ? 'en' : 'ru'
  const { A03, A04, A06, A07, manual } = meta.measured
  const { captured_ms } = meta.video
  timelineCheck(meta.chapters, captured_ms, true)
  const start = meta.source.start
  if (start.sha !== null) assert.match(start.sha, /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/)
  const revision = start.sha
    ? start.sha + (start.clean ? '' : ru ? ' · с локальными правками' : ' · local changes')
    : ru
      ? 'Локальные исходники без Git'
      : 'Local source without Git'
  const time = (id) => stamp(meta.chapters.find((c) => c.id === id).at)
  const heading = ru
    ? 'От первого запроса до отмены ограничения'
    : 'From first request to verified rollback'
  const ms = ru ? 'мс' : 'ms'
  assert.ok(Number.isFinite(A06.fromClickToHeadingMs))
  assert.ok(Number.isFinite(manual.fromClickToHeadingMs))
  const approval = Math.round(A06.fromClickToHeadingMs)
  const rollback = Math.round(manual.fromClickToHeadingMs)
  for (const n of [
    A03.refused,
    A03.signIns,
    A03.duplicates,
    A04.accepted,
    A04.pending,
    A06.login,
    A07.order,
    A07.second,
    manual.restored,
    approval,
    rollback,
  ])
    assert.ok(Number.isSafeInteger(n) && n >= 0)
  assert.equal(A04.accepted, 1)
  assert.equal(A04.pending, 0)
  const facts = ru
    ? [
        [
          'Вход в магазин',
          `Приложение отклонило ${A03.refused} из ${A03.signIns} попыток. Исключено повторных записей — ${A03.duplicates}.`,
        ],
        [
          'Доставка',
          `Приёмник был выключен. После восстановления он принял ${A04.accepted} оповещение. В очереди осталось ${A04.pending}.`,
        ],
        [
          'Проверка меры',
          `Повторный запрос входа получил ${A06.login}. API заказов вернул ${A07.order}, соседний сайт — ${A07.second}.`,
        ],
        [
          'Возврат',
          `После ручной отмены Nginx снова наблюдает за трафиком. Повторная проверка получила ${manual.restored}.`,
        ],
      ]
    : [
        [
          'Shop sign-in',
          `The app denied ${A03.refused} of ${A03.signIns} attempts. Blue SOC excluded ${A03.duplicates} duplicate records.`,
        ],
        [
          'Delivery',
          `The receiver was offline. On recovery it accepted ${A04.accepted} alert. The queue had ${A04.pending} messages left.`,
        ],
        [
          'Gateway check',
          `The repeat sign-in check returned ${A06.login}. Orders and the second service returned ${A07.order} and ${A07.second}.`,
        ],
        [
          'Restored',
          `The manual rollback restored observation in Nginx. A second check returned ${manual.restored}.`,
        ],
      ]
  const chapters = meta.chapters.map(({ id, at }) => {
    const { role, title } = labels[id]
    return `<li>${stamp(at)} <b>${escape(role)}</b> <span>${escape(title)}</span></li>`
  })
  const links = stops.map((id, i) => `<a href="#${id}">${snapshots[locale][i]}</a>`)
  const figures = stops.map((id, i) => {
    const pic = String(i + 1).padStart(2, '0') + '-' + id + '.png'
    const name = snapshots[locale][i]
    const label = ru ? 'Открыть снимок целиком' : 'Open original image'
    return `<figure id="${id}" tabindex="-1">
<a href="${pic}"><img width="1664" height="848" src="${pic}" alt="${name} · ${label}"></a>
<figcaption>${time(id)} <b>${name}</b> <span>${escape(labels[id].title)}</span></figcaption>
</figure>`
  })

  return `<!doctype html>
<html lang="${locale}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; media-src 'self' file:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Blue SOC · ${heading}</title>
<style>${style}</style>
</head>
<body>
<main id="top">
<header><strong>Blue <b>SOC</b> · Team</strong><a href="tour.${alt}.html" lang="${alt}" hreflang="${alt}">${ru ? 'English' : 'Русский'}</a></header>
<h1>${heading}</h1>
<p>${ru ? 'Проверяем, как ограничить повторные запросы к /api/login и сохранить доступ к заказам. В этом прогоне работают два локальных сайта и Nginx. Все данные вымышлены.' : 'Follow one decision to limit repeat requests to /api/login while keeping orders available. This run uses two local sites, Nginx and synthetic data.'}</p>
<nav aria-label="${ru ? 'По разделам' : 'Sections'}"><a href="#measurements">${ru ? 'Результаты' : 'Results'}</a>
<a href="#transcript">${ru ? 'Расшифровка' : 'Transcript'}</a>
<a href="#frames">${ru ? 'Семь кадров' : 'Seven frames'}</a></nav>
<video controls playsinline preload="metadata" width="1664" height="936" poster="05-active.png" src="blue-soc.mp4" aria-label="${heading}" aria-describedby="cuts"></video>
<div class="files">${stamp(captured_ms)} <a href="blue-soc.mp4">MP4</a> <a href="tour.${locale}.vtt">WebVTT</a> <a href="result.json">${ru ? 'Данные прогона' : 'Run data'} (JSON)</a></div>
<p id="cuts">${ru ? 'Видео без звука. Запись приостановлена при настройке второго сервиса, проверке оповещения с закрытым браузером и смене ролей.' : 'Silent video. Recording pauses during setup of the second service, delivery testing with the browser closed and role changes.'}</p>
<details><summary id="transcript">${ru ? 'Расшифровка по ролям' : 'Transcript by role'}</summary>
<ol>${chapters.join('\n')}</ol></details>
<section id="measurements" tabindex="-1"><h2>${ru ? 'Что изменилось' : 'What changed'}</h2>
<dl>${facts.map(([label, fact]) => `<div><dt>${label}</dt><dd>${escape(fact)}</dd></div>`).join('\n')}</dl>
${comparison(A06.effect, ru)}
<p>${ru ? `От подтверждения до результата в панели прошло ${approval} ${ms} при включении и ${rollback} ${ms} при отмене.` : `From confirmation to the result in the panel, activation took ${approval} ${ms} and rollback took ${rollback} ${ms}.`}</p>
<p>${ru ? 'Выборка мала. Коды HTTP показывают ответы на контрольные запросы. Успешные входы и покупки требуют отдельной проверки в приложении.' : 'This is a small sample. HTTP codes describe the control requests. Successful sign-ins and purchases require separate application evidence.'}</p>
</section>
<section id="frames" tabindex="-1"><h2>${ru ? 'Дело в семи кадрах' : 'The case in seven frames'}</h2>
<p>${ru ? 'Выберите этап. Нажмите на снимок, чтобы открыть его в полном размере.' : 'Choose a step. Select a screenshot to open it at full size.'}</p>
<nav aria-label="${ru ? 'По кадрам' : 'Frames'}">${links.join('\n')}</nav>
${figures.join('\n')}
</section>
<footer><a href="#top">${ru ? 'К началу' : 'Back to top'}</a>
<small>Blue SOC · ${escape(revision)}</small></footer>
</main>
</body>
</html>
`
}
