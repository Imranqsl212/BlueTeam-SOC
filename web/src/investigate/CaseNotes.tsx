import { useEffect, useState } from 'react'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { AccessError, request, type View, type InvestigationProps } from '../api'
import { evidenceHref } from '../operations/evidence'

type Decision = {
  version: number
  evidence_version?: number
  evidence_position?: number
  actor: string
  role: string
  at: string
  owner?: string
  disposition?: string
  note?: string
}

function DecisionEvidence({
  id,
  workspace,
  change,
}: {
  id: string
  workspace: string
  change: Decision
}) {
  const ru = useRussian()
  const [snapshot, show] = useState<View>()
  const [error, fail] = useState(false)
  const [active, toggle] = useState(false)
  useEffect(() => {
    if (!active) return
    const control = new AbortController()
    fail(false)
    request<View>(
      '/cases/' + encodeURIComponent(id) + '/replay?version=' + change.version,
      undefined,
      'GET',
      {},
      control.signal,
    )
      .then((result) => {
        if (control.signal.aborted) return
        if (result.events.some((e) => e.workspace !== workspace || !/^[0-9a-f]{64}$/.test(e.hash)))
          fail(true)
        else show(result)
      })
      .catch(() => {
        if (!control.signal.aborted) fail(true)
      })
    return () => control.abort()
  }, [id, workspace, change.version, active])
  return (
    <>
      <button
        type="button"
        aria-expanded={active}
        onClick={() => {
          show(undefined)
          toggle(!active)
        }}
      >
        {ru ? 'Доказательства v' : 'Evidence v'}
        {change.evidence_version} · {ru ? 'позиция' : 'position'} {change.evidence_position}
      </button>
      {active &&
        (error ? (
          <p role="alert">
            {ru
              ? 'Не удалось получить исходные данные. Проверьте права и повторите попытку.'
              : 'Could not retrieve the original evidence. Check access and retry.'}
          </p>
        ) : snapshot ? (
          <ul>
            {snapshot.events.map((e) => (
              <li key={e.id}>
                <a href={evidenceHref({ workspace: e.workspace, event: e.id, hash: e.hash })}>
                  {e.kind} · {e.id}
                </a>
              </li>
            ))}
          </ul>
        ) : (
          <p role="status">{ru ? 'Загружаем доказательства…' : 'Loading evidence…'}</p>
        ))}
    </>
  )
}

export function History({ id, workspace, version }: { id: string; workspace: string; version: number }) {
  const ru = useRussian()
  const [changes, set] = useState<Decision[]>()
  const [failed, fail] = useState(false)
  useEffect(() => {
    const control = new AbortController()
    request<Decision[]>(
      '/cases/' + encodeURIComponent(id) + '/history',
      undefined,
      'GET',
      {},
      control.signal,
    )
      .then((rows) => {
        if (!control.signal.aborted) set(rows)
      })
      .catch(() => {
        if (!control.signal.aborted) fail(true)
      })
    return () => control.abort()
  }, [id, version])
  return (
    <section className="inv-history" aria-label={ru ? 'История решений' : 'Decision history'}>
      <h3>{ru ? 'История решений' : 'Decision history'}</h3>
      {changes?.length && changes[0].version > 2 ? (
        <p>
          {ru
            ? `Показано до 100 сохранённых версий, начиная с v${changes[0].version}.`
            : `Showing retained revisions from v${changes[0].version}. This view includes up to 100 entries.`}
        </p>
      ) : null}
      {failed && (
        <p role="alert">
          {ru
            ? 'Не удалось получить историю решений. Обновите данные инцидента.'
            : 'Could not load decision history. Reload to retry.'}
        </p>
      )}
      {!failed && !changes && (
        <p role="status">{ru ? 'Загружаем решения команды…' : 'Reading shared decisions…'}</p>
      )}
      {changes?.length === 0 && <p>{ru ? 'Решений пока нет.' : 'No decisions yet.'}</p>}
      {changes && (changes.at(-1)?.version ?? 0) > version && (
        <p role="alert">
          {ru
            ? 'Инцидент изменён. Обновите данные перед редактированием.'
            : 'This case has changed. Reload before editing.'}
        </p>
      )}
      {changes
        ?.slice()
        .reverse()
        .map((c) => (
          <article key={c.version}>
            <strong>
              v{c.version} · {c.actor} · {ru ? roleName(c.role) : c.role}
            </strong>
            <p>
              <time dateTime={c.at}>{c.at}</time>
            </p>
            {c.owner !== undefined && (
              <p>
                {ru ? 'Ответственный' : 'Owner'} · {c.owner || (ru ? 'Не назначен' : 'Unassigned')}
              </p>
            )}
            {c.disposition !== undefined && (
              <p>
                {ru ? 'Статус' : 'Disposition'} ·{' '}
                {ru ? humanizeStatus(c.disposition, true) : c.disposition}
              </p>
            )}
            {c.note && <p>{ru ? 'Заметка сохранена' : 'Note recorded'}</p>}
            {c.evidence_version && <DecisionEvidence id={id} workspace={workspace} change={c} />}
          </article>
        ))}
    </section>
  )
}

function roleName(role: string) {
  switch (role) {
    case 'admin':
      return 'Администратор'
    case 'analyst':
      return 'Аналитик'
    case 'approver':
      return 'Согласующий'
    case 'viewer':
      return 'Наблюдатель'
    default:
      return role
  }
}

type Failure = 'save' | 'refresh' | 'access' | 'stale'
function explainError(error: Failure, ru: boolean) {
  switch (error) {
    case 'access':
      return ru
        ? 'Доступ ограничен. Проверьте пространство и роль.'
        : 'Access required. Check the workspace and role.'
    case 'stale':
      return ru
        ? 'Инцидент или доказательства изменились. Обновите данные и проверьте черновик.'
        : 'Case or evidence changed. Refresh and review the draft before saving.'
    case 'save':
      return ru
        ? 'Не удалось сохранить изменения. Проверьте данные и повторите попытку.'
        : 'Could not save this case. Review the changes and retry.'
    case 'refresh':
      return ru
        ? 'Не удалось обновить инцидент. Откройте его заново.'
        : 'Could not refresh this case. Reopen it and retry.'
  }
}

export function CaseNotes({
  current,
  update,
  refresh,
  readOnly,
  team,
  rewound,
}: Pick<InvestigationProps, 'current' | 'update' | 'refresh' | 'rewound'> & {
  readOnly: boolean
  team: boolean
}) {
  const ru = useRussian()
  const [owner, setOwner] = useState(current.owner)
  const [status, setStatus] = useState(current.disposition)
  const [note, setNote] = useState('')
  const [pending, setPending] = useState<'save' | 'refresh'>()
  const [error, setError] = useState<Failure>()
  const [notice, explain] = useState<{ version: number; kept: boolean }>()
  const [reload, retry] = useState(0)
  // Keep the in-memory draft across a rewind, but unmount the history and
  // render no decision data until the complete case is visible again.
  if (rewound)
    return (
      <p className="inv-empty">
        {ru
          ? 'Вернитесь к полному делу, чтобы прочитать заметки.'
          : 'Return to the complete case to read analyst notes.'}
      </p>
    )

  async function refreshCase() {
    if (pending) return
    setPending('refresh')
    setError(undefined)
    explain(undefined)
    try {
      const latest = await refresh()
      setOwner(latest.owner)
      setStatus(latest.disposition)
      retry((n) => n + 1)
      explain({ version: latest.version, kept: !!note })
    } catch (e) {
      setError(e instanceof AccessError ? 'access' : 'refresh')
    } finally {
      setPending(undefined)
    }
  }
  const changed = owner.trim() !== current.owner || status !== current.disposition || note.trim() !== ''
  const ownerBytes = new TextEncoder().encode(owner.trim()).length
  const noteBytes = new TextEncoder().encode(note.trim()).length
  const atLimit = (current.notes?.length ?? 0) >= 100
  const invalid = ownerBytes > 128 || noteBytes > 4096 || (atLimit && noteBytes > 0)
  async function save() {
    if (readOnly || !changed || pending || invalid) return
    explain(undefined)
    setError(undefined)
    setPending('save')
    try {
      await update({
        owner: owner.trim() === current.owner ? undefined : owner.trim(),
        disposition: status === current.disposition ? undefined : status,
        note: note.trim() || undefined,
      })
      setOwner(owner.trim())
      setNote('')
    } catch (e) {
      setError(
        e instanceof AccessError
          ? 'access'
          : e instanceof Error && /changed, reload before saving/.test(e.message)
            ? 'stale'
            : 'save',
      )
    } finally {
      setPending(undefined)
    }
  }
  return (
    <section className="inv-notes" aria-label={ru ? 'Заметки аналитика' : 'Analyst notes'}>
      {(team || error === 'stale') && (
        <div className="inv-sync">
          <div>
            <strong>
              {team ? (ru ? 'Общий инцидент' : 'Shared case') : ru ? 'Инцидент' : 'Case'} · v
              {current.version}
            </strong>
            <span>
              {readOnly
                ? ru
                  ? 'Просмотрите последние решения.'
                  : 'View the latest decisions.'
                : ru
                  ? 'При обновлении загрузятся сохранённые ответственный и статус. Черновик заметки останется.'
                  : 'Refresh resets owner and disposition. Your draft note stays.'}
            </span>
          </div>
          <button type="button" disabled={!!pending} onClick={() => void refreshCase()}>
            {pending === 'refresh'
              ? ru
                ? 'Обновляем…'
                : 'Refreshing…'
              : ru
                ? 'Обновить инцидент'
                : 'Refresh case'}
          </button>
        </div>
      )}
      {notice && (
        <p role="status">
          {ru ? 'Загружена версия v' : 'Loaded v'}
          {notice.version}.
          {notice.kept &&
            (ru ? ' Черновик заметки сохранён в форме.' : ' Your draft note is still here.')}
        </p>
      )}
      {readOnly ? (
        <p>
          {ru ? 'Только чтение · Ответственный' : 'Read only · Owner'} ·{' '}
          {current.owner || (ru ? 'Не назначен' : 'Unassigned')} ·{' '}
          {ru ? humanizeStatus(current.disposition, true) : current.disposition}
        </p>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
        >
          <div className="inv-field">
            <label htmlFor="inv-owner">{ru ? 'Ответственный' : 'Owner'}</label>
            <input
              id="inv-owner"
              value={owner}
              placeholder={ru ? 'Не назначен' : 'Unassigned'}
              disabled={!!pending}
              maxLength={128}
              aria-invalid={ownerBytes > 128}
              aria-describedby={ownerBytes > 128 ? 'inv-owner-limit' : undefined}
              onChange={(e) => setOwner(e.target.value)}
            />
          </div>
          <div className="inv-field">
            <label htmlFor="inv-status">{ru ? 'Статус' : 'Disposition'}</label>
            <select
              id="inv-status"
              value={status}
              disabled={!!pending}
              onChange={(e) => setStatus(e.target.value)}
            >
              {['open', 'investigating', 'benign', 'escalated', 'closed'].map((item) => (
                <option key={item} value={item}>
                  {humanizeStatus(item, ru)}
                </option>
              ))}
            </select>
          </div>
          <div className="inv-field">
            <label htmlFor="inv-note">{ru ? 'Заметка по инциденту' : 'Case note'}</label>
            <textarea
              id="inv-note"
              value={note}
              rows={4}
              maxLength={4096}
              aria-invalid={noteBytes > 4096 || (atLimit && noteBytes > 0)}
              aria-describedby="inv-note-limit"
              placeholder={
                ru
                  ? 'Запишите наблюдения и дальнейшие действия'
                  : 'Record your observations and next steps'
              }
              disabled={!!pending || (atLimit && !note)}
              onChange={(e) => setNote(e.target.value)}
            />
          </div>
          {ownerBytes > 128 && (
            <p className="inv-limit" id="inv-owner-limit" role="alert">
              {ru ? 'Имя ответственного превышает 128 байт.' : 'Owner exceeds 128 bytes.'} ({ownerBytes}
              /128)
            </p>
          )}
          <small className="inv-limit" id="inv-note-limit" role={noteBytes > 4096 ? 'alert' : undefined}>
            {atLimit
              ? ru
                ? 'Достигнут предел в 100 заметок.'
                : 'The case has reached 100 notes.'
              : noteBytes + ' / 4096 ' + (ru ? 'байт' : 'bytes')}
          </small>
          <button className="primary" type="submit" disabled={!changed || !!pending || invalid}>
            {pending === 'save'
              ? ru
                ? 'Сохраняем…'
                : 'Saving…'
              : ru
                ? 'Сохранить изменения'
                : 'Save changes'}
          </button>
        </form>
      )}
      {error && <p role="alert">{explainError(error, ru)}</p>}
      <h3>
        {ru ? 'Заметки аналитика' : 'Analyst notes'} · v{current.version}
      </h3>
      {!current.notes?.length && <p>{ru ? 'Заметок пока нет.' : 'No notes yet.'}</p>}
      {current.notes?.map((text, i) => (
        <p key={i}>{text}</p>
      ))}
      {team && (
        <History
          key={current.version + '-' + reload}
          id={current.id}
          workspace={current.workspace}
          version={current.version}
        />
      )}
    </section>
  )
}
