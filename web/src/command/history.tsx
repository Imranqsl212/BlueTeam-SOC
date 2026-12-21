import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AccessError, request, type Case, type Preview, type View } from '../api'
import {
  citations,
  evidenceDiff,
  previousRevisions,
  related,
  revisionDiff,
  type Feature,
} from './comparison'
import './history.css'

type Props = {
  current: Case
  cases: Case[]
  select: (id: string) => void
  busy: boolean
  ru: boolean
  onAccessRevoked?: () => void
  candidate?: string
}

type Controls = Pick<Props, 'ru' | 'busy' | 'onAccessRevoked'>

function CompareAction<T>({
  label,
  load,
  children,
  ru,
  busy,
  onAccessRevoked,
}: Controls & {
  label: string
  load: (signal: AbortSignal) => Promise<T | null>
  children: (result: T) => ReactNode
}) {
  const pending = useRef<AbortController | null>(null)
  const [loading, setLoading] = useState(false)
  const [result, setResult] = useState<T | null>(null)
  const [failed, fail] = useState(false)
  useEffect(() => () => pending.current?.abort(), [])
  async function run() {
    if (pending.current || busy) return
    const attempt = new AbortController()
    pending.current = attempt
    setLoading(true)
    setResult(null)
    fail(false)
    try {
      const next = await load(attempt.signal)
      if (attempt.signal.aborted) return
      if (next === null) fail(true)
      else setResult(next)
    } catch (e) {
      if (attempt.signal.aborted) return
      attempt.abort()
      fail(true)
      if (e instanceof AccessError) onAccessRevoked?.()
    } finally {
      if (pending.current === attempt) {
        pending.current = null
        setLoading(false)
      }
    }
  }
  return (
    <>
      <button type="button" disabled={busy || loading} onClick={() => void run()}>
        {label}
      </button>
      {loading && <span role="status">{ru ? 'Сверяем данные…' : 'Checking evidence…'}</span>}
      {failed && (
        <p role="alert">
          {ru
            ? 'Сравнение недоступно. Обновите дело и проверьте доступ.'
            : 'Comparison unavailable. Refresh the case and check access.'}
        </p>
      )}
      {result !== null && children(result)}
    </>
  )
}

function References({ title, ids }: { title: string; ids: string[] }) {
  return ids.length ? (
    <details>
      <summary>
        {title} · {ids.length}
      </summary>
      <code>{ids.join(' · ')}</code>
    </details>
  ) : (
    <span>{title} · 0</span>
  )
}

function Facts({ title, items, ru }: { title: string; items: Feature[]; ru: boolean }) {
  const [start, page] = useState(0)
  const size = 12
  if (!items.length) return <span>{title} · 0</span>
  return (
    <details>
      <summary>
        {title} · {items.length}
      </summary>
      <ul key={start} tabIndex={0} aria-label={title}>
        {items.slice(start, start + size).map((f, i) => (
          <li key={i}>
            <small>
              {f.product} · {f.kind} · {f.field}
            </small>
            {f.field !== 'kind' && <code>{JSON.stringify(f.value)}</code>}
            {f.prior.length > 0 && <References title={ru ? 'Ранее' : 'Earlier'} ids={f.prior} />}
            {f.current.length > 0 && <References title={ru ? 'Сейчас' : 'Current'} ids={f.current} />}
          </li>
        ))}
      </ul>
      {items.length > size && (
        <div className="ai-nav">
          <button type="button" disabled={!start} onClick={() => page(start - size)}>
            {ru ? 'Назад' : 'Previous'}
          </button>
          <small role="status">
            {start + 1}–{Math.min(start + size, items.length)} / {items.length}
          </small>
          <button
            type="button"
            disabled={start + size >= items.length}
            onClick={() => page(start + size)}
          >
            {ru ? 'Далее' : 'Next'}
          </button>
        </div>
      )}
    </details>
  )
}

function resolution(c: Case, ru: boolean) {
  switch (c.disposition) {
    case 'benign':
      return ru ? 'Безопасно' : 'Benign'
    case 'open':
      return ru ? 'Открыто' : 'Open'
    case 'closed':
      return ru ? 'Закрыто' : 'Closed'
    case 'escalated':
      return ru ? 'Передано выше' : 'Escalated'
    case 'investigating':
      return ru ? 'Расследуется' : 'Investigating'
    default:
      return c.disposition
  }
}

function HistoricalPair({
  current,
  prior,
  select,
  ...controls
}: Controls & Pick<Props, 'current' | 'select'> & { prior: Case }) {
  const { ru, busy } = controls
  const priorIDs = [...citations(prior)]
  const currentIDs = [...citations(current)]
  const revision = (c: Case) => c.alerts[0].rule_digest ?? c.alerts[0].revision
  const changed = revision(current) !== revision(prior)
  async function load(signal: AbortSignal) {
    const replay = (incident: Case) =>
      request<View>(
        '/cases/' + encodeURIComponent(incident.id) + '/replay',
        undefined,
        'GET',
        {},
        signal,
      )
    const [now, then] = await Promise.all([replay(current), replay(prior)])
    return evidenceDiff(current, prior, now, then)
  }
  return (
    <>
      {changed && (
        <p className="ai-history-warning">
          {ru
            ? 'Версии различаются. Изменились и входные события, поэтому причины отличий нужно проверять на одних и тех же данных.'
            : 'These windows use different revisions and events. Test both rules on the same evidence to isolate the effect of a rule change.'}
        </p>
      )}
      <table aria-label={ru ? 'Сопоставление дел' : 'Case comparison'}>
        <thead>
          <tr>
            <th scope="col">{ru ? 'Данные' : 'Measure'}</th>
            <th scope="col">{ru ? 'Ранее' : 'Earlier'}</th>
            <th scope="col">{ru ? 'Сейчас' : 'Current'}</th>
          </tr>
        </thead>
        <tbody>
          {[
            [
              ru ? 'Версия правила' : 'Rule revision',
              revision(prior).slice(0, 12),
              revision(current).slice(0, 12),
            ],
            [ru ? 'Оповещения' : 'Alerts', prior.alerts.length, current.alerts.length],
            [ru ? 'Связанные события' : 'Cited events', priorIDs.length, currentIDs.length],
            [
              ru ? 'Другие события' : 'Other events',
              prior.event_ids.length - priorIDs.length,
              current.event_ids.length - currentIDs.length,
            ],
            [ru ? 'Решение' : 'Decision', resolution(prior, ru), resolution(current, ru)],
          ].map(([metric, before, after]) => (
            <tr key={metric}>
              <th scope="row">{metric}</th>
              <td>{before}</td>
              <td>{after}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <References title={ru ? 'Прежние события' : 'Prior citations'} ids={priorIDs} />
      <References title={ru ? 'Текущие события' : 'Current citations'} ids={currentIDs} />
      {prior.notes?.length > 0 && (
        <details>
          <summary>
            {ru ? 'Заметки по прошлому делу' : 'Prior case notes'} · {prior.notes.length}
          </summary>
          <ul tabIndex={0} aria-label={ru ? 'Заметки по прошлому делу' : 'Prior case notes'}>
            {prior.notes.map((note, i) => (
              <li key={i}>{note}</li>
            ))}
          </ul>
        </details>
      )}
      <button type="button" disabled={busy} onClick={() => select(prior.id)}>
        {ru ? 'Открыть прошлое дело' : 'Open earlier case'}
      </button>
      <CompareAction
        {...controls}
        label={ru ? 'Сравнить поля событий' : 'Compare evidence fields'}
        load={load}
      >
        {(diff) => (
          <div className="ai-history-diff">
            <p>
              {ru
                ? 'Сравниваем типы и отдельные поля событий из оповещений. Совпадение требует одинакового продукта, типа, поля и значения.'
                : 'Only cited events contribute. Matches require the same product, event kind, field and value.'}
            </p>
            <Facts title={ru ? 'Совпадают' : 'In both'} items={diff.shared} ru={ru} />
            <Facts title={ru ? 'Только ранее' : 'Earlier only'} items={diff.previousOnly} ru={ru} />
            <Facts title={ru ? 'Только сейчас' : 'Current only'} items={diff.currentOnly} ru={ru} />
          </div>
        )}
      </CompareAction>
    </>
  )
}

function History({ current, cases, select, candidate, ...controls }: Props) {
  const { ru, busy } = controls
  const same = related(current, cases)
  const changed = previousRevisions(current, cases)
  const [selection, choose] = useState('')
  const prior = [...same, ...changed].find((item) => item.id === selection) ?? same[0] ?? changed[0]
  const benign = same.filter((item) => item.disposition === 'benign').length
  const time = (c: Case) => new Date(c.start).toISOString().slice(0, 19).replace('T', ' ') + ' UTC'
  const option = (c: Case) => (
    <option key={c.id} value={c.id}>
      {time(c)} · {c.alerts[0].revision} · {resolution(c, ru)}
    </option>
  )
  return (
    <details className="ai-case-history" lang={ru ? 'ru' : 'en'}>
      <summary>
        {ru ? 'Сравнить с прошлыми делами' : 'Compare previous cases'} · {same.length + changed.length}
      </summary>
      <div className="ai-history-body">
        {prior ? (
          <>
            <p>
              {ru
                ? 'Совпадают пространство, источник, узел и правило. Показано до пяти прошлых дел в каждой группе.'
                : 'Same workspace, source, host and rule. Up to five prior cases per group.'}
              {current.user
                ? ru
                  ? ' Учётная запись совпадает.'
                  : ' Both cases identify the same account.'
                : ru
                  ? ' В обоих делах учётная запись неизвестна.'
                  : ' Neither case identifies an account.'}
            </p>
            <code>
              {current.workspace} · {current.source} · {current.host} ·{' '}
              {current.user || (ru ? 'пользователь не указан' : 'user unspecified')} ·{' '}
              {current.alerts[0].rule_id}
            </code>
            {current.source === 'authenticated-endpoint' && (
              <small>
                {ru ? 'Одна регистрация устройства' : 'Same enrollment'} ·{' '}
                {current.alerts[0].event_id.split(':')[0]}
              </small>
            )}
            <label>
              {ru ? 'Предыдущее окно' : 'Earlier window'}
              <select value={prior.id} disabled={busy} onChange={(e) => choose(e.target.value)}>
                {same.length > 0 && (
                  <optgroup label={ru ? 'Та же версия' : 'Same revision'}>{same.map(option)}</optgroup>
                )}
                {changed.length > 0 && (
                  <optgroup label={ru ? 'Другие версии' : 'Other revisions'}>
                    {changed.map(option)}
                  </optgroup>
                )}
              </select>
            </label>
            <small>
              {ru ? 'Текущее окно' : 'Current window'} · {time(current)}
            </small>
            {same.length > 0 && (
              <p>
                <strong>{ru ? 'Проверка ложных срабатываний' : 'False-positive review'}</strong>
                {ru
                  ? ` Среди показанных дел той же версии безопасными признаны ${benign} из ${same.length}. Сверьте заметки и события перед решением по текущему делу.`
                  : ` Analysts marked ${benign} of ${same.length} displayed same-revision cases benign. Check notes and evidence before classifying this case.`}
              </p>
            )}
            <HistoricalPair
              {...controls}
              key={JSON.stringify([prior.id, prior.version])}
              current={current}
              prior={prior}
              select={select}
            />
          </>
        ) : (
          <p>
            {ru
              ? 'Более ранних дел с тем же источником, узлом, пользователем и правилом нет.'
              : 'No earlier cases match this source, asset, user and rule.'}
          </p>
        )}
        {candidate && current.alerts[0]?.revision === 'A' && (
          <CompareAction
            {...controls}
            label={ru ? 'Проверить версии A и B на этом деле' : 'Compare A and B on this case'}
            load={async (signal) =>
              revisionDiff(
                current,
                await request<Preview>(
                  '/preview',
                  { case_id: current.id, rule: candidate },
                  'POST',
                  {},
                  signal,
                ),
              )
            }
          >
            {(diff) => (
              <div className="ai-history-diff">
                <p>
                  {ru
                    ? 'Предпросмотр на одном наборе событий. Активное правило сохранено без изменений.'
                    : 'Same evidence snapshot. The active rule is unchanged.'}
                </p>
                <small>
                  A · {diff.before.slice(0, 12)} · B · {diff.after.slice(0, 12)}
                </small>
                <References title={ru ? 'Перестали совпадать' : 'Removed'} ids={diff.removed} />
                <References title={ru ? 'По-прежнему совпадают' : 'Retained'} ids={diff.retained} />
                <References title={ru ? 'Новые совпадения' : 'Added'} ids={diff.added} />
                {!!diff.changedFields.length && (
                  <small>
                    {ru ? 'Изменились условия по полям' : 'Changed predicate fields'} ·{' '}
                    {diff.changedFields.join(', ')}
                  </small>
                )}
              </div>
            )}
          </CompareAction>
        )}
      </div>
    </details>
  )
}

export function CaseHistory(props: Props) {
  const { current, candidate } = props
  return (
    <History
      key={JSON.stringify([current.workspace, current.id, current.version, candidate])}
      {...props}
    />
  )
}
