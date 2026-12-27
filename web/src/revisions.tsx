import { useEffect, useState } from 'react'
import { request, type State, type Case } from './api'
type Revision = { digest: string; stamp: string; rule: string }
type Comparison = {
  blocked?: boolean
  snapshot: string
  digest: string
  active: string[]
  candidate: string[]
  stream_snapshot?: string
  through?: number
}
export function Revisions({ state, done }: { state: State; done: (w: string) => void }) {
  const [items, set] = useState<Revision[]>([]),
    [text, edit] = useState(state.rule_b)
  const [minutes, setMinutes] = useState(state.minutes)
  const [result, display] = useState<Comparison>(),
    [err, error] = useState(''),
    [busy, wait] = useState(false)
  const history = () =>
    request<Revision[]>('/revisions')
      .then(set)
      .catch((e) => error(String(e)))
  useEffect(() => {
    void history()
  }, [])
  const change = (value: string) => {
    display(undefined)
    edit(value)
    error('')
  }
  async function run(activate: boolean, stream = false) {
    wait(true)
    error('')
    try {
      const reply = await request<Comparison & { workspace?: string }>(
        '/revisions',
        {
          rule: text,
          minutes,
          activate,
          ...(stream ? { stream: true } : {}),
          snapshot: stream ? result?.stream_snapshot : result?.snapshot || '',
        },
        'POST',
        { 'If-Match': result?.digest || '' },
      )
      if (reply.workspace) done(reply.workspace)
      else {
        display(reply)
        void history()
      }
    } catch (e) {
      error(String(e))
      display(undefined)
    } finally {
      wait(false)
    }
  }
  return (
    <article className="manager">
      <h2>Detection revisions</h2>
      <p>
        Preview a rule on all {state.count} events. Activating a copy duplicates this workspace’s
        telemetry and original records into a new workspace. Cases are recalculated there. Return to{' '}
        {state.workspace} to restore this view.
      </p>
      {state.workspace.startsWith('stream-') && (
        <p>
          A copy leaves the file stream unchanged. To switch future batches, preview a different revision
          of the same rule with the current grouping interval. To roll back, preview and switch to the
          previous revision.
        </p>
      )}
      <label>
        Recent revisions{' '}
        <select
          disabled={busy}
          value={items.find((i) => i.rule === text)?.digest || ''}
          onChange={(e) => change(items.find((i) => i.digest === e.target.value)?.rule || text)}
        >
          <option disabled value="">
            Edited rule
          </option>
          {items.map((i) => (
            <option key={i.digest} value={i.digest}>
              {i.rule === state.rule_a ? 'Active · ' : ''}
              {i.digest.slice(0, 12)} · {i.stamp.slice(0, 19)} UTC
            </option>
          ))}
        </select>
      </label>
      <p>
        <label>
          Grouping interval{' '}
          <select
            disabled={busy}
            value={minutes}
            onChange={(e) => {
              setMinutes(Number(e.target.value))
              display(undefined)
              error('')
            }}
          >
            <option value={1}>1 minute</option>
            <option value={5}>5 minutes</option>
          </select>
        </label>{' '}
        Fixed UTC windows. Select the active revision to change only the grouping interval. Portable
        cases reopen with five-minute windows.
      </p>
      <textarea
        disabled={busy}
        aria-label="Workspace rule"
        spellCheck={false}
        rows={13}
        value={text}
        onChange={(e) => change(e.target.value)}
      />
      <button disabled={busy} onClick={() => run(false)}>
        Preview workspace
      </button>
      {err && <p role="alert">{err}</p>}
      {result && (
        <div>
          <p>
            Active · {result.active.length} matches. Candidate · {result.candidate.length} matches.
          </p>
          <p>
            Current grouping · {state.minutes} min. Proposed grouping · {minutes} min.
          </p>
          <details>
            <summary>Inspect matching IDs</summary>
            <pre>
              Active · {result.active.join(', ')}
              {'\n'}Candidate · {result.candidate.join(', ')}
            </pre>
          </details>
          {result.blocked && (
            <p role="alert">
              Saved examples fail or coverage is incomplete. Review this draft in Compare rules.
            </p>
          )}
          {!state.can_create && <p>Only a global administrator can activate a copy.</p>}
          {state.can_create && (text !== state.rule_a || minutes !== state.minutes) && (
            <button className="primary" disabled={busy || result.blocked} onClick={() => run(true)}>
              Activate in a new workspace
            </button>
          )}
          {state.can_create && result.stream_snapshot && (
            <section>
              <p>
                {state.source} has committed through line {result.through}. The next batch starts a new
                group of cases. Earlier cases keep their evidence and rule.
              </p>
              <button disabled={busy || result.blocked} onClick={() => run(true, true)}>
                Switch rule for future batches
              </button>
            </section>
          )}
        </div>
      )}
    </article>
  )
}
export function Handoff({ current }: { current: Case }) {
  const [err, error] = useState('')
  async function download() {
    try {
      const report = await request<unknown>('/cases/' + current.id + '/handoff')
      const a = document.createElement('a')
      a.href = URL.createObjectURL(
        new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }),
      )
      a.download = current.id + '-private.json'
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
    } catch (e) {
      error(String(e))
    }
  }
  return (
    <article>
      <h2>Analyst handoff</h2>
      <p>
        {current.id.slice(0, 12)} · Includes private names, notes, decisions, timeline and evidence
        hashes. Use Tests for sanitized export.
      </p>
      <button onClick={download}>Download private report</button>
      {err && <p role="alert">{err}</p>}
    </article>
  )
}
