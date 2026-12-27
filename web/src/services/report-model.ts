import type { Report, ReportDelivery } from './protection'
import { validEdge } from './edge.ts'

export function reportScope(
  report: Report,
  workspace: string,
  service: string,
  environment: string,
  caseID: string,
) {
  if (report.edge !== undefined && !validEdge(report)) return false
  const receipts = report.deliveries || []
  const total = report.delivery_total
  if (
    !Array.isArray(receipts) ||
    !Array.isArray(report.history || []) ||
    !(report.history || []).every((row) => !!row) ||
    !receipts.every((row) => !!row)
  )
    return false
  if (
    total !== undefined &&
    (!Number.isSafeInteger(total) || total < 0 || Math.min(total, 100) !== receipts.length)
  )
    return false
  return (
    report.workspace === workspace &&
    report.service === service &&
    report.environment === environment &&
    (caseID
      ? report.incident?.id === caseID &&
        (report.history || []).every((entry) => entry.case_id === caseID) &&
        (report.deliveries || []).every((entry) => entry.case_id === caseID) &&
        (!report.operation || report.operation.case_id === caseID)
      : !report.incident)
  )
}

const translations: Record<string, string> = {
  period:
    'Трафик подсчитан за выбранный период. Состояние источников и дел указано на момент создания отчёта.',
  edge_import:
    'Решения Cloudflare подсчитаны по сохранённым записям импорта за период для всего сервиса. У одного запроса бывает несколько решений. Полнота наблюдения и итоговый ответ HTTP неизвестны.',
  local_check:
    'Локальная проверка показывает состояние приложения на его сервере. Она не подтверждает доступность сервера и сервиса извне.',
  case_scope: 'Показатели относятся ко всему сервису. Хронология охватывает срок жизни выбранного дела.',
  sample:
    'Достигнут лимит в 12 000 записей HTTP. Подсчёт запросов и сопоставление записей могут быть неполными.',
  training: 'В выборку входят учебные записи. Они не подтверждают реальный инцидент в сервисе.',
  uncertain: 'Некоторые записи нельзя однозначно связать с запросом. Точное число запросов неизвестно.',
  coverage: 'Наблюдение неполное. По отсутствию записей нельзя судить о доступности сервиса.',
  delivery_sample:
    'Показаны последние 100 подходящих квитанций. Более ранние записи ищите в журнале доставки.',
  history:
    'Для хронологии и доставки выбрано до 100 последних записей каждого вида. Приём каналом и подтверждение человеком учитываются раздельно.',
  effect:
    'У последней зафиксированной меры свой интервал измерения. При создании отчёта состояние шлюза заново не проверялось.',
  effect_pending: 'Пока недостаточно сопоставимых данных для оценки результата меры.',
  evidence: 'При оценке была доступна только часть связанных записей.',
  identity: 'Имя ответственного и текст заметок доступны только в деле.',
}

// Only pair a limitation with a localized message when the server provided
// a complete parallel list. The downloaded object keeps its original wording.
export function reportNotes(report: Pick<Report, 'limitations' | 'limitation_codes'>, ru: boolean) {
  const { limitations = [], limitation_codes: codes } = report
  const paired = codes?.length === limitations.length
  return limitations.map((text, i) => {
    const code = paired ? codes?.[i] || '' : ''
    const localized = ru && Object.hasOwn(translations, code)
    const warning = [
      'coverage',
      'uncertain',
      'delivery_sample',
      'sample',
      'training',
      'effect_pending',
      'evidence',
    ].includes(code)
    return { text: localized ? translations[code] : text, localized, warning }
  })
}

export function deliverySummary(items: ReportDelivery[]) {
  const accepted = items.filter((d) => d.status === 'accepted' && !!d.accepted_at)
  return {
    total: items.length,
    accepted: accepted.length,
    acknowledged: accepted.filter((d) => !!d.acknowledged_at).length,
    failed: items.filter((d) => d.status === 'failed').length,
  }
}

// The report contains only these fixed phrases from analystChange.
// Free text remains in the case, including when the vocabulary changes.
export function analystSummary(reason: string, ru: boolean) {
  const phrases: Record<string, string> = {
    'Assignment changed.': 'Изменено назначение ответственного.',
    'Disposition set to open.': 'Дело открыто.',
    'Disposition set to investigating.': 'Начато расследование.',
    'Disposition set to escalated.': 'Дело передано выше.',
    'Disposition set to closed.': 'Дело закрыто.',
    'Disposition set to benign.': 'Событие признано безопасным.',
    'Note added.': 'Добавлена заметка. Текст остаётся в деле.',
  }
  const pieces = (reason || '').split(/(?<=\.) /)
  if (!pieces.every((s) => Object.hasOwn(phrases, s)))
    return ru ? 'Подробности доступны в деле.' : 'Open the case for details.'
  return ru ? pieces.map((s) => phrases[s]).join(' ') : reason
}
