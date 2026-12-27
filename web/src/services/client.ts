import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { AccessError, APIError, request } from '../api'
import type { Text } from './model'
import { browserTime, checkLifetime } from './snapshot-time'

// Record receipt independently of server time so a view with expiring health
// observations can account for time spent in the browser, even across tabs.
export type Receipt = { wall: number; tick: number }
type Read<T> = {
  key: string
  path: string
  data?: T
  failed?: boolean
  status?: number
  received?: Receipt
}

// A refresh never overlaps its predecessor. Changing scope hides the previous
// response during render, before React has run any cleanup effects.
export function useRead<T>(
  path: string,
  revoke: () => void,
  refresh: number | string,
  interval: number | ((value: T | undefined) => number) = 0,
  identity = path,
) {
  const [result, setResult] = useState<Read<T>>()
  const latest = useRef(revoke)
  latest.current = revoke
  const currentPath = useRef(path)
  currentPath.current = path
  const enabled = !!path
  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    async function read() {
      const address = currentPath.current
      const fallback = typeof interval === 'number' ? interval : interval(undefined)
      let delay = fallback
      try {
        const data = await request<T>(address, undefined, 'GET', {}, signal)
        if (signal.aborted) return
        if (typeof interval === 'function') delay = interval(data)
        setResult({
          key: identity,
          path: address,
          data,
          received: browserTime(),
        })
      } catch (error) {
        if (signal.aborted) return
        if (error instanceof AccessError) {
          controller.abort()
          latest.current()
          return
        }
        setResult((old) => ({
          key: identity,
          path: address,
          data: old?.key === identity ? old.data : undefined,
          failed: true,
          status: error instanceof APIError ? error.status : undefined,
        }))
      }
      if (delay && !signal.aborted) {
        // A shorter follow-up may have been scheduled while visible. If
        // the user left this tab meanwhile, keep the background cadence.
        const early = delay < fallback && !document.hidden
        timer = window.setTimeout(
          () => {
            if (signal.aborted) return
            if (early && document.hidden) timer = window.setTimeout(read, 15000)
            else void read()
          },
          document.hidden ? 15000 : delay,
        )
      }
    }
    void read()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [enabled, refresh, interval, identity])
  return result?.key === identity && path ? result : undefined
}

// Writes are single user gestures. A timeout may follow a committed write.
// Always refresh for reconciliation and never retry in the background.
export function useAction(revoke: () => void, refresh: () => void) {
  const pending = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [issue, setIssue] = useState<{ code: string; status?: number }>()
  useEffect(() => () => pending.current?.abort(), [])
  async function run<T>(work: (signal: AbortSignal) => Promise<T>, done?: (value: T) => void) {
    if (pending.current) return
    const controller = new AbortController()
    const { signal } = controller
    pending.current = controller
    setBusy(true)
    setIssue(undefined)
    try {
      const response = await work(signal)
      if (!signal.aborted) done?.(response)
    } catch (error) {
      if (signal.aborted) return
      if (error instanceof AccessError) {
        controller.abort()
        revoke()
        return
      }
      setIssue(
        error instanceof APIError
          ? { code: error.code || 'unknown', status: error.status }
          : { code: 'unknown' },
      )
    } finally {
      pending.current = null
      if (!signal.aborted) {
        setBusy(false)
        refresh()
      }
    }
  }
  return { run, busy, error: issue?.code || '', status: issue?.status, clear: () => setIssue(undefined) }
}

export function post<T>(path: string, body: unknown, signal: AbortSignal) {
  return request<T>(path, body, 'POST', {}, signal)
}

export function failure(t: Text) {
  return t(
    'Blue SOC could not confirm the result. Check the refreshed state before trying again.',
    'Не удалось подтвердить результат. Проверьте обновлённое состояние перед повтором.',
  )
}

export function useExpired(lifetime?: number, received?: Receipt) {
  const [expired, mark] = useState<Receipt>()
  useLayoutEffect(() => {
    if (!lifetime || !received) return
    let timer: number | undefined
    const review = () => {
      window.clearTimeout(timer)
      const left = checkLifetime(lifetime, received, browserTime())
      if (left === 0) mark(received)
      else timer = window.setTimeout(review, left)
    }
    review()
    document.addEventListener('visibilitychange', review)
    window.addEventListener('pageshow', review)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', review)
      window.removeEventListener('pageshow', review)
    }
  }, [received, lifetime])
  return lifetime !== undefined && (!received || lifetime <= 0 || expired === received)
}
