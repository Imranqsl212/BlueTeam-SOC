import { useEffect, useRef, useState } from 'react'
import { AccessError, request } from '../api'
import { eventsPath } from './model'
import { canWatch, changesPath, currentWindow, isFrozen, recentRange, type WindowHint } from './watch'
import type { Detail, Page, Query, Range } from './types'

type Result = { key: string; range: Range; data?: Page; failed?: boolean; delayed?: boolean }
type Inputs = {
  workspace: string
  detail: Detail
  minutes: number
  query: Query
  refresh: number
  revoke: () => void
}

// One serialized cycle owns the moving window and its page. A revision is
// consumed only after its page succeeds. Changing scope cancels both reads.
export function useLogPage({ workspace, detail, minutes, query, refresh, revoke }: Inputs) {
  const [result, store] = useState<Result>()
  const [hidden, hide] = useState(document.hidden)
  const selected = detail.service.id
  const key = JSON.stringify([
    workspace,
    selected,
    minutes,
    query.filters,
    query.frozen,
    query.cursors,
    !!query.focused,
  ])
  const live = !isFrozen(query)
  const watching = live && canWatch(detail)
  const latest = useRef({ detail, revoke })
  const delivered = useRef<{ key: string; range: Range } | undefined>(undefined)
  latest.current = { detail, revoke }
  const onDetail = useRef<(() => void) | undefined>(undefined)
  useEffect(() => {
    const changed = () => hide(document.hidden)
    document.addEventListener('visibilitychange', changed)
    return () => document.removeEventListener('visibilitychange', changed)
  }, [])
  // Older servers drive the list directly from the completed detail response.
  // A slow read is allowed to finish before fetching the most recent bounds.
  useEffect(() => onDetail.current?.(), [detail])
  const suspended = live && hidden
  useEffect(() => {
    if (suspended) return
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    let busy = false
    let pending = false
    let since: string | undefined
    let failures = 0
    async function read() {
      if (signal.aborted) return
      if (busy) {
        pending = true
        return
      }
      busy = true
      const start = performance.now()
      let range: Range = query.frozen || latest.current.detail
      let hint: WindowHint | undefined
      let delayed = false
      let unchanged = false
      try {
        if (watching) {
          try {
            const answer = await request<WindowHint>(
              changesPath(selected, minutes, since),
              undefined,
              'GET',
              {},
              signal,
            )
            if (!currentWindow(answer)) throw new Error('Invalid service time range')
            unchanged = since === answer.revision
            range = hint = answer
          } catch (error) {
            if (signal.aborted || error instanceof AccessError) throw error
            delayed = true
            range = recentRange(
              latest.current.detail,
              delivered.current?.key === key ? delivered.current.range : undefined,
            )
          }
        }
        if (signal.aborted) return
        const path = eventsPath(selected, query, range)
        const data = await request<Page>(path, undefined, 'GET', {}, signal)
        if (signal.aborted) return
        const from = query.filters.from || range.from
        const to = query.filters.to || range.to
        if (watching) delivered.current = { key, range: { from: range.from, to: range.to } }
        store({ key, range: { from, to }, data, delayed })
        since = hint?.revision
        failures = delayed ? failures + 1 : 0
      } catch (error) {
        if (signal.aborted) return
        if (error instanceof AccessError) {
          controller.abort()
          latest.current.revoke()
          return
        }
        failures++
        since = undefined
        store({ key, range: { from: range.from, to: range.to }, failed: true })
      } finally {
        busy = false
        if (watching && !signal.aborted) {
          // Do not let rapid batches or a broken long-poll endpoint spin.
          // A normal ten-second idle reply advances the window immediately.
          const rest = (unchanged ? 3000 : 500) - (performance.now() - start)
          const delay = failures
            ? Math.min(12000, 3000 * 2 ** Math.min(2, failures - 1))
            : Math.max(0, rest)
          timer = window.setTimeout(read, delay)
        } else if (pending && !signal.aborted) {
          pending = false
          void read()
        }
      }
    }
    if (live && !watching)
      onDetail.current = () => {
        void read()
      }
    void read()
    return () => {
      onDetail.current = undefined
      controller.abort()
      window.clearTimeout(timer)
    }
    // The key captures every immutable part of a page query. Detail refreshes
    // deliberately do not restart a pending server wait or a paused page.
  }, [key, refresh, live, watching, suspended, selected, minutes])
  return result?.key === key ? result : undefined
}
