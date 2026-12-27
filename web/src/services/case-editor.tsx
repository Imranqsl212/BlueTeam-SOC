import { useId, useLayoutEffect, useRef, useState } from 'react'
import { Pencil, RotateCcw } from 'lucide-react'
import { AccessError, api, request, type Case, type State } from '../api'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import {
  beginEdit,
  currentCase,
  dispositions,
  editable,
  isClosed,
  matchesCase,
  prepareEdit,
  recordedEdit,
  reviewDraft,
  sameSession,
  type CaseDraft,
} from './case-edit'
import type { useAction } from './client'
import { translate } from './model'
import type { Incident } from './types'

type Props = {
  state: State
  service: string
  issue: Incident
  action: ReturnType<typeof useAction>
  disabled: boolean
  update: (fresh: State, selected: Case) => void
}

export function CaseEditor({ state, service, issue, action, disabled, update }: Props) {
  const ru = useRussian()
  const t = translate(ru)
  const trigger = useRef<HTMLButtonElement>(null)
  const status = useRef<HTMLParagraphElement>(null)
  const ownerField = useRef<HTMLInputElement>(null)
  const landing = useRef<'trigger' | 'owner' | undefined>(undefined)
  const heading = useId(),
    noteHelp = useId(),
    ownerHelp = useId()
  const [draft, edit] = useState<CaseDraft>()
  const [receipt, saved] = useState<number>()
  const [review, mark] = useState<'kept' | 'found' | 'reset'>()
  const [reading, setReading] = useState(false)
  const file = issue.case
  const closed = isClosed(file)
  const stale = !!draft && (!matchesCase(draft.base, file) || action.status === 409)
  const unresolved = !!action.error
  const busy = disabled || action.busy
  const blocked = busy || stale || unresolved
  const fields = draft && prepareEdit(draft)
  const waiting = !!receipt && file.version < receipt
  const allowed = editable(state, service, issue)
  useLayoutEffect(() => {
    if (busy || waiting || !allowed) return
    if (draft && (stale || unresolved)) {
      if (document.activeElement === document.body) status.current?.focus()
      return
    }
    if (landing.current === 'trigger') trigger.current?.focus()
    if (landing.current === 'owner') ownerField.current?.focus()
    landing.current = undefined
  }, [allowed, busy, stale, unresolved, receipt, draft, waiting, review])

  if (!allowed) return null
  function start(reopen: boolean) {
    if (busy || waiting || draft) return
    mark(undefined)
    saved(undefined)
    action.clear()
    edit(beginEdit(file, reopen))
  }
  function cancel() {
    if (busy) return
    edit(undefined)
    landing.current = 'trigger'
    action.clear()
    mark(undefined)
  }
  function change(fields: Partial<Pick<CaseDraft, 'owner' | 'disposition' | 'note'>>) {
    if (!draft || blocked) return
    mark(undefined)
    edit({ ...draft, ...fields })
  }
  async function load(signal: AbortSignal, base: Case) {
    const fresh = await request<State>('/state', undefined, 'GET', {}, signal)
    if (!sameSession(state, fresh)) throw new AccessError()
    const selected = currentCase(fresh, base)
    if (!selected || selected.version < file.version) throw new Error('Case projection unavailable')
    return { fresh, selected }
  }
  function checkAgain() {
    if (!draft || busy) return
    setReading(true)
    void action.run(
      async (signal) => {
        const next = await load(signal, draft.base)
        const checked = reviewDraft(draft, next.selected)
        if (!checked) throw new Error('Case scope changed')
        return { ...next, checked }
      },
      ({ checked, fresh, selected }) => {
        landing.current = 'owner'
        update(fresh, selected)
        edit(checked.draft)
        mark(checked.present ? 'found' : checked.draft.note ? 'kept' : 'reset')
      },
    )
  }
  function save() {
    if (blocked || !draft || !fields?.patch || !allowed) return
    const patch = fields.patch
    setReading(false)
    mark(undefined)
    void action.run(
      async (signal) => {
        const result = await api.patch(file.id, draft.base.version, patch)
        signal.throwIfAborted()
        if (!recordedEdit(draft.base, patch, result)) throw new Error('Unconfirmed case update')
        return { ...(await load(signal, result)), version: result.version }
      },
      ({ fresh, selected, version }) => {
        landing.current = 'trigger'
        edit(undefined)
        saved(version)
        update(fresh, selected)
      },
    )
  }
  const editLabel = t('Edit case', 'Изменить дело')
  return (
    <div className="svc-case-editor svc-stack">
      <div className="svc-actions">
        <button
          type="button"
          ref={trigger}
          aria-expanded={!!draft}
          disabled={busy || waiting}
          onClick={() => (draft ? cancel() : start(false))}
        >
          <Pencil size={14} />
          {draft ? t('Cancel editing', 'Отменить редактирование') : editLabel}
        </button>
        {!draft && closed && (
          <button type="button" disabled={busy || waiting} onClick={() => start(true)}>
            <RotateCcw size={14} />
            {t('Reopen case', 'Открыть снова')}
          </button>
        )}
        {waiting ? (
          <p role="status">{t('Loading saved revision…', 'Загружаем сохранённую версию…')}</p>
        ) : (
          receipt && (
            <p role="status" data-tone="ok">
              {t('Case saved', 'Дело сохранено')} · v{receipt}{' '}
              {file.version > receipt
                ? t('A newer revision is now visible.', 'Показана более поздняя версия.')
                : null}
            </p>
          )
        )}
      </div>
      {draft && fields && (
        <form
          className="svc-stack svc-notice"
          aria-labelledby={heading}
          autoComplete="off"
          onSubmit={(event) => {
            event.preventDefault()
            save()
          }}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault()
              event.stopPropagation()
              cancel()
            }
          }}
        >
          <div className="svc-spread">
            <h3 id={heading}>{editLabel}</h3>
            <span>v{draft.base.version}</span>
          </div>
          <p>
            {t(
              'Use a team alias. Keep credentials and personal details out of notes.',
              'Используйте псевдоним команды. Не записывайте пароли или личные данные.',
            )}
          </p>
          <div className="svc-fields">
            <label>
              {t('Owner', 'Ответственный')}
              <input
                ref={ownerField}
                autoFocus
                value={draft.owner}
                disabled={blocked}
                maxLength={128}
                placeholder={t('Unassigned', 'Не назначен')}
                onChange={(e) => change({ owner: e.target.value })}
                aria-invalid={fields.invalidOwner}
                aria-describedby={fields.invalidOwner ? ownerHelp : undefined}
              />
            </label>
            <label>
              {t('Disposition', 'Статус дела')}
              <select
                value={draft.disposition}
                disabled={blocked}
                onChange={(e) => change({ disposition: e.target.value })}
              >
                {dispositions.map((value) => (
                  <option key={value} value={value}>
                    {humanizeStatus(value, ru)}
                  </option>
                ))}
              </select>
            </label>
          </div>
          {fields.invalidOwner && (
            <p id={ownerHelp} role="alert">
              {t('Use up to 128 bytes without null characters.', 'До 128 байт без нулевых символов.')}
            </p>
          )}
          {draft.disposition !== draft.base.disposition && (
            <p>
              {t(
                'This changes the analyst’s decision. The detected signal, recorded recovery and gateway policy remain unchanged.',
                'Изменится решение аналитика. Оценка сигнала, факт восстановления и политика шлюза сохранятся.',
              )}
            </p>
          )}
          <label>
            {t('Case note', 'Заметка по делу')}
            <textarea
              value={draft.note}
              rows={3}
              maxLength={4096}
              disabled={blocked || (fields.full && !draft.note)}
              aria-invalid={fields.invalidNote}
              aria-describedby={noteHelp}
              onChange={(e) => change({ note: e.target.value })}
            />
          </label>
          <small id={noteHelp} role={fields.invalidNote ? 'alert' : undefined}>
            {fields.full
              ? t('This case already has 100 notes.', 'В деле уже 100 заметок.')
              : fields.noteBytes +
                ' / 4096 ' +
                t('bytes', 'байт') +
                (fields.invalidNote
                  ? t(
                      '. Shorten the note and remove null characters.',
                      '. Сократите заметку и уберите нулевые символы.',
                    )
                  : '')}
          </small>
          {review && (
            <p role="status">
              {t('Current owner and decision loaded.', 'Ответственный и статус обновлены.')}{' '}
              {review === 'found'
                ? t(
                    'The same note was already added. The draft was cleared.',
                    'Такая заметка уже добавлена. Черновик очищен.',
                  )
                : review === 'kept'
                  ? t(
                      'Review your draft note before saving.',
                      'Перед сохранением проверьте черновик заметки.',
                    )
                  : null}
            </p>
          )}
          {action.busy ? (
            <p role="status">
              {reading
                ? t('Checking current case…', 'Проверяем дело…')
                : t('Saving case…', 'Сохраняем дело…')}
            </p>
          ) : (
            (stale || unresolved) && (
              <p ref={status} role="alert" tabIndex={-1}>
                {reading && unresolved
                  ? t(
                      'The latest case could not be verified.',
                      'Не удалось проверить текущее состояние дела.',
                    )
                  : unresolved && action.status !== 409
                    ? t(
                        'Save not confirmed. No automatic retry.',
                        'Сохранение не подтверждено. Автоматического повтора не будет.',
                      )
                    : t('The case changed.', 'Дело изменено.')}{' '}
                {t(
                  'Reload to review the latest owner and decision. Your draft note stays unless it is already recorded.',
                  'Загрузите актуальные назначение и статус. Черновик заметки сохранится, если такой записи ещё нет.',
                )}
              </p>
            )
          )}
          <div className="svc-actions">
            <button type="button" disabled={busy} onClick={cancel}>
              {t('Cancel', 'Отмена')}
            </button>
            {stale || unresolved ? (
              <button type="button" disabled={busy} onClick={checkAgain}>
                {t('Review latest case', 'Обновить дело')}
              </button>
            ) : (
              <button type="submit" className="primary" disabled={blocked || !fields.patch}>
                {t('Save case', 'Сохранить дело')}
              </button>
            )}
          </div>
        </form>
      )}
    </div>
  )
}
