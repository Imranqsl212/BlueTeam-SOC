import { useLayoutEffect, useRef } from 'react'
import { useRussian } from '../language'
import { translate } from './model'
import { sourceLimit } from './source-connect'
import { SourceRow, type SourceListProps } from './sources'

export function SourceList(props: SourceListProps) {
  const t = translate(useRussian())
  const sources = props.service.sources || []
  const current = sources.filter((s) => s.status !== 'revoked')
  const retired = sources.filter((s) => s.status === 'revoked')
  const history = useRef<HTMLDetailsElement>(null)
  const pending = useRef<{ id: string; button: HTMLButtonElement | null } | undefined>(undefined)
  // A catalog read can observe the write before the POST response arrives.
  // Remember the gesture now. Reveal only once the catalog confirms it.
  function followRevoke(id: string, button: HTMLButtonElement | null) {
    const gesture = { id, button }
    pending.current = gesture
    return () => {
      if (pending.current === gesture) pending.current = undefined
    }
  }
  useLayoutEffect(() => {
    const move = pending.current
    const details = history.current
    if (!move || !details) return
    const row = Array.from(details.querySelectorAll('article')).find(
      (el) => el.getAttribute('aria-label') === move.id,
    )
    const label = row?.querySelector<HTMLElement>('[data-status="revoked"]')
    if (!label) return
    pending.current = undefined
    details.open = true
    const active = document.activeElement
    if (active !== document.body && active !== move.button) return
    label.focus({ preventScroll: true })
    row?.scrollIntoView({ block: 'start' })
  }, [sources])
  return (
    <>
      <div className="svc-spread">
        <strong>
          {t('Current sources', 'Действующие источники')} · {current.length}
        </strong>
        <small>
          {t('Source IDs used', 'Занято ID источников')} · {sources.length} / {sourceLimit}
        </small>
      </div>
      {sources.length >= sourceLimit && (
        <p className="svc-warn">
          {t(
            'All 32 IDs for this service are in use. Revocation does not free a slot.',
            'Все 32 ID сервиса заняты. Отзыв не освобождает место.',
          )}
        </p>
      )}
      {current.length ? (
        current.map((source) => (
          <SourceRow key={source.id} {...props} source={source} followRevoke={followRevoke} />
        ))
      ) : (
        <p>
          {retired.length
            ? t(
                'All sources are revoked. Open the list below to review retained records.',
                'Все источники отозваны. Раскройте список ниже для просмотра сохранённых записей.',
              )
            : t(
                'No sources yet. Connect a reader or import a reviewed file.',
                'Источников ещё нет. Подключите поток или импортируйте проверенный файл.',
              )}
        </p>
      )}
      {!!retired.length && (
        <details ref={history} className="svc-retired">
          <summary>
            {t('Revoked sources', 'Отозванные источники')} · {retired.length}
          </summary>
          <div className="svc-stack">
            <p>
              {t(
                'These sources no longer accept records. Their IDs count towards the limit of 32. You can read remaining records within the retention period. If the journal is empty, check its dates.',
                'Эти источники больше не принимают записи. Их ID учитываются в лимите 32. Сохранённые записи доступны в пределах срока хранения. Если журнал пуст, проверьте даты.',
              )}
            </p>
            {retired.map((source) => (
              <SourceRow key={source.id} {...props} source={source} />
            ))}
          </div>
        </details>
      )}
    </>
  )
}
