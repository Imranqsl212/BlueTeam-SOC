// Only display instructions we own. A gateway may return an HTML page,
// a database diagnostic or a partial response. Never interpolate that data.
export function grantMessage(code: string | undefined, ru: boolean) {
  switch (code) {
    case 'alias_conflict':
      return ru
        ? 'Устройство с таким именем уже зарегистрировано. Найдите его в списке или выберите другое имя.'
        : 'An active device already uses this alias. Find it in Fleet or choose a different alias.'
    case 'grant_invalid':
      return ru
        ? 'Проверьте платформу, профиль и псевдоним. Укажите до 16 разных меток.'
        : 'Check the platform, profile and alias. Use up to 16 distinct tags.'
    case 'registry_unavailable':
      return ru
        ? 'Реестр устройств недоступен. Проверьте приёмник и его хранилище. Перед повтором обновите список устройств.'
        : 'The registry is unavailable. Check the receiver and its storage. Refresh Fleet before trying again.'
    case 'grant_audit_unavailable':
      return ru
        ? 'Не удалось сохранить запись аудита. Приглашение не выдано вам. Проверьте хранилище и создайте новое для того же псевдонима.'
        : 'The audit entry could not be saved. No grant was returned. Check storage, then issue a replacement for the same alias.'
    default:
      return ru
        ? 'Не удалось подтвердить выдачу. Обновите список устройств и проверьте псевдоним. Новое приглашение отменит предыдущее неиспользованное.'
        : 'Issuance was not confirmed. Refresh Fleet and check the alias. A new grant replaces the previous unused one.'
  }
}

export function labelProblem(group: string, tags: string[], ru: boolean) {
  if (tags.length > 16) return ru ? 'Укажите до 16 разных меток.' : 'Use up to 16 distinct tags.'
  const utf8 = new TextEncoder()
  if ([group, ...tags].some((value) => utf8.encode(value).length > 64 || /\p{Cc}/u.test(value)))
    return ru
      ? 'Группа и каждая метка должны занимать до 64 байт в UTF-8. Удалите управляющие символы.'
      : 'Use up to 64 UTF-8 bytes for the group and each tag. Remove control characters.'
  return ''
}

// Match the registry's strings.TrimSpace. JavaScript trim() also strips U+FEFF,
// which can be part of an existing label.
const space = /\p{White_Space}/u
function trimLabel(value: string) {
  let start = 0
  let end = value.length
  while (start < end && space.test(value[start])) start++
  while (end > start && space.test(value[end - 1])) end--
  return value.slice(start, end)
}

export function formatTags(tags: readonly string[]) {
  return tags.map((s) => (/[",]/.test(s) ? '"' + s.replaceAll('"', '""') + '"' : s)).join(', ')
}

// A single CSV row, allowing spaces outside quoted fields. Preserve the old
// plain list behavior for empty entries, repeated tags and surrounding spaces.
function parseTags(row: string) {
  const tags = new Set<string>()
  let i = 0
  while (i < row.length) {
    while (i < row.length && space.test(row[i])) i++
    let value = ''
    if (row[i] === '"') {
      i++
      while (true) {
        const end = row.indexOf('"', i)
        if (end === -1) return
        value += row.slice(i, end)
        i = end + 1
        if (row[i] !== '"') break
        value += '"'
        i++
      }
      while (i < row.length && space.test(row[i])) i++
      if (i < row.length && row[i] !== ',') return
    } else {
      const start = i
      while (i < row.length && row[i] !== ',') {
        if (row[i] === '"') return
        i++
      }
      value = row.slice(start, i)
    }
    value = trimLabel(value)
    if (value) tags.add(value)
    i++
  }
  return [...tags]
}

type LabelInput =
  | { issue: string; invalid: 'group' | 'tags'; value?: undefined }
  | { issue: ''; invalid?: undefined; value: { group: string; tags: string[] } }

export function readLabels(group: string, row: string, ru: boolean): LabelInput {
  const tags = parseTags(row)
  if (!tags)
    return {
      invalid: 'tags',
      issue: ru
        ? 'Заключите метку целиком в двойные кавычки. Для кавычки внутри метки введите две подряд.'
        : 'Enclose the whole tag in double quotes. Double any quote inside the tag.',
    }
  const value = { group: trimLabel(group), tags }
  const groupIssue = labelProblem(value.group, [], ru)
  if (groupIssue) return { issue: groupIssue, invalid: 'group' }
  const issue = labelProblem('', tags, ru)
  return issue ? { issue, invalid: 'tags' } : { value, issue: '' }
}

export type EnrollmentStage =
  | 'checking'
  | 'waiting'
  | 'enrolled'
  | 'verified'
  | 'received'
  | 'expired'
  | 'lost'
  | 'retry'
  | 'reconnecting'

type Platform = { alias: string; os: string; arch: string; profile: string }
type Registered = Platform & {
  id: string
  revoked: boolean
  verified_at: string
  status: string
  events: number
  readings: readonly unknown[]
}

export function validExpectedID(id: unknown): id is string {
  return typeof id === 'string' && /^[0-9a-f]{32}$/.test(id)
}

// The registry hashes the UTF-8 token string, including all 64 hex digits.
export async function grantDigest(token: string) {
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(token))
  return Array.from(new Uint8Array(hash), (byte) => byte.toString(16).padStart(2, '0')).join('')
}

export function canInstall(stage: EnrollmentStage) {
  return stage === 'waiting'
}

// Date.parse coerces arrays and numbers and can roll impossible dates into
// the next month. Require a complete RFC3339 timestamp from the receiver.
function fleetTime(value: unknown) {
  if (typeof value !== 'string') return NaN
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)$/.exec(value)
  if (!parts) return NaN
  const [, clock, fraction = '', zone] = parts
  const local = Date.parse(clock + 'Z')
  if (!Number.isFinite(local) || new Date(local).toISOString().slice(0, 19) !== clock) return NaN
  return Date.parse(clock + '.' + fraction.padEnd(3, '0').slice(0, 3) + zone)
}

function pendingStage(expiresAt: string, now: number) {
  const remaining = fleetTime(expiresAt) - now
  if (!Number.isFinite(remaining)) return 'lost'
  return remaining <= 0 ? 'expired' : 'waiting'
}

export type GrantSample = { at: string; started: number }
export type GrantWindow = { stage: EnrollmentStage; deadline: number }

export function pendingGrant(stage: EnrollmentStage) {
  return stage === 'checking' || stage === 'waiting' || stage === 'retry'
}

// Count the server's remaining lifetime from the start of the request so
// response delays cannot extend it. Subsequent checks can only shorten it.
export function grantWindow(
  stage: EnrollmentStage,
  expiresAt: string,
  previous: number,
  sample?: GrantSample,
  now = Date.now(),
  tick = performance.now(),
): GrantWindow {
  if (!pendingGrant(stage)) return { stage, deadline: 0 }
  const until = fleetTime(expiresAt)
  const deadline = Math.min(
    previous,
    tick + (until - now),
    sample ? sample.started + (until - fleetTime(sample.at)) : Infinity,
  )
  if (!Number.isFinite(deadline)) return { stage: 'lost', deadline: 0 }
  if (tick >= deadline) return { stage: 'expired', deadline }
  return { stage: stage === 'waiting' && !sample ? 'checking' : stage, deadline }
}

// Check at issue and again on click. Background tabs can delay the timer.
export function grantStage(
  grant: { expected_device_id: string; expires_at: string },
  token: unknown,
  now = Date.now(),
  current?: GrantWindow,
  tick = performance.now(),
): EnrollmentStage {
  if (current && !canInstall(current.stage)) return current.stage
  if (
    !validExpectedID(grant.expected_device_id) ||
    typeof token !== 'string' ||
    !/^[0-9a-f]{64}$/.test(token)
  )
    return 'lost'
  if (current && !(tick < current.deadline)) return 'expired'
  const stage = pendingStage(grant.expires_at, now)
  return !current && stage === 'waiting' ? 'checking' : stage
}

// A previous poll may have succeeded just before another administrator
// replaced this grant. Only the response to this click may allow a download.
export async function confirmGrantDownload(
  grant: { expected_device_id: string; expires_at: string },
  checks: {
    token: () => string
    current: () => GrantWindow
    update: (stage: EnrollmentStage) => void
    refresh: () => Promise<EnrollmentStage | undefined>
  },
) {
  const ready = () => {
    const current = checks.current()
    const stage = grantStage(grant, checks.token(), Date.now(), current)
    if (stage !== current.stage) checks.update(stage)
    return canInstall(stage)
  }
  if (!ready()) return false
  checks.update('checking')
  return (await checks.refresh()) === 'waiting' && ready()
}

// A replacement grant can use the same alias, platform and profile. Its
// registration must never complete this enrollment or re-enable its download.
export function enrollmentStage(
  grant: Platform & { expected_device_id: string; expires_at: string },
  knownID: string,
  page?: { devices: Registered[]; at: string; grant_pending?: boolean },
  now = Date.now(),
): EnrollmentStage {
  const expected = grant.expected_device_id
  if (!validExpectedID(expected) || (knownID && knownID !== expected)) return 'lost'
  if (!page) {
    if (knownID) return 'reconnecting'
    const pending = pendingStage(grant.expires_at, now)
    return pending === 'waiting' ? 'retry' : pending
  }
  if (!Array.isArray(page.devices)) return 'lost'
  if (page.devices.length === 0) {
    if (knownID) return 'lost'
    const stage = pendingStage(grant.expires_at, Math.max(now, fleetTime(page.at)))
    if (stage !== 'waiting') return stage
    return page.grant_pending === true ? 'waiting' : 'lost'
  }
  const d = page.devices[0]
  if (
    page.devices.length !== 1 ||
    !d ||
    d.id !== expected ||
    d.revoked !== false ||
    d.alias !== grant.alias ||
    d.os !== grant.os ||
    d.arch !== grant.arch ||
    d.profile !== grant.profile
  )
    return 'lost'
  if (Array.isArray(d.readings) && d.readings.length && d.events > 0 && d.status === 'online')
    return 'received'
  return d.verified_at ? 'verified' : 'enrolled'
}

export function changeMessage(code: string | undefined, ru: boolean) {
  switch (code) {
    case 'device_audit_unavailable':
      return ru
        ? 'Реестр уже изменён, но запись аудита не сохранена. Проверьте состояние устройства и хранилище. Отзыв остаётся в силе.'
        : 'The registry already changed, but the audit entry was not saved. Check the device and local storage. Revocation stays in effect.'
    case 'device_invalid':
      return ru
        ? 'Проверьте устройство, группу и метки. Обновите список перед повтором.'
        : 'Check the device, group and tags. Refresh Fleet before trying again.'
    case 'device_revoked':
      return ru
        ? 'Сертификат отозван. Метки изменить нельзя.'
        : 'This certificate was revoked. Labels are locked.'
    case 'registry_unavailable':
      return grantMessage(code, ru)
    default:
      return ru
        ? 'Изменение не подтверждено. Проверьте текущее состояние в списке устройств и доступное место перед повтором.'
        : 'The change was not confirmed. Check the current state in Fleet and available storage before retrying.'
  }
}

// These are independent, stored observations. Contact, receipt and device
// clocks describe different things, so never use them to infer availability.
type DeviceHistory = {
  status: string
  profile: string
  events: number
  verified_at: string
  readings: readonly { ts?: string }[]
  last_event?: string
  last_process_start?: string
}

export function deviceObservation(device: DeviceHistory, ru: boolean) {
  const valid = (s?: string) => (device.events > 0 && Number.isFinite(fleetTime(s)) ? s : undefined)
  const record = valid(device.last_event)
  const heartbeat = valid(device.readings.at(-1)?.ts)
  const started = valid(device.last_process_start)
  const verified = valid(device.verified_at)
  const kind = started
    ? 'process-start'
    : heartbeat
      ? 'heartbeat'
      : verified
        ? 'verified'
        : device.events > 0
          ? 'record'
          : device.status === 'enrolled'
            ? 'enrolled'
            : 'waiting'
  const t = (en: string, local: string) => (ru ? local : en)
  const label = {
    'process-start': t('Process start recorded', 'Получено событие запуска процесса'),
    heartbeat: t('Heartbeat received', 'Получен сигнал агента'),
    verified: t('Connection test received', 'Получена проверочная запись'),
    record: t('Record received', 'Получена запись'),
    enrolled: t(
      'Enrolled. Waiting for first delivery',
      'Устройство зарегистрировано. Ждём первую отправку',
    ),
    waiting: t('Waiting for first delivery', 'Ждём первую отправку'),
  }[kind]
  function guidance() {
    switch (device.status) {
      case 'revoked':
        return t(
          'Access revoked. Stop the agent on the device. Prior records remain available.',
          'Доступ отозван. Остановите агент на устройстве. Прежние записи сохранены.',
        )
      case 'expired':
        return t(
          'Certificate expired. Stop collection and check the renewal procedure.',
          'Срок сертификата истёк. Остановите сбор и проверьте порядок обновления.',
        )
      case 'offline':
        return t(
          'No recent contact. Check the pause setting, offline queue and private route.',
          'Связь потеряна. Проверьте паузу, очередь и доступность приёмника по частной сети.',
        )
    }
    if (started)
      return t(
        'Inspect process_start in Live monitor. Check newer records for the current state.',
        'Откройте process_start в разделе «Мониторинг». Текущее состояние проверьте по более новым записям.',
      )
    if (heartbeat) {
      if (device.profile === 'minimal')
        return t(
          'Minimal reports health without process inventory.',
          'Профиль minimal передаёт сведения о состоянии без списка процессов.',
        )
      if (device.last_process_start === undefined)
        return t(
          'Check Live monitor for process starts. This receiver omits them from the device summary.',
          'Проверьте запуски процессов в разделе «Мониторинг». Приёмник не включает их в сводку устройства.',
        )
      return t(
        'Check the selected scope. A process already visible at the first poll is process_observed.',
        'Проверьте область сбора. Процесс, видимый при первом опросе, отмечается как process_observed.',
      )
    }
    if (verified)
      return t(
        'Review the dry run and start approved collection to receive health samples.',
        'Проверьте пробный запуск. Для получения сигналов запустите разрешённый сбор.',
      )
    return t(
      'Run verify on the device and check its queue.',
      'Выполните verify на устройстве и проверьте очередь.',
    )
  }
  return { kind, label, help: guidance(), record, heartbeat, started }
}
