import { useEffect, useId, useRef, useState, type RefObject } from 'react'
import { ArrowUpRight, Download, Plus, Server, ShieldCheck, X } from 'lucide-react'
import { APIError, AccessError, request, type State } from '../api'
import {
  canInstall,
  changeMessage,
  confirmGrantDownload,
  deviceObservation,
  enrollmentStage,
  formatTags,
  grantDigest,
  grantMessage,
  grantStage,
  grantWindow,
  pendingGrant,
  readLabels,
  validExpectedID,
  type EnrollmentStage as Stage,
  type GrantSample,
  type GrantWindow,
} from './enrollment'
import { archiveMatch, archiveName, localArchiveDigest } from './archive'
import './connected.css'
type Reading = { ts?: string; cpu_total_ticks?: number; cpu_idle_ticks?: number } & Partial<
  Record<`${'disk' | 'memory'}_${'total' | 'available'}_bytes`, number>
>
type Spec = { alias: string; os: string; arch: string; profile: string; group: string; tags: string[] }
type Device = Spec & {
  id: string
  status: string
  target_version?: string
  version_state?: string
  version: string
  last_seen: string
  last_event?: string
  last_process_start?: string
  events: number
  verified_at: string
  expires_at: string
  revoked: boolean
  readings: Reading[]
  alerts: number
  risk: number
}
type Grant = Pick<Spec, 'alias' | 'os' | 'arch' | 'profile'> & {
  origin: string
  ca_pem: string
  expires_at: string
  expected_device_id: string
}
type Target = { os: string; arch: string; version: string }
type Snapshot = {
  grant_pending?: boolean
  has_more?: boolean
  next_alias?: string
  next_id?: string
  targets?: Target[]
  devices: Device[]
  origin: string
  at: string
}
const stamp = (t: string) => (t ? new Date(t).toLocaleString() : '—')
function Chart({
  rows,
  kind,
  label,
}: {
  rows: Reading[]
  kind: 'cpu' | 'memory' | 'disk'
  label: string
}) {
  const values = rows.map((r, i) => {
    const prev = rows[i - 1]
    const a =
      kind === 'cpu'
        ? Number(r.cpu_total_ticks) - Number(prev?.cpu_total_ticks)
        : Number(r[`${kind}_total_bytes`])
    const b =
      kind === 'cpu'
        ? Number(r.cpu_idle_ticks) - Number(prev?.cpu_idle_ticks)
        : Number(r[`${kind}_available_bytes`])
    return a > 0 && b >= 0 && b <= a ? ((a - b) / a) * 100 : undefined
  })
  const last = values.at(-1)
  return (
    <div className="fc-chart">
      <span>{label}</span>
      <strong>{last === undefined ? '—' : last.toFixed(1) + '%'}</strong>
      <svg viewBox="0 0 120 32" aria-hidden="true">
        {values.map(
          (v, i) =>
            v !== undefined && (
              <rect
                key={i}
                x={120 - (values.length - i) * 6}
                y={32 - v * 0.32}
                width={4}
                height={v * 0.32}
                rx={1}
              />
            ),
        )}
      </svg>
    </div>
  )
}
function Observation({ device, ru }: { device: Device; ru: boolean }) {
  const { kind, label, help, record, heartbeat, started } = deviceObservation(device, ru)
  const time = (ts?: string) =>
    ts ? (
      <time dateTime={ts} title={ts}>
        {stamp(ts)}
      </time>
    ) : (
      '—'
    )
  return (
    <div className="fc-observation" data-fleet-observation={kind}>
      <strong>{label}</strong>
      <p>{help}</p>
      <div className="fc-data">
        <div data-fleet-last-record="">
          {ru ? 'Последняя запись · приём' : 'Last record · received'}
          <b>{time(record)}</b>
        </div>
        <div data-fleet-heartbeat="">
          {ru ? 'Сигнал агента · устройство' : 'Heartbeat · device time'}
          <b>{time(heartbeat)}</b>
        </div>
        <div data-fleet-started="">
          {ru ? 'Запуск процесса · устройство' : 'Process start · device time'}
          <b>
            {device.last_process_start === undefined
              ? ru
                ? 'Нет данных'
                : 'Unavailable'
              : time(started)}
          </b>
        </div>
      </div>
    </div>
  )
}

function Labels({
  device,
  setInvalid,
  save,
  ru,
}: {
  device?: Device
  setInvalid?: (invalid: boolean) => void
  save?: (group: string, tags: string[]) => void
  ru: boolean
}) {
  const hint = useId()
  const warning = useId()
  const [groupDraft, setGroup] = useState<string>()
  const [listDraft, setList] = useState<string>()
  // An untouched field follows the latest device snapshot when Fleet refreshes.
  const storedGroup = device?.group || ''
  const storedList = formatTags(device?.tags || [])
  const group = groupDraft ?? storedGroup
  const list = listDraft ?? storedList
  const { issue, value, invalid } = readLabels(group, list, ru)
  useEffect(() => {
    if (device && value) {
      if (value.group === storedGroup) setGroup(undefined)
      if (formatTags(value.tags) === storedList) setList(undefined)
    }
  }, [storedGroup, storedList])
  // Keep the form's submit button and field warning in the same React update.
  // Device edits have their own save button and do not notify an outer form.
  function edit(field: 'group' | 'tags', next: string) {
    if (field === 'group') {
      setGroup(next === storedGroup ? undefined : next)
      setInvalid?.(!!readLabels(next, list, ru).issue)
    } else {
      setList(next === storedList ? undefined : next)
      setInvalid?.(!!readLabels(group, next, ru).issue)
    }
  }
  return (
    <>
      <label>
        {ru ? 'Группа' : 'Group'}
        <input
          name="group"
          maxLength={256}
          value={group}
          aria-invalid={invalid === 'group'}
          aria-describedby={invalid === 'group' ? warning : undefined}
          onChange={(e) => edit('group', e.target.value)}
        />
      </label>
      <label>
        {ru ? 'Метки через запятую' : 'Tags, comma separated'}
        <input
          name="tags"
          value={list}
          aria-invalid={invalid === 'tags'}
          aria-describedby={invalid === 'tags' ? hint + ' ' + warning : hint}
          onChange={(e) => edit('tags', e.target.value)}
        />
      </label>
      {save && (
        <button type="button" disabled={!value} onClick={() => value && save(value.group, value.tags)}>
          {ru ? 'Сохранить' : 'Save labels'}
        </button>
      )}
      <small id={hint} style={{ gridColumn: '1 / -1' }}>
        {ru
          ? 'Метки с запятой заключайте в двойные кавычки.'
          : 'Use double quotes for tags containing a comma.'}{' '}
        <code>{ru ? '"зона,а", архив' : '"zone,a", archive'}</code>{' '}
        {ru ? 'задаёт две метки.' : 'creates two tags.'}
      </small>
      {issue && (
        <p id={warning} role="alert" style={{ gridColumn: '1 / -1' }}>
          {issue}
        </p>
      )}
    </>
  )
}
function Targets({ targets, ru, save }: { targets: Target[]; ru: boolean; save: (t: Target) => void }) {
  const [os, setOS] = useState('linux'),
    [arch, platform] = useState('arm64')
  const version = targets.find((t) => t.os === os && t.arch === arch)?.version || ''
  return (
    <details className="fc-panel">
      <summary>
        {ru ? 'Целевые версии агента' : 'Agent version targets'} · {targets.length}
      </summary>
      <p>
        {ru
          ? 'Задайте ориентир для сравнения версий. Обновления выполняются вручную.'
          : 'Set a comparison target per platform. Upgrades are performed manually.'}
      </p>
      <form
        className="fc-fields"
        onSubmit={(e) => {
          e.preventDefault()
          save({ os, arch, version: String(new FormData(e.currentTarget).get('target')).trim() })
        }}
      >
        <label>
          {ru ? 'Система' : 'Platform'}
          <select value={os} onChange={(e) => setOS(e.target.value)}>
            <option value="linux">Linux</option>
            <option value="macos">macOS</option>
            <option value="windows">Windows</option>
          </select>
        </label>
        <label>
          {ru ? 'Процессор' : 'Processor'}
          <select value={arch} onChange={(e) => platform(e.target.value)}>
            <option>arm64</option>
            <option>amd64</option>
          </select>
        </label>
        <label>
          {ru ? 'Целевая версия' : 'Version target'}
          <input
            name="target"
            required
            key={os + arch + version}
            defaultValue={version}
            maxLength={40}
            placeholder="0.2.0"
          />
        </label>
        <button>{ru ? 'Сохранить версию' : 'Set target'}</button>
        {version && (
          <button type="button" onClick={() => save({ os, arch, version: '' })}>
            {ru ? 'Убрать цель' : 'Remove target'}
          </button>
        )}
      </form>
    </details>
  )
}
const ruStatus: Record<string, string> = {
  online: 'на связи',
  offline: 'нет связи',
  expired: 'истёк срок',
  enrolled: 'зарегистрирован',
  revoked: 'отозван',
  current: 'актуальная',
  upgrade: 'нужно обновление',
  newer: 'новее',
  unknown: 'неизвестно',
}
function finishedEnrollment(stage: Stage) {
  return stage === 'lost' || stage === 'expired' || stage === 'received'
}
type GrantRefresh = () => Promise<Stage | undefined>
function Connection({
  stage,
  update,
  grant,
  grantHash,
  refresh,
  ru,
  live,
  revoke,
}: {
  grant: Grant
  grantHash: RefObject<string>
  refresh: RefObject<GrantRefresh | null>
  stage: Stage
  update: (s: Stage, sample?: GrantSample) => void
  ru: boolean
  live: () => void
  revoke: () => void
}) {
  const phase = stage
  const [device, identify] = useState<Device>()
  const registered = useRef('')
  const [attempt, retry] = useState(0)
  const finished = finishedEnrollment(phase)
  useEffect(() => {
    if (finished || !validExpectedID(grant.expected_device_id)) return
    let controller: AbortController | undefined
    let timer: ReturnType<typeof setTimeout>
    async function sync(): Promise<Stage | undefined> {
      // A download must supersede an older poll, even if that poll is
      // already waiting for a response. Keep only one request and timer.
      clearTimeout(timer)
      controller?.abort()
      controller = new AbortController()
      const { signal } = controller
      let result: Stage | undefined
      try {
        const headers: Record<string, string> = {}
        if (!registered.current) {
          if (!grantHash.current) {
            update('lost')
            return
          }
          headers['X-Fleet-Grant-SHA256'] = grantHash.current
        }
        const started = performance.now()
        const page = await request<Snapshot>(
          '/fleet?active_alias=' + encodeURIComponent(grant.alias),
          undefined,
          'GET',
          headers,
          signal,
        )
        if (signal.aborted) return
        const next = enrollmentStage(grant, registered.current, page)
        update(next, { at: page.at, started })
        if (next === 'lost' || next === 'expired') return
        if (page.devices.length) {
          registered.current = page.devices[0].id
          identify(page.devices[0])
        }
        if (next === 'received') return
        result = next
      } catch (e) {
        if (signal.aborted) return
        if (e instanceof AccessError) {
          update('lost')
          revoke()
          return
        }
        update(enrollmentStage(grant, registered.current))
      }
      if (!signal.aborted) timer = setTimeout(sync, 1500)
      return result
    }
    refresh.current = sync
    void sync()
    return () => {
      refresh.current = null
      controller?.abort()
      clearTimeout(timer)
    }
  }, [grant, grantHash, refresh, attempt, finished])
  const labels = {
    checking: ru ? 'Проверяем приглашение' : 'Checking grant status',
    waiting: ru ? 'Ожидаем регистрацию' : 'Waiting for enrollment',
    enrolled: ru ? 'Устройство зарегистрировано. Выполните verify.' : 'Enrolled. Run verify.',
    verified: ru
      ? 'Проверка пройдена. Ожидаем первую метрику.'
      : 'Verified. Waiting for the first health sample.',
    received: ru ? 'Первая метрика получена' : 'First health sample received',
    expired: ru
      ? 'Срок действия истёк. Удалите все копии файла и проверьте регистрацию перед повторной выдачей.'
      : 'Grant expired. Delete all copies and check Fleet before issuing another grant.',
    lost: ru
      ? 'Приглашение заменено или его не удалось подтвердить. Удалите все копии файла и сверьте ID регистрации в разделе «Серверы».'
      : 'This grant was replaced or could not be confirmed. Delete all copies and check the registered device ID in Fleet.',
    retry: ru
      ? 'Не удалось проверить приглашение. Скачивание приостановлено. Повторяем запрос.'
      : 'Cannot confirm grant status. Download paused. Retrying.',
    reconnecting: ru
      ? 'Устройство зарегистрировано. Связь прервалась. Повторяем проверку статуса. Не регистрируйте устройство заново.'
      : 'The device is enrolled. Connection interrupted. Retrying the status check. Do not enroll again.',
  }
  return (
    <div className="fc-enrollment" data-phase={phase} role="status">
      <span>
        <strong>{labels[phase]}</strong>
        {(phase === 'lost' || phase === 'retry' || canInstall(phase)) &&
          validExpectedID(grant.expected_device_id) && (
            <small>
              {ru ? 'Ожидаемый ID' : 'Expected ID'} · {grant.expected_device_id}
            </small>
          )}
        {device && phase !== 'lost' && (
          <small>
            {device.id} · {stamp(device.last_seen)}
          </small>
        )}
      </span>
      {(phase === 'reconnecting' || phase === 'retry') && (
        <button type="button" onClick={() => retry((n) => n + 1)}>
          {ru ? 'Проверить сейчас' : 'Check status now'}
        </button>
      )}
      {phase === 'received' && (
        <button onClick={live}>
          {ru ? 'Открыть монитор' : 'Open live monitor'} <ArrowUpRight size={16} />
        </button>
      )}
    </div>
  )
}

function Commands({
  stage,
  windows,
  ru,
  scope,
  queueMiB,
  filename,
}: {
  windows: boolean
  stage: Stage
  ru: boolean
  scope: string
  queueMiB: number
  filename: string
}) {
  const [installer, useSetup] = useState(true)
  const [copied, copy] = useState('')
  useEffect(() => {
    copy('')
  }, [stage])
  // Keep the chosen installer across a temporary outage without showing
  // commands while the registered device's current state is unknown.
  if (stage === 'reconnecting' || stage === 'retry') return null
  const setup = windows ? '.\\bluesoc-setup.exe' : './bluesoc-setup'
  const dir = windows ? '.\\tools' : './tools'
  const agent = windows
    ? (installer ? dir : '.') + '\\bluesoc-agent.exe'
    : (installer ? dir : '.') + '/bluesoc-agent'
  const state = windows ? '.\\device' : './device'
  const maintenance = (
    <details className="fc-archive">
      <summary>
        {ru ? 'Пауза, очередь и удаление' : 'Pause, check the queue or uninstall'} · {queueMiB}{' '}
        {ru ? 'МиБ' : 'MiB'}
      </summary>
      <p>
        {ru
          ? 'Для агента 0.2.0. Откройте второй терминал в той же папке. Команда pause останавливает сбор и сохраняет данные в очереди.'
          : 'Agent 0.2.0. Open another terminal in the same directory. Pause stops collection and preserves pending records.'}
      </p>
      <div className="fc-start">
        <code>
          {agent} pause -state {state}
        </code>
        <code>
          {agent} queue -state {state}
        </code>
      </div>
      <p>
        {ru
          ? 'Проверьте очередь и область сбора. Команда resume только снимает паузу. Для продолжения сбора запустите агент вручную.'
          : 'Review the queue and collection scope. Resume only clears the pause. To continue collecting, start the agent manually.'}
      </p>
      <div className="fc-start">
        <code>
          {agent} resume -state {state}
        </code>
      </div>
      <p>
        {ru
          ? 'Перед удалением остановите агент. Если доставка разрешена и в очереди есть записи, снимите паузу и выполните flush до отзыва сертификата. Запускать сбор снова не нужно.'
          : 'Before removal, stop the agent. If delivery is authorized and records remain, clear any pause and flush before revocation. Leave collection stopped.'}
      </p>
      <div className="fc-start">
        <code>
          {agent} flush -state {state}
        </code>
        <code>
          {agent} queue -state {state}
        </code>
      </div>
      <p>
        {ru
          ? 'Проверьте pending_records = 0 и approximate = false. При ошибке сохраните папку устройства. После доставки отзовите устройство в разделе «Серверы».'
          : 'Check for pending_records = 0 and approximate = false. Keep the device directory on error. After delivery, revoke the device in Fleet.'}
      </p>
      {installer ? (
        <div className="fc-start">
          <strong>{ru ? 'Удалить программы после отзыва' : 'Remove binaries after revocation'}</strong>
          <code>
            {setup} remove -dir {dir}
          </code>
        </div>
      ) : (
        <p>
          {ru
            ? 'После отзыва удалите только две установленные программы.'
            : 'After revocation, remove only the two installed binaries.'}
        </p>
      )}
    </details>
  )
  if (stage === 'received') return maintenance
  const source = windows ? 'Get-Content -Raw -Encoding UTF8 .\\' + filename + ' | ' : ''
  const input = windows ? '-' : filename
  const run = agent + ' run -state ' + state + scope
  const install = [
    ...(!windows ? ['chmod 600 ' + filename] : []),
    ...(installer ? [setup + ' install -dir ' + dir, setup + ' verify -dir ' + dir] : []),
    source + agent + ' check -grant ' + input,
    source +
      agent +
      ' enroll -state ' +
      state +
      ' -grant ' +
      input +
      (queueMiB === 8 ? '' : ' -queue-mib ' + queueMiB),
  ]
  const commands = [
    ...(canInstall(stage) ? install : []),
    ...(stage === 'verified' ? [] : [agent + ' verify -state ' + state]),
    run + ' -dry-run',
  ].join('\n')
  return (
    <>
      <div className="fc-line">
        <label>
          {ru ? 'Способ установки' : 'Install method'}{' '}
          <select
            value={installer ? 'setup' : 'pair'}
            onChange={(e) => {
              useSetup(e.target.value === 'setup')
              copy('')
            }}
          >
            <option value="setup">{ru ? 'Установщик' : 'Installer'}</option>
            <option value="pair">{ru ? 'Две программы' : 'Separate binaries'}</option>
          </select>
        </label>
        {navigator.clipboard && (
          <button
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(commands)
                copy(ru ? 'Скопировано' : 'Copied')
              } catch {
                copy(ru ? 'Выделите команды вручную' : 'Select the commands manually')
              }
            }}
          >
            {copied || (ru ? 'Скопировать команды' : 'Copy commands')}
          </button>
        )}
      </div>
      <p>
        {windows ? 'PowerShell' : 'sh'} ·{' '}
        {ru
          ? 'Выполняйте по одной строке. При ошибке остановитесь. Перед последней командой проверьте состав данных.'
          : 'Run one line at a time. Stop on error. Review the data selection before the last command.'}
      </p>
      <pre>{commands}</pre>
      <div className="fc-start">
        <strong>{ru ? 'Запуск после проверки' : 'Start after review'}</strong>
        <code>{run}</code>
      </div>
      {maintenance}
    </>
  )
}

function ReceiverNote({ origin, ru }: { origin?: string; ru: boolean }) {
  if (!origin)
    return (
      <p role="note">
        {ru
          ? 'Адрес приёмника пока неизвестен. Проверьте его перед подключением.'
          : 'Receiver address unavailable. Confirm it before connecting.'}
      </p>
    )
  const local = /^https:\/\/(?:127\.\d+\.\d+\.\d+|\[::1\]|localhost\.?)(?::\d+)?\/?$/i.test(origin)
  return (
    <p role="note">
      {ru ? 'Приёмник' : 'Receiver'} · <code>{origin}</code>{' '}
      {local
        ? ru
          ? 'Этот адрес доступен только на той же машине или через изолированный канал. Для удалённого сервера задайте доступный частный адрес приёмника.'
          : 'Loopback requires the same host or an isolated transport. Use a reachable private receiver address for a remote server.'
        : ru
          ? 'Проверьте частный маршрут с сервера и соответствие имени в сертификате.'
          : 'Check the private route from the server and the name on the receiver certificate.'}
    </p>
  )
}

function Enroll({
  origin,
  ru,
  close,
  revoke,
  live,
}: {
  live: () => void
  origin?: string
  ru: boolean
  close: () => void
  revoke: () => void
}) {
  const [os, setOS] = useState('linux'),
    [profile, setProfile] = useState('minimal'),
    [grant, setGrant] = useState<Grant>(),
    [busy, setBusy] = useState(false),
    [error, fail] = useState('')
  const [arch, setArch] = useState('arm64')
  const [queue, setQueue] = useState('8')
  const [invalidLabels, setInvalidLabels] = useState(false)
  const validQueue = /^([1-9]|[1-5][0-9]|6[0-4])$/.test(queue)
  const [expected, setExpected] = useState('')
  const [digest, setDigest] = useState('')
  const upload = useRef<HTMLInputElement>(null)
  const generation = useRef(0)
  const archive = archiveName(os, arch)
  const check = archiveMatch(expected, digest, archive)
  const ready = check === 'unused' || check === 'match'
  function clearArchive() {
    generation.current++
    if (upload.current) upload.current.value = ''
    setExpected('')
    setDigest('')
    approve(false)
  }
  async function checkArchive(file?: File) {
    const current = ++generation.current
    if (!file) {
      setDigest('')
      return
    }
    setDigest('pending')
    try {
      const hash = await localArchiveDigest(file, archive)
      if (current === generation.current) setDigest(hash)
    } catch {
      if (current === generation.current) setDigest('error')
    }
  }
  const [status, setStatus] = useState<GrantWindow>({ stage: 'checking', deadline: Infinity })
  const { stage, deadline } = status
  const latest = useRef(status)
  // Send only the digest in the scoped status header. Keep both values
  // out of state and drop them together once the invitation is no longer pending.
  const secret = useRef('')
  const grantHash = useRef('')
  const refresh = useRef<GrantRefresh | null>(null)
  function update(next: Stage, sample?: GrantSample, expiresAt = grant?.expires_at ?? '') {
    const current = latest.current
    if (finishedEnrollment(current.stage)) return
    const checked = grantWindow(next, expiresAt, current.deadline, sample)
    // A click on the old button can run before React commits this update.
    latest.current = checked
    if (!pendingGrant(checked.stage)) {
      secret.current = ''
      grantHash.current = ''
    }
    if (current.stage !== checked.stage || current.deadline !== checked.deadline) setStatus(checked)
  }
  useEffect(() => {
    if (!grant || !secret.current || !Number.isFinite(deadline)) return
    const timer = setTimeout(
      () => {
        if (secret.current) update('expired')
      },
      Math.max(0, Math.ceil(deadline - performance.now())),
    )
    return () => clearTimeout(timer)
  }, [grant, deadline])
  const fresh = canInstall(stage)
  const actionable = fresh || stage === 'enrolled' || stage === 'verified'
  const [consent, approve] = useState(false)
  const windows = os === 'windows'
  const linux = os === 'linux'
  const process = profile === 'standard' || profile === 'advanced',
    extended = profile === 'advanced' || profile === 'custom'
  const [tree, setTree] = useState(true)
  const scope = process
    ? linux && tree
      ? ' -process-scope pid:$APP_PID'
      : ' -process-scope single:$APP_PID'
    : ''
  const filename = 'enroll-' + grant?.alias + '.json'
  return (
    <section className="fc-panel fc-add" aria-label={ru ? 'Добавить сервер' : 'Add server'}>
      <div className="fc-line">
        <h2>{ru ? 'Регистрация устройства' : 'Enroll a device'}</h2>
        <button aria-label={ru ? 'Закрыть' : 'Close'} onClick={close}>
          <X size={16} />
        </button>
      </div>
      {!grant ? (
        <form
          onSubmit={async (e) => {
            e.preventDefault()
            if (!ready || busy || !consent || !validQueue) return
            const form = new FormData(e.currentTarget)
            const { value } = readLabels(String(form.get('group')), String(form.get('tags')), ru)
            if (!value) {
              fail('')
              return
            }
            setBusy(true)
            fail('')
            try {
              const { token, ...g } = await request<Grant & { token: string }>('/fleet/grants', {
                os,
                profile,
                alias: form.get('alias'),
                arch,
                ...value,
              })
              if (
                !g.origin?.startsWith('https://') ||
                !g.ca_pem ||
                g.alias !== form.get('alias') ||
                g.os !== os ||
                g.arch !== arch ||
                g.profile !== profile
              ) {
                fail(grantMessage(undefined, ru))
                return
              }
              const next = grantStage(g, token)
              if (pendingGrant(next)) {
                grantHash.current = await grantDigest(token)
                secret.current = token
              }
              update(next, undefined, g.expires_at)
              setGrant(g)
            } catch (e) {
              if (e instanceof AccessError) revoke()
              else fail(grantMessage(e instanceof APIError ? e.code : undefined, ru))
            } finally {
              setBusy(false)
            }
          }}
        >
          <fieldset className="fc-enroll-fields" disabled={busy}>
            <div className="fc-fields">
              <label>
                {ru ? 'Операционная система' : 'Operating system'}
                <select
                  value={os}
                  onChange={(e) => {
                    setOS(e.target.value)
                    setProfile('minimal')
                    clearArchive()
                  }}
                >
                  <option value="linux">Linux</option>
                  <option value="macos">macOS</option>
                  <option value="windows">Windows</option>
                </select>
              </label>
              <label>
                {ru ? 'Архитектура' : 'Architecture'}
                <select
                  name="arch"
                  value={arch}
                  onChange={(e) => {
                    setArch(e.target.value)
                    clearArchive()
                  }}
                >
                  <option>arm64</option>
                  <option>amd64</option>
                </select>
              </label>
              <label>
                {ru ? 'Псевдоним' : 'Device alias'}
                <input
                  required
                  name="alias"
                  onChange={() => approve(false)}
                  pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,62}"
                  placeholder="edge-01"
                />
              </label>
              <label>
                {ru ? 'Профиль' : 'Collection profile'}
                <select
                  value={profile}
                  onChange={(e) => {
                    setProfile(e.target.value)
                    approve(false)
                  }}
                >
                  {['minimal', 'standard', 'advanced', 'custom'].map((p) => (
                    <option key={p}>{p}</option>
                  ))}
                </select>
              </label>
              {process && linux && (
                <label>
                  {ru ? 'Область наблюдения' : 'Process scope'}
                  <select
                    value={tree ? 'tree' : 'single'}
                    onChange={(e) => {
                      setTree(e.target.value === 'tree')
                      approve(false)
                    }}
                  >
                    <option value="tree">{ru ? 'Дерево PID' : 'Process tree'}</option>
                    <option value="single">{ru ? 'Один PID' : 'Single PID'}</option>
                  </select>
                </label>
              )}
              <Labels ru={ru} setInvalid={setInvalidLabels} />
            </div>
            <p>
              {ru
                ? 'Запускайте от обычного пользователя. Регистрация передаёт ОС, архитектуру, ID, псевдоним, время, номер записи и версию. Проверка отправляет тест и очередь. При запуске передаются профиль, состояние источников, число логических процессоров, время работы, процессорное время и пиковая память коллектора.'
                : 'Use a regular account. Enrollment sends OS, architecture, ID, alias, time, sequence and version. Verify sends a test and queued records. Run reports profile, source status, logical CPU count, uptime, collector CPU time and peak memory.'}
              {profile === 'minimal' &&
                (ru
                  ? ' Без списка процессов, проверки файлов и учёта соединений.'
                  : ' No process inventory, file checks or connection inventory.')}
            </p>
            {(process || profile === 'custom') && (
              <p>
                {profile === 'custom' && (ru ? 'По желанию. ' : 'Optional. ')}
                {ru
                  ? 'Опрос передаёт короткие имена процессов, PID, метки запуска и изменения видимости. Короткие процессы можно пропустить.'
                  : 'Polling reports short process names, PIDs, start markers and changes in visibility. It can miss brief processes.'}{' '}
                {process && linux && tree
                  ? ru
                    ? 'В дереве видны потомки и их родительские PID.'
                    : 'Tree scope includes descendants and their parent IDs.'
                  : ru
                    ? 'Режим single исключает родителя и потомков.'
                    : 'Single PID excludes its parent and children.'}{' '}
                {!windows &&
                  (ru
                    ? 'В командной строке all охватывает все видимые процессы и их родительские PID. '
                    : 'The all option in the CLI includes every visible process and parent PID. ')}
                {(linux || (windows && process)) &&
                  (ru
                    ? 'Счётчики CPU, оперативной памяти и диска выходят за пределы PID.'
                    : 'CPU, RAM and disk counters extend beyond the PID scope.')}
              </p>
            )}
            {windows && profile === 'advanced' && (
              <p>
                {ru
                  ? 'Локально можно выбрать до восьми обычных файлов по 2 МиБ вне папок состояния и учётных данных. Проверка не чаще раза в 30 секунд. Передаются путь, размер, время изменения и SHA-256 либо путь и ошибка. Содержимое остаётся на устройстве.'
                  : 'Optionally select up to eight regular files locally, each up to 2 MiB, outside device state and credential storage. Checks run at most once every 30 seconds. The receiver gets the path, size, modification time and SHA-256 or the path and error. Contents stay on the device.'}
              </p>
            )}
            {extended && !windows && (
              <p>
                {ru
                  ? 'Можно выбрать до 64 файлов по 16 МиБ. Локально читается содержимое, передаются путь, размер, время изменения и SHA-256 либо путь и ошибка. Из выбранных экспортов передаются результаты SSH и IP, имена и состояние служб, события безопасности, названия, версии и архитектура пакетов Debian. Не выбирайте секреты.'
                  : 'Optional checks read up to 64 files of 16 MiB each locally and send path, size, modification time and SHA-256 or path and error. Selected exports can send SSH outcomes and IPs, service names and changes, security actions and Debian package names, versions and architecture. Exclude secrets.'}
                {linux &&
                  (ru
                    ? ' Флаг -network добавляет адреса и порты установленных TCP-соединений всего сетевого пространства.'
                    : ' The -network option adds established TCP addresses and ports across the network namespace.')}
              </p>
            )}
            <label className="fc-capacity">
              {ru ? 'Очередь на устройстве, МиБ' : 'Offline queue (MiB)'}
              <input
                value={queue}
                required
                inputMode="numeric"
                maxLength={2}
                aria-invalid={!validQueue}
                aria-describedby="queue-note"
                onChange={(e) => {
                  setQueue(e.currentTarget.value)
                  approve(false)
                }}
              />
            </label>
            {!validQueue && (
              <p role="alert">
                {ru
                  ? 'Введите целое число от 1 до 64 без ведущих нулей.'
                  : 'Enter a whole number from 1 to 64 without leading zeros.'}
              </p>
            )}
            <p id="queue-note">
              {ru
                ? 'От 1 до 64 МиБ, по умолчанию 8. Лимит сохраняется при регистрации. Заполненная очередь приостанавливает сбор, возможны пропуски. Локальные записи без срока давности. Подтверждённые записи удаляются при следующем добавлении. На сервере нет автоудаления. Очистка истории Team сохраняет события.'
                : 'Choose 1–64 MiB at enrollment. The default is 8. A full queue pauses sampling, so events can be missed. Local records have no time limit. The next append removes acknowledged rows. Server records do not expire automatically. Team history cleanup preserves events.'}
            </p>
            <ReceiverNote origin={origin} ru={ru} />
            <p>
              {ru
                ? 'Для подключения нужен отдельный пакет с bluesoc-setup. В установку Lite он не входит. Проверьте пакет до выдачи файла. Команда pause приостанавливает сбор и сохраняет очередь.'
                : 'Use the separate endpoint package with bluesoc-setup. The Lite installer omits it. Verify the package before issuing a grant. The pause command stops collection and keeps queued records.'}
            </p>
            <details className="fc-archive">
              <summary>
                {ru ? 'Сборка пакета из исходников' : 'Build the endpoint package from source'}
              </summary>
              <p>
                {ru
                  ? 'На машине сборки используйте исходники той же версии и новый каталог. Проверьте требования в docs/PLATFORMS.md. Затем передайте проверенный пакет на сервер.'
                  : 'Use the same source revision on a build machine and a new output directory. Check the prerequisites in docs/PLATFORMS.md. Transfer the verified package to the server.'}
              </p>
              <code>
                node ops/agent/platform.mjs {os === 'macos' ? 'darwin' : os}-{arch} installer
              </code>
            </details>
            <details className="fc-archive">
              <summary>
                {ru ? 'Сверить архив' : 'Check archive'} · {archive}
              </summary>
              <p>
                {ru
                  ? 'Необязательно при независимой проверке. Возьмите SHA-256 из доверенного источника. Браузер сверит байты локально. Совпадение не подтверждает издателя.'
                  : 'Optional if verified separately. Use a SHA-256 from a trusted source. The browser checks bytes locally. A match does not authenticate the publisher.'}
              </p>
              <div className="fc-fields">
                <label>
                  {ru ? 'Контрольная сумма SHA-256' : 'Trusted SHA-256'}
                  <input
                    autoComplete="off"
                    spellCheck={false}
                    maxLength={200}
                    value={expected}
                    onChange={(e) => setExpected(e.target.value)}
                  />
                </label>
                <label>
                  {ru ? 'Архив агента' : 'Agent archive'}
                  <input
                    type="file"
                    ref={upload}
                    accept={windows ? '.zip' : '.gz'}
                    onChange={(e) => void checkArchive(e.target.files?.[0])}
                  />
                </label>
              </div>
              {check !== 'unused' && (
                <button type="button" onClick={clearArchive}>
                  {ru ? 'Сбросить проверку' : 'Clear check'}
                </button>
              )}
            </details>
            {check !== 'unused' && (
              <p role="status" data-archive={check}>
                {
                  {
                    pending: ru ? 'Проверяем архив…' : 'Checking archive…',
                    error: ru
                      ? 'Выберите указанный архив до 64 МиБ. Проверьте имя и доступ к файлу.'
                      : 'Choose the named archive up to 64 MiB. Check its filename and read access.',
                    missing: ru ? 'Выберите архив.' : 'Select the archive.',
                    checksum: ru
                      ? 'Вставьте 64 шестнадцатеричных символа или строку SHA-256 для этого архива.'
                      : 'Paste 64 hexadecimal digits or the SHA-256 line for this archive.',
                    mismatch: ru
                      ? 'Суммы различаются. Не запускайте этот файл.'
                      : 'Checksum mismatch. Do not run this file.',
                    match: ru ? 'SHA-256 архива совпадает.' : 'Archive SHA-256 matches.',
                  }[check]
                }
              </p>
            )}
            <label className="fc-confirm">
              <input
                type="checkbox"
                checked={consent}
                onChange={(e) => approve(e.target.checked)}
                required
              />
              {ru
                ? 'Я уполномочен подключить этот сервер и согласен с указанным сбором.'
                : 'I am authorized to enroll this device and approve this collection scope.'}
            </label>
          </fieldset>
          {error && <p role="alert">{error}</p>}
          <button
            className="primary"
            disabled={!consent || busy || !ready || !validQueue || invalidLabels}
          >
            {ru ? 'Создать одноразовый файл' : 'Create single-use grant'}
          </button>
        </form>
      ) : (
        <>
          <Connection
            stage={stage}
            update={update}
            grant={grant}
            grantHash={grantHash}
            refresh={refresh}
            live={live}
            revoke={revoke}
            ru={ru}
          />
          {!fresh && (
            <p>
              {grant.alias} · {grant.os} / {grant.arch} · {grant.profile}
            </p>
          )}
          {fresh && (
            <>
              <ReceiverNote origin={grant.origin} ru={ru} />
              <p>
                {grant.alias} · {grant.os} / {grant.arch} · {grant.profile} ·{' '}
                {ru ? 'Срок действия до' : 'Expires'} {stamp(grant.expires_at)}
              </p>
              <button
                className="primary"
                onClick={async () => {
                  const checkNow = refresh.current
                  if (!checkNow || !secret.current || !grantHash.current) return
                  const confirmed = await confirmGrantDownload(grant, {
                    token: () => secret.current,
                    current: () => latest.current,
                    update,
                    refresh: checkNow,
                  })
                  if (!confirmed || checkNow !== refresh.current || !secret.current) return
                  const a = document.createElement('a')
                  a.download = filename
                  a.href = URL.createObjectURL(
                    new Blob([JSON.stringify({ ...grant, token: secret.current })], {
                      type: 'application/json',
                    }),
                  )
                  a.click()
                  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
                }}
              >
                <Download size={16} />
                {ru ? 'Скачать файл регистрации' : 'Download grant'}
              </button>
              <p>
                {ru
                  ? 'Сверьте контрольные суммы установщика или пары программ для выбранной системы. Передайте файлы и приглашение по защищённому каналу. Запускайте без прав администратора в новой личной папке. Команда check сверяет сертификат и адрес без отправки приглашения.'
                  : 'Verify the checksums for your installer or binary pair. Transfer the files and grant securely. Run unprivileged in a new private directory. The check command verifies the TLS receiver without sending the grant.'}
              </p>
            </>
          )}
          {(actionable || stage === 'retry' || stage === 'reconnecting' || stage === 'received') && (
            <>
              {actionable && process && (
                <p>
                  {ru
                    ? 'Задайте APP_PID для разрешённого процесса. Проверьте PID перед перезапуском.'
                    : 'Set APP_PID to the authorized process ID. Recheck it before restarting.'}
                </p>
              )}
              <Commands
                queueMiB={Number(queue)}
                stage={stage}
                windows={windows}
                ru={ru}
                scope={scope}
                filename={filename}
              />
              {actionable && extended && (
                <p>
                  {ru
                    ? 'Выберите только разрешённые флаги run и повторите -dry-run'
                    : 'Choose only approved run flags and repeat -dry-run'}{' '}
                  ·{' '}
                  <code>
                    {!windows &&
                      '-watch-file /path/to/file -system-log /path/to/export -package-db /path/to/dpkg-status '}
                    {windows && profile === 'advanced' && '-watch-file "C:\\Lab\\public-config.ini"'}
                    {linux && '-network '}
                    {profile === 'custom' &&
                      (linux
                        ? '-system-metrics -process-scope single:$APP_PID'
                        : '-process-scope single:$APP_PID')}
                  </code>
                </p>
              )}
            </>
          )}
          {(actionable || stage === 'received') && (
            <p>
              {ru
                ? 'Удалите все копии файла после регистрации, замены или отмены приглашения. Инструкции по остановке и удалению находятся выше. Удаление программ сохраняет состояние устройства и принятые события.'
                : 'Delete all grant copies after enrollment, replacement or cancellation. See the queue instructions above before removal. Uninstalling preserves device state and delivered events.'}
            </p>
          )}
          <button onClick={close}>{ru ? 'Готово' : 'Done'}</button>
        </>
      )}
    </section>
  )
}

export function ConnectedFleet({
  state,
  ru,
  admin,
  live,
  select,
  revoke,
}: {
  state: State
  ru: boolean
  admin: boolean
  live: () => void
  select: (w: string) => void
  revoke: () => void
}) {
  const [data, set] = useState<Snapshot>(),
    [error, fail] = useState(''),
    [adding, add] = useState(false),
    [pending, confirm] = useState(''),
    [search, filter] = useState(''),
    [turn, next] = useState(0)
  const [pages, move] = useState<string[]>([''])
  const cursor = pages.at(-1) || ''
  const active = state.workspace === state.fleet_workspace
  function changePage(list: string[]) {
    move(list)
    confirm('')
    set(undefined)
    filter('')
  }
  useEffect(() => {
    if (!active) return
    const c = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function sync() {
      try {
        const res = await request<Snapshot>('/fleet?limit=50' + cursor, undefined, 'GET', {}, c.signal)
        if (!c.signal.aborted) {
          set(res)
          fail('')
        }
      } catch (e) {
        if (!c.signal.aborted) {
          if (e instanceof AccessError) {
            revoke()
            return
          }
          fail(
            e instanceof APIError && e.code === 'registry_unavailable'
              ? grantMessage(e.code, ru)
              : ru
                ? 'Не удалось обновить список. Данные могут устареть. Повторяем подключение.'
                : 'Refresh failed. The list may be out of date. Retrying.',
          )
        }
      }
      if (!c.signal.aborted) timer = setTimeout(sync, 2500)
    }
    void sync()
    return () => {
      c.abort()
      clearTimeout(timer)
    }
  }, [active, turn, cursor])
  const [result, notice] = useState('')
  async function change(path: string, body: object) {
    try {
      await request('/fleet/' + path, body)
      confirm('')
      next((t) => t + 1)
      notice(ru ? 'Изменения сохранены' : 'Changes saved')
    } catch (e) {
      if (e instanceof AccessError) revoke()
      else {
        confirm('')
        next((t) => t + 1)
        notice(changeMessage(e instanceof APIError ? e.code : undefined, ru))
      }
    }
  }
  if (!active)
    return (
      <section className="fc-panel">
        <h2>{ru ? 'Управление серверами' : 'Manage connected servers'}</h2>
        <p>
          {ru
            ? 'Телеметрия отделена от текущего рабочего пространства.'
            : 'Connected devices have a separate evidence workspace.'}
        </p>
        <button className="primary" onClick={() => select(state.fleet_workspace!)}>
          {ru ? 'Открыть' : 'Open'} {state.fleet_workspace}
          <ArrowUpRight size={16} />
        </button>
      </section>
    )
  const devices = data?.devices || []
  const matched = devices.filter((d) =>
    [d.alias, d.os, d.status, d.group, ...(d.tags || [])]
      .join(' ')
      .toLowerCase()
      .includes(search.trim().toLowerCase()),
  )
  return (
    <section className="fc-root">
      <div className="fc-line">
        <div>
          <h1>{ru ? 'Серверы' : 'Fleet'}</h1>
          <div className="fc-strip">
            <ShieldCheck size={16} />
            mTLS · {data?.origin || '…'} · {state.workspace}
          </div>
        </div>
        <div className="fc-line">
          <button onClick={live}>
            {ru ? 'Мониторинг' : 'Live monitor'}
            <ArrowUpRight size={15} />
          </button>
          {admin && !adding && (
            <button className="primary" onClick={() => add(true)}>
              <Plus size={16} />
              {ru ? 'Добавить сервер' : 'Add server'}
            </button>
          )}
        </div>
      </div>
      {error && <p role="alert">{error}</p>}
      {adding && (
        <Enroll
          origin={data?.origin}
          live={live}
          ru={ru}
          close={() => {
            add(false)
            next((t) => t + 1)
          }}
          revoke={revoke}
        />
      )}
      {data && (
        <>
          {admin && !adding && data.targets && (
            <Targets targets={data.targets} ru={ru} save={(t) => void change('version', t)} />
          )}
          {(data.has_more || pages.length > 1) && (
            <div className="fc-line">
              <button disabled={pages.length === 1} onClick={() => changePage(pages.slice(0, -1))}>
                {ru ? 'Назад' : 'Previous'}
              </button>
              <span>
                {ru ? 'Страница' : 'Page'} {pages.length} ·{' '}
                {ru ? 'Показатели и фильтр для этой страницы' : 'Metrics and filter apply to this page'}
              </span>
              <button
                disabled={!data.has_more || !data.next_alias || !data.next_id}
                onClick={() =>
                  changePage([
                    ...pages,
                    '&' +
                      new URLSearchParams({ after_alias: data.next_alias!, after_id: data.next_id! }),
                  ])
                }
              >
                {ru ? 'Далее' : 'Next'}
              </button>
            </div>
          )}
          <div className="fc-metrics">
            {[
              [ru ? 'На связи' : 'Online', devices.filter((d) => d.status === 'online').length],
              [ru ? 'Нет связи' : 'Offline', devices.filter((d) => d.status === 'offline').length],
              [ru ? 'Отозвано' : 'Revoked', devices.filter((d) => d.revoked).length],
              [ru ? 'Принято записей' : 'Records received', devices.reduce((n, d) => n + d.events, 0)],
            ].map(([name, n]) => (
              <div key={name}>
                <span>{name}</span>
                <strong>{n}</strong>
              </div>
            ))}
          </div>
          <div className="fc-line">
            <h2>
              {ru ? 'Устройства' : 'Devices'} · {matched.length}
            </h2>
            <input
              type="search"
              aria-label="Filter devices"
              placeholder={ru ? 'Группа, метка или имя' : 'Group, tag or alias'}
              value={search}
              onChange={(e) => filter(e.target.value)}
            />
          </div>
          {result && <span role="status">{result}</span>}
          {!matched.length && (
            <p className="fc-panel">
              {devices.length
                ? ru
                  ? 'Совпадений нет'
                  : 'No matches'
                : ru
                  ? 'Пока нет зарегистрированных устройств.'
                  : 'No devices have enrolled yet.'}
            </p>
          )}
          {matched.map((d) => (
            <article className="fc-panel" key={d.id} data-device={d.alias}>
              <div className="fc-line">
                <h2>
                  <Server size={18} />
                  {d.alias}{' '}
                  <small>
                    {d.os} · {d.arch} · {d.profile}
                  </small>
                </h2>
                <span className={'fc-status ' + d.status}>
                  {ru ? ruStatus[d.status] || d.status : d.status}
                </span>
              </div>
              <div className="fc-line">
                <span>{[d.group, ...(d.tags || [])].filter(Boolean).join(' · ')}</span>
                <code>{d.id}</code>
              </div>
              <div className="fc-data">
                <div>
                  {ru ? 'Последняя связь' : 'Last contact'}
                  <b>{stamp(d.last_seen)}</b>
                </div>
                <div>
                  {ru ? 'Версия агента' : 'Agent version'}
                  <b>{d.version || '—'}</b>
                  {d.target_version && (
                    <small data-version={d.version_state}>
                      {d.target_version} · {ru ? ruStatus[d.version_state || ''] : d.version_state}
                    </small>
                  )}
                </div>
                <div>
                  {ru ? 'Все записи' : 'All records'}
                  <b>{d.events}</b>
                </div>
                <div>
                  {ru ? 'Оповещения' : 'Open alerts'}
                  <b>{d.alerts}</b>
                </div>
                <div
                  title={
                    ru
                      ? 'Сумма весов открытых оповещений, максимум 100'
                      : 'Sum of open alert weights capped at 100'
                  }
                >
                  {ru ? 'Риск' : 'Risk'}
                  <b>{d.risk} / 100</b>
                </div>
              </div>
              <Observation device={d} ru={ru} />
              {d.readings.length > 0 &&
                d.readings.some(
                  (r) => r.cpu_total_ticks || r.memory_total_bytes || r.disk_total_bytes,
                ) && (
                  <div className="fc-charts">
                    <Chart kind="cpu" label="CPU" rows={d.readings} />
                    <Chart kind="memory" label={ru ? 'Память' : 'Memory'} rows={d.readings} />
                    <Chart kind="disk" label={ru ? 'Диск' : 'Disk'} rows={d.readings} />
                  </div>
                )}
              <details>
                <summary>{ru ? 'Сертификат и управление' : 'Certificate and settings'}</summary>
                <p>
                  {ru ? 'Срок действия до' : 'Certificate expires'} {stamp(d.expires_at)} ·{' '}
                  {ru ? 'Проверка соединения' : 'Connection verified'} {stamp(d.verified_at)}
                </p>
                {admin && !d.revoked && (
                  <>
                    <div className="fc-fields">
                      <Labels
                        ru={ru}
                        device={d}
                        save={(group, tags) => change('update', { id: d.id, group, tags })}
                      />
                    </div>
                    <p>
                      {ru
                        ? 'Перед обновлением или удалением остановите агент и проверьте queue. Доставьте ожидающие записи командой flush до отзыва. Для обновления установите новую пару отдельно и повторите run с прежней папкой состояния. Для удаления отзовите устройство и выполните remove исходным установщиком.'
                        : 'Stop the agent and check queue. Flush pending records before revocation. To upgrade, install the new pair separately and repeat run with the same state. To uninstall, revoke the device and use remove with the original installer.'}
                    </p>
                    {pending === d.id ? (
                      <div className="fc-line">
                        <strong>
                          {ru
                            ? 'Прекратить приём от устройства навсегда?'
                            : 'Permanently reject this device?'}
                        </strong>
                        <button onClick={() => confirm('')}>{ru ? 'Отмена' : 'Cancel'}</button>
                        <button className="fc-danger" onClick={() => change('revoke', { id: d.id })}>
                          {ru ? 'Подтвердить отзыв' : 'Confirm revocation'}
                        </button>
                      </div>
                    ) : (
                      <button className="fc-danger" onClick={() => confirm(d.id)}>
                        {ru ? 'Отозвать сертификат' : 'Revoke device'}
                      </button>
                    )}
                  </>
                )}
              </details>
            </article>
          ))}
        </>
      )}
    </section>
  )
}
