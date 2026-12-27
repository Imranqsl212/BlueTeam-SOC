import { useId, useRef } from 'react'
import { ArrowRight, List } from 'lucide-react'
import { useRussian } from '../language'
import { allCases } from './case-page'
import { Incidents } from './case-list'
import { translate } from './model'
import { relatedCases } from './related'
import type { Detail, Query, Related } from './types'

type Props = {
  workspace: string
  detail: Detail
  query: Query
  setQuery: (q: Query) => void
  related?: Related
  inspect: (id: string) => void
  revoke: () => void
  refresh: number
  retry: () => void
}

// Keep paging inside the paused event context. Never replace the incident
// queue's independent filter, the log filter or its original UTC bounds.
export function RelatedIncidents({ query, setQuery, related, ...props }: Props) {
  const t = translate(useRussian())
  const { workspace, detail, inspect } = props
  const event = query.focused || ''
  const toggle = useRef<HTMLButtonElement>(null)
  const region = useId()
  const refs = relatedCases(related, detail.cases, workspace, detail.service.id, event)
  if (!refs)
    return (
      <p role="alert">
        {t('Case links could not be verified.', 'Не удалось проверить связи с делами.')}{' '}
        <button type="button" onClick={props.retry}>
          {t('Retry', 'Повторить')}
        </button>
      </p>
    )
  if (!refs.total)
    return related ? (
      <small>
        {t(
          'No current incident cites this record. Refresh services to check again.',
          'Сейчас ни один инцидент не ссылается на эту запись. Обновите сервисы для повторной проверки.',
        )}
      </small>
    ) : null
  if (refs.total === 1) {
    const id = refs.case_ids[0]
    return (
      <div className="svc-actions">
        <button type="button" data-case-entry={id} onClick={() => inspect(id)}>
          {t('Open incident', 'Открыть инцидент')}
          <ArrowRight size={15} />
        </button>
      </div>
    )
  }
  const expanded = !!query.related
  const close = () => {
    setQuery({ ...query, related: undefined })
    toggle.current?.focus({ preventScroll: true })
    toggle.current?.scrollIntoView({ block: 'nearest' })
  }
  return (
    <div
      className="svc-stack"
      onKeyDown={(e) => {
        if (expanded && e.key === 'Escape' && !e.defaultPrevented) {
          e.preventDefault()
          e.stopPropagation()
          close()
        }
      }}
    >
      <div className="svc-actions">
        <button
          type="button"
          ref={toggle}
          aria-controls={region}
          aria-expanded={expanded}
          onClick={() => (expanded ? close() : setQuery({ ...query, related: allCases }))}
        >
          <List size={15} />
          {expanded
            ? t('Hide related incidents', 'Скрыть связанные инциденты')
            : t('Related incidents', 'Связанные инциденты')}{' '}
          · {refs.total}
        </button>
      </div>
      <div id={region} hidden={!expanded}>
        {expanded && (
          <Incidents
            {...props}
            event={event}
            query={query.related}
            move={(value) => setQuery({ ...query, related: value })}
          />
        )}
      </div>
    </div>
  )
}
