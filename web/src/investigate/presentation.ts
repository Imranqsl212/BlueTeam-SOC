import type { EventRecord, View } from '../api'
import { visibleSnapshot } from '../replay/model.ts'

const names = new Map(
  Object.entries({
    process_start: 'Запуск процесса',
    process_observed: 'Процесс в исходном списке',
    process_exit: 'Завершение процесса',
    file_create: 'Создание файла',
    file_integrity_observation: 'Исходное состояние файла',
    file_integrity_change: 'Изменение файла',
    file_integrity_error: 'Ошибка проверки файла',
    dns_query: 'DNS-запрос',
    network_connection: 'Сетевое соединение',
    network_alert: 'Сетевое оповещение',
    service_change: 'Изменение службы',
    security_event: 'Событие безопасности',
    software_inventory: 'Список программ',
    cloud_management: 'Операция в облаке',
    endpoint_registration: 'Регистрация устройства',
    connection_test: 'Проверка связи',
    endpoint_health: 'Состояние устройства',
    login: 'Вход в систему',
  }),
)

export function kindName(kind: string, ru: boolean) {
  return (ru && names.get(kind)) || kind.replaceAll('_', ' ')
}

export function file(v: unknown) {
  return typeof v === 'string' ? v.split(/[\\/]/).at(-1) : undefined
}

export function label(e: EventRecord, ru = false) {
  const x = e.attrs
  if (e.kind === 'process_start' || e.kind === 'process_exit' || e.kind === 'process_observed') {
    const name =
      e.product === 'bluesoc-endpoint' && typeof x.name === 'string' && x.name !== '<unavailable>'
        ? x.name
        : ''
    return file(x.Image) || name || e.proc || kindName(e.kind, ru)
  }
  if (e.kind === 'file_create' || e.kind.startsWith('file_integrity_'))
    return file(x.path) || kindName(e.kind, ru)
  if (e.kind === 'dns_query' && typeof x.domain === 'string') return x.domain
  if (e.kind === 'login') {
    const result = typeof x.result === 'string' ? x.result : ''
    const translated = ru && (result === 'success' ? 'успешно' : result === 'failure' ? 'отказ' : '')
    return (ru ? 'Вход' : 'Login') + (result ? ' · ' + (translated || result) : '')
  }
  return kindName(e.kind, ru)
}

export function countLabel(n: number, kind: 'event' | 'alert', ru: boolean) {
  if (!ru) return n + ' ' + kind + (n === 1 ? '' : 's')
  const forms =
    kind === 'alert'
      ? ['срабатывание', 'срабатывания', 'срабатываний']
      : ['событие', 'события', 'событий']
  const i = n % 100 >= 11 && n % 100 <= 14 ? 2 : n % 10 === 1 ? 0 : n % 10 >= 2 && n % 10 <= 4 ? 1 : 2
  return n + ' ' + forms[i]
}

// A refreshed snapshot can supersede a previous selection. Never expose a
// reason or a conclusion before every cited record is present in this view.
export function visibleView(view: View, workspace: string): View {
  return visibleSnapshot({ ...view, events: view.events.filter((e) => e.workspace === workspace) })
}

// Translate the small, deterministic graph grammar only when all of its
// evidence resolves. Event labels and arbitrary source text stay untouched.
export function findingText(view: View, ru: boolean) {
  const nodes = new Map(view.nodes.map((n) => [n.event_id, n]))
  const links = new Map(view.edges.map((e) => [e.to, e.from]))
  return (f: View['findings'][number]) => {
    if (!ru) return f.claim
    const cited = f.event_ids.map((id) => nodes.get(id))
    if (cited.some((n) => !n)) return f.claim
    const parent = cited[1]?.kind === 'process_start' ? cited.shift() : undefined
    const process = cited.shift()
    if (
      process?.kind !== 'process_start' ||
      (parent && (parent.kind !== 'process_start' || links.get(process.id) !== parent.id))
    )
      return f.claim
    let text = parent
      ? 'В событии запуска «' + process.label + '» указан родительский процесс «' + parent.label + '».'
      : 'Зарегистрирован запуск «' + process.label + '».'
    for (const n of cited) {
      if (!n || links.get(n.id) !== process.id) return f.claim
      if (n.kind === 'file_create')
        text += ' Создание файла «' + n.label + '» связано с тем же экземпляром процесса.'
      else if (n.kind === 'dns_query')
        text +=
          ' DNS-запрос к «' +
          n.label +
          '» связан с тем же экземпляром процесса. Установление соединения и передача файла не подтверждены. Проверьте доступные сетевые журналы или журналы прокси.'
      else return f.claim
    }
    return text
  }
}
