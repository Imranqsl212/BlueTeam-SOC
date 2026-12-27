import { ArrowRight, Download } from 'lucide-react'
import { useRussian } from '../language'
import { stamp, translate, type Text } from './model'
import { statusLabel } from './protection-view'
import { hasWork, orderedServices, type Shift, type ShiftRow, type ShiftQueue } from './shift'
import type { HandoffRead } from './shift-read'

type Jump = (service: string, id?: string) => void
type Props = {
  read: HandoffRead
  jump: Jump
  download: (report: Shift) => void
}

function readiness(value: ShiftRow['readiness'], t: Text) {
  const states: Record<ShiftRow['readiness'], string> = {
    '': t('No local check', 'Нет локальной проверки'),
    waiting: t('Waiting for a check', 'Ожидает проверки'),
    up: t('Local check passed', 'Локальная проверка пройдена'),
    down: t('Local check failed', 'Локальная проверка не пройдена'),
    paused: t('Local check paused', 'Локальная проверка на паузе'),
    revoked: t('Local check revoked', 'Локальная проверка отозвана'),
    unknown: t('Local readiness unknown', 'Локальная готовность неизвестна'),
  }
  return states[value]
}

function Counts({ queue, t }: { queue: ShiftQueue; t: Text }) {
  return (
    <div className="svc-shift-counts">
      <dl className="svc-facts">
        <div>
          <dt>{t('Pending notifications', 'Ожидают отправки')}</dt>
          <dd>{queue.pending}</dd>
        </div>
        <div>
          <dt>{t('Failed deliveries', 'Ошибки доставки')}</dt>
          <dd data-tone={queue.failed ? 'medium' : undefined}>{queue.failed}</dd>
        </div>
        <div>
          <dt>{t('Awaiting acknowledgement', 'Ждут подтверждения человеком')}</dt>
          <dd>{queue.unacknowledged}</dd>
        </div>
      </dl>
      <p>
        <strong>{t('During the period', 'За период')}</strong> · {t('Opened', 'Создано')} {queue.opened}
        {' · '}
        {t('Corrected', 'Уточнений')} {queue.corrected}
        {' · '}
        {t('Recoveries', 'Восстановлений')} {queue.recovered}
      </p>
    </div>
  )
}

function cases(queue: ShiftQueue, t: Text) {
  return (
    <span className="svc-shift-cases">
      {t('Open cases', 'Открытые дела')} {queue.open}
      {' · '}
      <strong data-tone={queue.high ? 'high' : undefined}>
        {t('High severity', 'Высокая важность')} {queue.high}
      </strong>
      {' · '}
      {t('Unassigned', 'Без назначения')} {queue.unassigned}
    </span>
  )
}

function ServiceRow({ row, jump }: { row: ShiftRow; jump: Jump }) {
  const t = translate(useRussian())
  const { service, environment, latest, training } = row
  const trainingWork = hasWork(training) || latest?.training
  const first = (queue: ShiftQueue, example = false) => {
    const id = queue.first_case_id
    const label = example
      ? t('Open training case', 'Открыть учебное дело')
      : t('Open first incident', 'Открыть первое дело')
    return (
      id && (
        <button
          type="button"
          aria-label={label + ' · ' + service}
          data-case-entry={id}
          className={!example && queue.high ? 'primary' : undefined}
          onClick={() => jump(service, id)}
        >
          {label} <ArrowRight size={15} />
        </button>
      )
    )
  }
  return (
    <article className="svc-stack svc-source svc-shift-row" aria-label={service + ' · ' + environment}>
      <div className="svc-spread">
        <div>
          <h3>
            {service} · {environment}
          </h3>
          <small>
            {row.owner_set
              ? t('Service owner listed', 'Есть ответственный за сервис')
              : t('No service owner listed', 'Ответственный за сервис не указан')}
          </small>
        </div>
        <div className="svc-actions">
          {first(row.cases)}
          <button
            type="button"
            onClick={() => jump(service)}
            aria-label={t('View service', 'К сервису') + ' · ' + service}
          >
            {t('View service', 'К сервису')}
          </button>
        </div>
      </div>
      {cases(row.cases, t)}
      <p>
        <span data-tone={row.readiness === 'down' || row.readiness === 'unknown' ? 'medium' : undefined}>
          {readiness(row.readiness, t)}
        </span>
        {row.checked_at && (
          <>
            {' '}
            · <time dateTime={row.checked_at}>{stamp(row.checked_at)}</time>
          </>
        )}
        <small data-tone={row.responding_readers < row.live_readers ? 'medium' : undefined}>
          {row.live_readers
            ? t('Responding live readers', 'Отвечают потоковые источники') +
              ' · ' +
              row.responding_readers +
              ' / ' +
              row.live_readers
            : t('No live log readers', 'Нет потоковых источников журналов')}
        </small>
      </p>
      <Counts queue={row.cases} t={t} />
      {latest && (
        <p>
          <strong>
            {latest.training && t('Training · ', 'Учебный пример · ')}
            {t('Latest recorded proposal', 'Последнее предложение в журнале')}
          </strong>
          {' · '}
          {statusLabel(latest.status, t)}
          <small>
            {t('Proposed', 'Предложено')} · {stamp(latest.created_at)} · <code>{latest.case_id}</code>
          </small>
        </p>
      )}
      {trainingWork && (
        <details className="svc-shift-training">
          <summary>
            {t('Training cases', 'Учебные дела')} · {t('Open', 'Открыто')} {training.open}
          </summary>
          <div className="svc-stack">
            {cases(training, t)}
            <Counts queue={training} t={t} />
            {training.open > 0 && <div className="svc-actions">{first(training, true)}</div>}
          </div>
        </details>
      )}
    </article>
  )
}

export function Handoff({ read, jump, download }: Props) {
  const t = translate(useRussian())
  const { report, loading, regenerate } = read
  if (loading)
    return <p role="status">{t('Preparing workspace handoff…', 'Подготовка сводки для смены…')}</p>
  if (!report)
    return (
      <p role="alert">
        {t(
          'The handoff could not be verified against the current workspace and service list. Check the environment and refresh the catalog.',
          'Не удалось сверить сводку с пространством и списком сервисов. Проверьте среду и обновите каталог.',
        )}{' '}
        <button type="button" onClick={regenerate}>
          {t('Regenerate', 'Сформировать заново')}
        </button>
      </p>
    )
  const rows = orderedServices(report)
  // Only abbreviate a range on the UTC day printed on the line above.
  const day = report.generated_at.slice(0, 10)
  const sameDay = report.from.startsWith(day) && report.to.startsWith(day)
  const period = sameDay
    ? stamp(report.from, true) + '–' + stamp(report.to, true) + ' UTC'
    : stamp(report.from) + ' – ' + stamp(report.to)
  return (
    <div className="svc-stack svc-handoff">
      <div className="svc-shift-head">
        <div>
          <h3>
            {report.workspace} · {report.environment || t('All environments', 'Все среды')}
          </h3>
          <p>
            {t('Snapshot', 'Снимок')} ·{' '}
            <time dateTime={report.generated_at} title={report.generated_at}>
              {stamp(report.generated_at)}
            </time>
          </p>
          <p>
            {t('Changes during', 'Изменения за период')} · {period}
          </p>
        </div>
        <div>
          <p>
            {t(
              'Service and case IDs without names or domains.',
              'В сводке ID дел и сервисов без имён и доменов.',
            )}
          </p>
          <div className="svc-actions">
            <button
              type="button"
              className={rows[0]?.cases.high ? undefined : 'primary'}
              onClick={() => download(report)}
            >
              <Download size={15} />
              {t('Download handoff JSON', 'Скачать сводку JSON')}
            </button>
            <button type="button" onClick={regenerate}>
              {t('Regenerate', 'Сформировать заново')}
            </button>
          </div>
        </div>
      </div>
      <details>
        <summary>{t('How to read the handoff', 'Как читать сводку')}</summary>
        <p>
          {t('Exact interval', 'Точный интервал')} ·{' '}
          <code>
            [{report.from}, {report.to}]
          </code>
        </p>
        <p>
          {t(
            'The handoff omits names, domains, notes and receiver details.',
            'В сводке скрыты имена, домены, заметки и сведения о получателях.',
          )}
        </p>
        <p>
          {t(
            'Open cases and pending work reflect the snapshot time. Only openings, corrections and recoveries use the selected period. Training is shown separately.',
            'Открытые дела и незавершённые задачи указаны на момент снимка. За выбранный период показаны только открытия, уточнения и восстановления. Учебные дела вынесены отдельно.',
          )}
        </p>
        <p>
          {t(
            'Services with more high-severity open cases appear first, then those with more open cases. The first incident follows the service queue. High-severity and unassigned cases can overlap.',
            'Сначала сервисы с наибольшим числом открытых дел высокой важности, далее по числу открытых дел. Первое дело выбрано из очереди сервиса. Дело высокой важности может быть без назначения.',
          )}
        </p>
        <p>
          {t(
            'Notification counts cover retained incident and recovery messages. A receiver can accept a message before a person acknowledges it. Tests are excluded.',
            'Счётчики охватывают сохранённые сообщения об инцидентах и восстановлении. Приём каналом и подтверждение человеком учитываются отдельно. Тесты исключены.',
          )}
        </p>
        <p>
          {t(
            'Responding readers include quiet ones. Paused readers remain in the total. A local check describes one application on its host. The latest proposal is a journal entry. Preparing this handoff does not query the gateway.',
            'В числе отвечающих источников есть источники без новых записей. Приостановленные остаются в общем числе. Локальная проверка касается одного приложения на его узле. Последнее предложение взято из журнала. При создании сводки шлюз не опрашивается.',
          )}
        </p>
      </details>
      {rows.length ? (
        rows.map((row) => <ServiceRow key={row.service} row={row} jump={jump} />)
      ) : (
        <p>{t('No services in this environment.', 'В этой среде нет сервисов.')}</p>
      )}
    </div>
  )
}
