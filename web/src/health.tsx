import { useEffect, useState } from 'react'
import { request, type State } from './api'
import type { IngestionHealth } from './operations/model'
import './health.css'

type Metrics = {
  raw_bytes: number
  database_bytes: number | null
  source_lines?: number
  last_event: string
  observed: string
  ingested: string
  lag_seconds: number | null
  kinds: { kind: string; count: number }[]
  parent: string
}
type Scope = Pick<
  State,
  | 'workspace'
  | 'team_live'
  | 'fleet_workspace'
  | 'count'
  | 'summary'
  | 'actor'
  | 'profile'
  | 'role'
  | 'local_model'
>
type Snapshot = { metrics: Metrics; ingestion: IngestionHealth; checked: number }

const number = new Intl.NumberFormat('en-US')
const maxEvents = 10_000
const maxBytes = 16 * 1024 * 1024
const demo = 'demo-third-export'

function origin(workspace: string, parent: string) {
  if (workspace === demo) return 'Synthetic demo fixture'
  if (workspace.startsWith('review-')) return 'Sanitized case bundle'
  if (workspace.startsWith('stream-')) return 'File connector'
  if (parent === demo) return 'Copy of demo fixture'
  return parent ? 'Workspace copy' : 'Local snapshot'
}

function duration(seconds: number) {
  const s = Math.floor(Math.abs(seconds))
  if (s >= 86400)
    return number.format(Math.floor(s / 86400)) + ' d ' + Math.floor((s % 86400) / 3600) + ' h'
  if (s >= 3600) return Math.floor(s / 3600) + ' h ' + Math.floor((s % 3600) / 60) + ' min'
  if (s >= 60) return Math.floor(s / 60) + ' min ' + (s % 60) + ' s'
  return s === 0 && seconds !== 0 ? '<1 s' : s + ' s'
}

export function freshness(age: number, minutes: string) {
  if (!Number.isFinite(age)) return 'Event age unavailable.'
  if (age < 0) return 'The event time is ahead of the browser clock.'
  if (!minutes) return 'Choose a limit based on your source schedule.'
  const limit = Number(minutes)
  if (!Number.isSafeInteger(limit) || limit < 1) return 'Enter a positive whole number of minutes.'
  return age > limit * 60 ? 'Stale at snapshot time.' : 'Within your limit at snapshot time.'
}

function Timestamp({ value }: { value: string }) {
  return value ? (
    <time dateTime={value}>{value.replace('T', ' ').replace('Z', ' UTC')}</time>
  ) : (
    <>Unavailable</>
  )
}

export function HealthReport({ state, metrics, ingestion, checked }: Snapshot & { state: Scope }) {
  const [limit, setLimit] = useState('')
  const { count, workspace, summary } = state
  const { raw_bytes, database_bytes, last_event, lag_seconds, kinds, parent } = metrics
  const age = (checked - Date.parse(last_event)) / 1000
  const hasTime = Number.isFinite(age)
  const lag = hasTime ? lag_seconds : null
  const future = age < 0 || (lag !== null && lag < 0)
  const rejected = summary.invalid + summary.conflicts
  const live = state.team_live || workspace === state.fleet_workspace
  const atCapacity = !live && (count >= maxEvents || raw_bytes >= maxBytes)
  return (
    <article className="health" aria-labelledby="health-heading">
      <header className="spread">
        <h2 id="health-heading">Data health</h2>
        <span>
          {state.profile === 'team' ? 'Team' : 'Lite'} ·{' '}
          {state.team_live
            ? 'Team live evidence'
            : live
              ? 'Authenticated Fleet receiver'
              : origin(workspace, parent) + ' · Offline'}
        </span>
      </header>
      {state.profile === 'team' && (
        <p>
          Signed in as <strong>{state.actor}</strong> · {state.role}. PostgreSQL stores assignments,
          decisions, notes and grants.{' '}
          {state.team_live
            ? 'The receiver journals events in PostgreSQL. Both local application instances read a shared SQLite projection. Refresh the case to see newer evidence and decisions.'
            : 'This node reads a fixed SQLite evidence snapshot. Reload to see other analysts’ changes.'}
        </p>
      )}
      {parent && <p>Activated from {parent}. Use the workspace selector to return to the original.</p>}
      {ingestion.source_lines !== undefined && ingestion.source_lines !== null && (
        <p>
          Last committed source line · {number.format(ingestion.source_lines)}. This is a durable
          checkpoint, not a claim that the source is currently connected.
        </p>
      )}
      <dl className="health-stats">
        <div>
          <dt>Latest event age</dt>
          <dd>{hasTime ? duration(age) + (age < 0 ? ' ahead' : '') : 'Unavailable'}</dd>
        </div>
        <div>
          <dt>Event to import</dt>
          <dd>{lag === null ? 'Unavailable' : (lag < 0 ? '−' : '') + duration(lag)}</dd>
        </div>
        <div>
          <dt>Workspace events</dt>
          <dd>
            {number.format(count)} {!live && <small>of {number.format(maxEvents)}</small>}
          </dd>
        </div>
        <div>
          <dt>Stored record bytes</dt>
          <dd>
            {number.format(raw_bytes)} {!live && <small>of 16 MiB</small>}
          </dd>
        </div>
      </dl>
      {hasTime ? (
        <p>
          Latest event · <Timestamp value={last_event} />. Age uses the browser clock at snapshot time.
        </p>
      ) : (
        <p>
          {count
            ? 'Latest event time unavailable.'
            : 'No stored events. Freshness and ingestion delay are unavailable.'}
        </p>
      )}
      {future && (
        <p className="health-warning">
          Event time is ahead of the browser or import clock. Check the source clock and time zone.
        </p>
      )}
      {rejected > 0 && (
        <p className="health-warning">
          Rejected rows · {number.format(rejected)}.{' '}
          {summary.invalid > 0 && 'Correct invalid records before retrying. '}
          {summary.conflicts > 0 && 'Conflicting IDs kept their first accepted records. '}
          {rejected > summary.issues.length &&
            'Only the first ' + summary.issues.length + ' issues are shown.'}
        </p>
      )}
      {atCapacity && (
        <p className="health-warning">
          Workspace limit reached. Use a new workspace for additional records.
        </p>
      )}
      <p>
        Persisted ingestion state · {ingestion.state.replaceAll('_', ' ')} · cursor{' '}
        {ingestion.cursor || 'Unavailable'} ·{' '}
        {ingestion.commit_count === null ? 'Unavailable' : number.format(ingestion.commit_count)}{' '}
        committed batches. Runtime stream connection and retries appear in Operations. External device
        queue depth, drops and disk limits remain unavailable.
      </p>
      {ingestion.last_commit && (
        <p>
          Latest committed import · <Timestamp value={ingestion.last_commit} />.
        </p>
      )}
      {hasTime && (
        <details>
          <summary>Timing and freshness check</summary>
          <dl className="health-times">
            <div>
              <dt>Observed</dt>
              <dd>
                <Timestamp value={metrics.observed} />
              </dd>
            </div>
            <div>
              <dt>Imported</dt>
              <dd>
                <Timestamp value={metrics.ingested} />
              </dd>
            </div>
            <div>
              <dt>Checked</dt>
              <dd>
                <Timestamp value={new Date(checked).toISOString()} />
              </dd>
            </div>
          </dl>
          <p>
            Observed and imported refer to the event with the latest timestamp. Observation defaults to
            import time when absent. Import delay subtracts event time from import time using whole
            seconds{lag !== null && ' (' + number.format(lag) + ' s)'}. Historical files can have long
            delays.
          </p>
          <label>
            Maximum event age in minutes
            <input
              type="number"
              min="1"
              step="1"
              inputMode="numeric"
              value={limit}
              onChange={(e) => setLimit(e.target.value)}
              aria-describedby="health-freshness"
            />
          </label>
          <p id="health-freshness" role="status">
            {freshness(age, limit)}
          </p>
        </details>
      )}
      {kinds.length > 0 && (
        <details>
          <summary>Event kinds · {kinds.length === 20 ? 'top 20' : kinds.length}</summary>
          <dl className="health-kinds">
            {kinds.map(({ kind, count }) => (
              <div key={kind}>
                <dt>
                  <code>{kind}</code>
                </dt>
                <dd>{number.format(count)}</dd>
              </div>
            ))}
          </dl>
          <p>
            Counts cover stored events in this workspace. Use Search to inspect individual hosts and
            their last recorded activity.
          </p>
        </details>
      )}
      <details>
        <summary>Storage and visibility limits</summary>
        <p>
          {database_bytes === null
            ? 'Global database size is restricted.'
            : 'SQLite uses ' +
              number.format(database_bytes) +
              ' bytes of database pages across all workspaces.'}{' '}
          Free disk space and journal sizes are unavailable.
        </p>
        {live ? (
          <p>
            Authenticated endpoint data accumulates in the selected database. Monitor free space and
            retain records according to the workspace policy. Retries with identical content share one
            record.
          </p>
        ) : (
          <>
            <p>
              Stored bytes count record data after any format conversion. Each JSONL row can use up to
              256 KiB. Exceeding either workspace limit rolls back the import. Identical retries count as
              duplicates and consume no extra event slots.
            </p>
            <p>
              File readers accept fixtures and local exports. File origin is unverified. A{' '}
              <code>collector_health</code> event is a single sample. To inspect the optional collector
              queue, run <code>soc-observe -status -queue &lt;path&gt;</code> with the local queue path.
            </p>
          </>
        )}
        <p>
          External response actions are off.{' '}
          {state.local_model
            ? 'Review can request local selection with ' + state.local_model + '.'
            : 'Model selection is unavailable for this account and workspace.'}
        </p>
      </details>
    </article>
  )
}

export function Health({ state }: { state: Scope }) {
  return <WorkspaceHealth key={state.workspace} state={state} />
}

function WorkspaceHealth({ state }: { state: Scope }) {
  const [data, set] = useState<Snapshot>()
  const [error, fail] = useState('')
  const [attempt, retry] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    Promise.all([
      request<Metrics>('/health', undefined, 'GET', {}, abort.signal),
      request<IngestionHealth>('/ingestion/health', undefined, 'GET', {}, abort.signal),
    ])
      .then(([metrics, ingestion]) => {
        if (!abort.signal.aborted) set({ metrics, ingestion, checked: Date.now() })
      })
      .catch((e) => {
        if (!abort.signal.aborted) fail(String(e))
      })
    return () => abort.abort()
  }, [attempt])
  if (error)
    return (
      <article>
        <p role="alert">Data health unavailable. {error}</p>
        <button
          type="button"
          onClick={() => {
            fail('')
            retry(attempt + 1)
          }}
        >
          Retry health check
        </button>
      </article>
    )
  if (!data) return <p role="status">Reading local metrics…</p>
  return <HealthReport state={state} {...data} />
}
