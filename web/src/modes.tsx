import { useEffect, useState } from 'react'
import { ArrowUpRight, ListChecks } from 'lucide-react'
import { request, type State, type Case } from './api'
import { useRussian } from './language'
import { label, timeLabel } from './command/labels'
import './modes.css'

type Mode = 'copilot' | 'investigate' | 'supervised'
type Triage = {
  case_id: string
  version: number
  evidence: string[]
  claim: string
  uncertainty: string
  next: string
  draft: null | {
    condition: 'alert' | 'linked'
    action: 'process_review' | 'network_review'
    plan: string[]
  }
}
type Config = {
  mode: Mode
  last: null | {
    at: string
    changed: number
    processed: number
    truncated: number
    failed: number
    stale: number
    results: Triage[]
  }
}
const descriptions = {
  copilot: [
    'Ask questions on demand in Review. Saving this mode stops automatic review and clears the last batch.',
    'Задавайте вопросы в разделе «Проверка». Сохранение этого режима останавливает автоматический разбор и удаляет результаты последнего запуска.',
  ],
  investigate: [
    'Review new and changed incidents on import. Findings and suggested checks stay in this workspace.',
    'При импорте проверяются новые и изменённые инциденты. Выводы и рекомендации остаются в этом рабочем пространстве.',
  ],
  supervised: [
    'Review new and changed incidents on import and suggest a simulation plan. Open Review to prepare and approve a draft manually.',
    'При импорте система проверяет новые и изменённые инциденты и предлагает план симуляции. В разделе «Проверка» подготовьте и подтвердите его вручную.',
  ],
}
const planSteps: Record<string, string> = {
  trigger: 'Запуск при оповещении',
  'condition:alert': 'Проверить оповещение',
  'condition:linked': 'Проверить связь DNS-запроса и создания файла',
  'enrichment:focus': 'Собрать связанные события',
  'draft:network_review': 'Предложить проверку сетевых данных',
  'draft:process_review': 'Предложить проверку разрешения на запуск процесса',
  approval: 'Получить подтверждение оператора',
  simulation: 'Выполнить симуляцию',
}
// Only local check templates have translations. Preserve new server text verbatim.
const statements = new Map([
  ['The active rule matched a process start.', 'Действующее правило сработало при запуске процесса.'],
  [
    'The matched process names a parent instance recorded earlier on this host.',
    'Для процесса указан родитель, который ранее запускался на этом устройстве.',
  ],
  [
    'A file creation records the same process instance.',
    'При создании файла указан тот же экземпляр процесса.',
  ],
  ['A DNS query records that instance.', 'DNS-запрос связан с тем же экземпляром процесса.'],
  [
    'A process match alone cannot establish compromise or file transfer.',
    'Совпадение с правилом для процесса само по себе не доказывает компрометацию или передачу файла.',
  ],
  [
    'A DNS query alone establishes neither a completed connection nor a transfer of file contents.',
    'DNS-запрос сам по себе не доказывает установление соединения или передачу содержимого файла.',
  ],
  ['Compromise remains unconfirmed.', 'Компрометация не подтверждена.'],
  [
    "Check the initiating user's authorization and compare the parent process with the approved job schedule.",
    'Проверьте права пользователя и сопоставьте родительский процесс с утверждённым расписанием заданий.',
  ],
  [
    'Check authorized network or proxy logs for a completed connection and evidence of transferred content during this interval.',
    'Проверьте доступные вам журналы сети или прокси за этот период. Ищите подтверждение соединения и передачи данных.',
  ],
])
function statement(value: string, ru: boolean) {
  if (!ru) return value
  const parts = value.split(/(?<=\.) /)
  return parts.every((s) => statements.has(s)) ? parts.map((s) => statements.get(s)).join(' ') : value
}
export function Modes({
  state,
  inspect,
}: {
  state: State
  inspect: (incident: Case, id: string) => void
}) {
  const ru = useRussian()
  const [active, set] = useState<Config>()
  const [mode, choose] = useState<Mode>('copilot')
  const [error, fail] = useState(false)
  const [reload, retry] = useState(0)
  const [busy, wait] = useState(false)
  useEffect(() => {
    let live = true
    fail(false)
    request<Config>('/automation')
      .then((c) => {
        if (live) {
          set(c)
          choose(c.mode)
        }
      })
      .catch(() => {
        if (live) fail(true)
      })
    return () => {
      live = false
    }
  }, [reload])
  const save = async (review: boolean) => {
    wait(true)
    fail(false)
    try {
      const reply = await request<Config>('/automation', { mode, review })
      set(reply)
      choose(reply.mode)
    } catch {
      fail(true)
    } finally {
      wait(false)
    }
  }
  const last = active?.last
  return (
    <article
      className="modes"
      aria-label={ru ? 'Режим локального расследования' : 'Local investigation mode'}
    >
      <div className="spread">
        <h2>
          <ListChecks size={20} /> {ru ? 'Режим расследования' : 'Investigation mode'}
        </h2>
        {active && (
          <span role="status">
            {ru ? 'Активен' : 'Active'} · {label(active.mode, ru)}
          </span>
        )}
        {((!active && !error) || busy) && (
          <span role="status">{ru ? 'Запрос выполняется…' : 'Request in progress…'}</span>
        )}
      </div>
      {active && (
        <>
          <label>
            {ru ? 'Режим рабочего пространства' : 'Mode for this workspace'}{' '}
            <select value={mode} disabled={busy} onChange={(e) => choose(e.target.value as Mode)}>
              {Object.keys(descriptions).map((k) => (
                <option key={k} value={k}>
                  {label(k, ru)}
                </option>
              ))}
            </select>
          </label>
          <p>{descriptions[mode][ru ? 1 : 0]}</p>
          <p>
            {ru
              ? 'Проверки выполняются локально по правилам. За один запуск проверяются до 10 дел и 2 000 событий. Сохраняется только последний результат. Модели и внешние действия отключены для этих проверок.'
              : 'Deterministic local checks only. Each pass covers up to 10 cases and 2,000 events. Only the latest batch is retained. No model or external action runs.'}
          </p>
          <div className="mode-actions">
            <button disabled={busy || mode === active.mode} onClick={() => save(false)}>
              {ru ? 'Сохранить режим' : 'Save mode'}
            </button>
            {mode !== 'copilot' && (
              <button
                className="primary"
                disabled={busy || !state.cases.length}
                onClick={() => save(true)}
              >
                {mode === active.mode
                  ? ru
                    ? 'Проверить текущие дела'
                    : 'Review current cases'
                  : ru
                    ? 'Сохранить и проверить дела'
                    : 'Save and review current cases'}
              </button>
            )}
          </div>
        </>
      )}
      {error && (
        <p role="alert">
          {ru
            ? 'Не удалось обновить режим. Проверьте доступ и повторите запрос.'
            : 'Could not update the mode. Check access and try again.'}{' '}
          <button onClick={() => retry(reload + 1)}>{ru ? 'Обновить' : 'Reload mode'}</button>
        </p>
      )}
      {last && (
        <section aria-label={ru ? 'Результаты проверки' : 'Latest batch'}>
          <h3>
            {ru ? 'Последняя проверка' : 'Last review'} · {timeLabel(last.at, ru)}
          </h3>
          <p>
            {ru ? (
              <>
                Всего {last.changed} · проверено {last.processed} · пропущено из-за лимита{' '}
                {last.truncated} · ошибок {last.failed} · устарело {last.stale}
              </>
            ) : (
              <>
                {last.changed} in scope · {last.processed} reviewed · {last.truncated} skipped by limits
                · {last.failed} failed · {last.stale} out of date
              </>
            )}
          </p>
          {last.results.map((item) => {
            const c = state.cases.find((x) => x.id === item.case_id && x.version === item.version)
            if (!c || !item.evidence.every((id) => c.event_ids.includes(id)))
              return (
                <p key={item.case_id}>
                  {ru
                    ? 'Дело изменилось. Обновите рабочее пространство для просмотра новых событий.'
                    : 'Case changed. Reload the workspace to inspect the new evidence.'}
                </p>
              )
            return (
              <details key={item.case_id}>
                <summary>
                  {c.host} · {c.id.slice(0, 12)} ·{' '}
                  {item.draft
                    ? ru
                      ? 'Предложенный план'
                      : 'Suggested plan'
                    : ru
                      ? 'Выводы'
                      : 'Findings'}
                </summary>
                <p>{statement(item.claim, ru)}</p>
                <div className="mode-actions">
                  {item.evidence.map((id) => (
                    <button key={id} onClick={() => inspect(c, id)}>
                      {id}
                      <ArrowUpRight size={13} />
                    </button>
                  ))}
                </div>
                <p>{statement(item.uncertainty, ru)}</p>
                <p>
                  <strong>{ru ? 'Следующая проверка' : 'Next check'}</strong> ·{' '}
                  {statement(item.next, ru)}
                </p>
                {item.draft && (
                  <>
                    <strong>
                      {item.draft.action === 'network_review'
                        ? ru
                          ? 'Проверить сетевые данные'
                          : 'Check network evidence'
                        : ru
                          ? 'Проверить разрешение на запуск процесса'
                          : 'Check process authorization'}
                    </strong>
                    <ol>
                      {item.draft.plan.map((n) => (
                        <li key={n}>
                          {ru && Object.hasOwn(planSteps, n)
                            ? planSteps[n]
                            : n.replaceAll('_', ' ').replace(':', ' · ')}
                        </li>
                      ))}
                    </ol>
                    <p>
                      {ru
                        ? 'Откройте событие по ссылке и выберите «Проверка», чтобы подготовить симуляцию.'
                        : 'Open a cited event, then choose Review to prepare a simulation.'}
                    </p>
                  </>
                )}
              </details>
            )
          })}
        </section>
      )}
    </article>
  )
}
