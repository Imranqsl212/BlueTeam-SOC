import { useEffect, useState } from 'react'
import {
  ChevronDown,
  ChevronUp,
  History,
  RefreshCw,
  ScanSearch,
  ShieldCheck,
  UsersRound,
} from 'lucide-react'
import { request, type State } from './api'
import './team.css'

type Member = { actor: string; role: string; policy: string; revision: string }
type Entry = {
  id: string
  at: string
  operator: string
  db_user?: string
  action: string
  actor?: string
  old_role?: string
  new_role?: string
  reason?: string
  cutoff?: string
  keep_days?: number
  keep_latest?: number
  removed?: number
  digest?: string
}
type Page = { entries: Entry[]; next: string }
type Plan = {
  cutoff: string
  digest: string
  eligible: number
  more: boolean
  keep_days: number
  keep_latest: number
  removed: number
  applied: boolean
}
type IntegrityFinding = {
  kind: string
  actor?: string
  workspace?: string
  grant_role?: string
  audit_role?: string
  audit_id?: string
  detail: string
}
type IntegrityReport = {
  schema_version: number
  completeness: string
  grant_count: number
  journal_count: number
  findings: IntegrityFinding[]
}
const utc = (s: string) => new Date(s).toISOString().slice(0, 19).replace('T', ' ') + ' UTC'
const errorText = (e: unknown) =>
  e instanceof Error ? e.message : 'The request could not be completed.'

function Access({ actor }: { actor: string }) {
  const [members, show] = useState<Member[]>()
  const [selected, select] = useState<{ target: Member; revoke: boolean }>()
  const [reason, explain] = useState('')
  const [notice, report] = useState('')
  const [error, fail] = useState('')
  const [pending, wait] = useState(false)
  const [serial, refresh] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    show(undefined)
    fail('')
    request<Member[]>('/team/grants', undefined, 'GET', {}, abort.signal)
      .then((list) => {
        if (!abort.signal.aborted) show(list)
      })
      .catch((err) => {
        if (!abort.signal.aborted) fail(errorText(err))
      })
    return () => abort.abort()
  }, [serial])
  function pick(target: Member, revoke: boolean) {
    select({ target, revoke })
    explain('')
    report('')
    fail('')
  }
  async function save() {
    if (!selected || pending) return
    const { target, revoke } = selected
    wait(true)
    fail('')
    try {
      const next = await request<Member>('/team/grants', {
        actor: target.actor,
        role: revoke ? 'revoked' : target.policy,
        reason: reason.trim(),
        revision: target.revision,
      })
      show((rows) => rows?.map((m) => (m.actor === next.actor ? next : m)))
      report(
        revoke
          ? 'Access revoked for ' + next.actor + '.'
          : 'Access granted to ' + next.actor + ' as ' + next.role + '.',
      )
      select(undefined)
      explain('')
    } catch (e) {
      fail(errorText(e))
    } finally {
      wait(false)
    }
  }
  return (
    <div>
      <div className="team-line">
        <p>Access requires matching roles in the startup policy and PostgreSQL.</p>
        <button
          disabled={pending}
          onClick={() => {
            select(undefined)
            explain('')
            report('')
            refresh((n) => n + 1)
          }}
        >
          <RefreshCw size={14} />
          Refresh access
        </button>
      </div>
      {!members && !error && <p role="status">Reading workspace grants…</p>}
      {members && (
        <div className="team-scroll">
          <table aria-label="Workspace access">
            <thead>
              <tr>
                <th>Account</th>
                <th>Policy</th>
                <th>PostgreSQL</th>
                <th>Access</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {members.map((m) => {
                const active = m.role !== '' && m.role === m.policy
                return (
                  <tr key={m.actor}>
                    <th scope="row">
                      {m.actor}
                      {actor === m.actor && <small> · You</small>}
                    </th>
                    <td>{m.policy || 'Absent'}</td>
                    <td>{m.role || 'None'}</td>
                    <td className={active ? 'team-active' : 'team-blocked'}>
                      {active ? 'Active' : m.role ? 'Mismatch' : 'Revoked'}
                    </td>
                    <td>
                      {actor === m.actor ? (
                        'Protected'
                      ) : (
                        <div className="team-buttons">
                          {m.role && (
                            <button disabled={pending} onClick={() => pick(m, true)}>
                              Revoke
                            </button>
                          )}
                          {m.policy && !active && (
                            <button disabled={pending} onClick={() => pick(m, false)}>
                              {m.role ? 'Sync role' : 'Restore'}
                            </button>
                          )}
                        </div>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {selected && (
        <form
          className="team-box"
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
        >
          <strong>
            {selected.revoke ? 'Revoke access for ' : 'Apply the policy role for '}
            {selected.target.actor}
          </strong>
          <p>
            {selected.target.role || 'No grant'} →{' '}
            {selected.revoke ? 'No grant' : selected.target.policy}. This applies to subsequent requests
            in this workspace.
          </p>
          <label>
            Reason
            <input
              type="text"
              required
              autoFocus
              disabled={pending}
              maxLength={512}
              value={reason}
              onChange={(e) => explain(e.target.value)}
            />
          </label>
          <p>Recorded in the audit log. Omit tokens and private evidence. Limit 512 UTF-8 bytes.</p>
          <div className="team-buttons">
            <button
              className={selected.revoke ? 'team-danger' : 'primary'}
              disabled={
                pending || !reason.trim() || new TextEncoder().encode(reason.trim()).length > 512
              }
            >
              {selected.revoke ? 'Confirm revocation' : 'Confirm access'}
            </button>
            <button type="button" disabled={pending} onClick={() => select(undefined)}>
              Cancel
            </button>
          </div>
        </form>
      )}
      {error && <p role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
    </div>
  )
}

function Audit() {
  const [stream, setStream] = useState('grants')
  const [stack, navigate] = useState([''])
  const [view, setView] = useState<Page>()
  const [error, fail] = useState('')
  useEffect(() => {
    setView(undefined)
    fail('')
    const abort = new AbortController()
    const query = new URLSearchParams({ stream, before: stack.at(-1) ?? '' })
    request<Page>('/team/audit?' + query, undefined, 'GET', {}, abort.signal)
      .then((page) => {
        if (!abort.signal.aborted) setView(page)
      })
      .catch((err) => {
        if (!abort.signal.aborted) fail(errorText(err))
      })
    return () => abort.abort()
  }, [stream, stack])
  return (
    <div>
      <div className="team-line">
        <label>
          Journal
          <select
            value={stream}
            onChange={(e) => {
              setStream(e.target.value)
              navigate([''])
            }}
          >
            <option value="grants">Access changes</option>
            <option value="retention">History cleanup</option>
          </select>
        </label>
        <button onClick={() => navigate([''])}>
          <RefreshCw size={14} />
          Latest entries
        </button>
      </div>
      <p>
        {stream === 'grants'
          ? 'Baseline records show grants present at migration. Seed records show initial grants.'
          : 'Only confirmed cleanup batches that removed revisions appear here.'}
      </p>
      {error && <p role="alert">{error}</p>}
      {!error && !view && <p role="status">Reading journal…</p>}
      {view && view.entries.length === 0 && <p>No entries in this workspace.</p>}
      {view?.entries.map((item) => (
        <div key={item.id} className="team-entry">
          <div className="team-line">
            <b>
              {item.actor ? item.actor + ' · ' + item.action : 'Removed ' + item.removed + ' revisions'}
            </b>
            <time dateTime={item.at}>{utc(item.at)}</time>
          </div>
          {item.actor ? (
            <>
              <span>
                {item.old_role || 'No grant'} → {item.new_role || 'No grant'}
              </span>
              {item.reason && <p>{item.reason}</p>}
            </>
          ) : (
            item.cutoff && (
              <>
                <p>
                  Before {utc(item.cutoff)} · {item.keep_days} days · {item.keep_latest} latest per case
                </p>
                <code>{item.digest}</code>
              </>
            )
          )}
          <small>
            #{item.id} · Operator {item.operator}
            {item.db_user ? ' · Database user ' + item.db_user : ''}
          </small>
        </div>
      ))}
      {view && (
        <div className="team-line">
          <button disabled={stack.length === 1} onClick={() => navigate(stack.slice(0, -1))}>
            Newer
          </button>
          <small>Page {stack.length}</small>
          <button disabled={!view.next} onClick={() => navigate([...stack, view.next])}>
            Older
          </button>
        </div>
      )}
    </div>
  )
}

function Integrity() {
  const [report, setReport] = useState<IntegrityReport>()
  const [error, fail] = useState('')
  const [attempt, retry] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    setReport(undefined)
    fail('')
    request<IntegrityReport>('/team/reconcile', undefined, 'GET', {}, abort.signal)
      .then((result) => {
        if (!abort.signal.aborted) setReport(result)
      })
      .catch((err) => {
        if (!abort.signal.aborted) fail(errorText(err))
      })
    return () => abort.abort()
  }, [attempt])
  return (
    <div className="team-integrity">
      <div className="team-line">
        <p>
          Read-only comparison of effective grants with the available access journal. Findings never
          grant or restore access automatically.
        </p>
        <button onClick={() => retry((value) => value + 1)}>
          <RefreshCw size={14} />
          Recheck integrity
        </button>
      </div>
      {error && <p role="alert">Integrity report unavailable. {error}</p>}
      {!error && !report && <p role="status">Reconciling access history…</p>}
      {report && (
        <>
          <dl className="team-integrity-summary">
            <div>
              <dt>Result</dt>
              <dd className={report.findings.length ? 'team-blocked' : 'team-active'}>
                {report.completeness.replaceAll('_', ' ')}
              </dd>
            </div>
            <div>
              <dt>Schema</dt>
              <dd>v{report.schema_version}</dd>
            </div>
            <div>
              <dt>Effective grants</dt>
              <dd>{report.grant_count}</dd>
            </div>
            <div>
              <dt>Journal records</dt>
              <dd>{report.journal_count}</dd>
            </div>
          </dl>
          {report.findings.length === 0 ? (
            <p role="status">No inconsistencies found in the available grant history.</p>
          ) : (
            <div className="team-scroll">
              <table aria-label="Team access integrity findings">
                <thead>
                  <tr>
                    <th>Finding</th>
                    <th>Account</th>
                    <th>Effective role</th>
                    <th>Journal role</th>
                    <th>Evidence</th>
                  </tr>
                </thead>
                <tbody>
                  {report.findings.map((finding, index) => (
                    <tr key={[finding.kind, finding.actor, finding.audit_id, index].join(':')}>
                      <td>
                        <strong>{finding.kind.replaceAll('_', ' ')}</strong>
                        <small>{finding.detail}</small>
                      </td>
                      <td>{finding.actor || 'Unavailable'}</td>
                      <td>{finding.grant_role || 'None'}</td>
                      <td>{finding.audit_role || 'None'}</td>
                      <td>{finding.audit_id ? 'Journal #' + finding.audit_id : 'Grant snapshot'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  )
}

function Retention() {
  const [days, daysSet] = useState('365')
  const [latest, latestSet] = useState('10')
  const [plan, preview] = useState<Plan>()
  const [accepted, accept] = useState(false)
  const [pending, wait] = useState(false)
  const [error, fail] = useState('')
  const [last, remember] = useState<{ days: number; latest: number } | undefined>()
  const [generation, reread] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    request<Page>('/team/audit?stream=retention', undefined, 'GET', {}, abort.signal)
      .then((page) => {
        const item = page.entries[0]
        if (!abort.signal.aborted && item?.keep_days && item.keep_latest)
          remember({ days: item.keep_days, latest: item.keep_latest })
      })
      .catch(() => {
        if (!abort.signal.aborted) remember(undefined)
      })
    return () => abort.abort()
  }, [generation])
  function reset() {
    preview(undefined)
    accept(false)
    fail('')
  }
  async function run(approved?: Plan) {
    if (pending || (approved && !accepted)) return
    reset()
    wait(true)
    try {
      const body = approved
        ? {
            keep_days: approved.keep_days,
            keep_latest: approved.keep_latest,
            cutoff: approved.cutoff,
            confirm: approved.digest,
          }
        : { keep_days: Number(days), keep_latest: Number(latest) }
      const result = await request<Plan>('/team/retention', body)
      preview(result)
      if (result.applied) reread((n) => n + 1)
    } catch (e) {
      fail(errorText(e))
    } finally {
      wait(false)
    }
  }
  return (
    <div>
      <p>
        History is kept indefinitely. Preview one manual cleanup of older decision revisions. No schedule
        is created.
      </p>
      {last && (
        <div className="team-line">
          <small>
            Last approved cleanup · {last.days} days · {last.latest} latest per case
          </small>
          <button
            disabled={pending}
            onClick={() => {
              reset()
              daysSet(String(last.days))
              latestSet(String(last.latest))
            }}
          >
            Reuse last settings
          </button>
        </div>
      )}
      <form
        className="team-line"
        onSubmit={(e) => {
          e.preventDefault()
          void run()
        }}
      >
        <label>
          Keep days
          <input
            type="number"
            min={30}
            max={3650}
            required
            disabled={pending}
            value={days}
            onChange={(e) => {
              reset()
              daysSet(e.target.value)
            }}
          />
        </label>
        <label>
          Keep latest
          <input
            type="number"
            min={1}
            max={1000}
            required
            disabled={pending}
            value={latest}
            onChange={(e) => {
              reset()
              latestSet(e.target.value)
            }}
          />
        </label>
        <button disabled={pending}>Preview cleanup</button>
      </form>
      <p>
        Keep 30–3650 days and the latest 1–1000 revisions per case. Current decisions, notes, evidence
        and both audit journals stay intact.
      </p>
      {error && <p role="alert">{error}</p>}
      {pending && <p role="status">Checking history…</p>}
      {plan && (
        <div className="team-box">
          {plan.applied ? (
            <strong role="status">
              Removed {plan.removed} revisions. See Audit log for the receipt.
            </strong>
          ) : plan.eligible === 0 ? (
            <strong role="status">No revisions eligible</strong>
          ) : (
            <>
              <strong>{plan.eligible} revisions eligible for deletion</strong>
              <p>
                Before {utc(plan.cutoff)} · {plan.keep_latest} latest per case protected. Preview expires
                within ten minutes.
              </p>
              <p>
                Previous values and attribution for these revisions will be lost. Check your paired
                backup before confirming.
              </p>
              <label className="team-ack">
                <input type="checkbox" checked={accepted} onChange={(e) => accept(e.target.checked)} />I
                understand this batch cannot be undone.
              </label>
              <div className="team-buttons">
                <button className="team-danger" disabled={!accepted} onClick={() => void run(plan)}>
                  Delete {plan.eligible} revisions
                </button>
                <button onClick={reset}>Cancel</button>
              </div>
            </>
          )}
          {plan.more && <p>More entries qualify. Each batch needs a fresh preview.</p>}
        </div>
      )}
    </div>
  )
}

const tabs = ['Access', 'Integrity', 'Audit log', 'History retention'] as const
const icons = [UsersRound, ScanSearch, History, ShieldCheck]
export function TeamAdmin({ state }: { state: State }) {
  const [open, toggle] = useState(false)
  const [tab, go] = useState<(typeof tabs)[number]>('Access')
  if (state.profile !== 'team' || state.role !== 'admin') return null
  return (
    <section className="team-admin" aria-label="Team administration">
      <button
        className="team-toggle"
        aria-expanded={open}
        aria-controls="team-tools"
        onClick={() => toggle(!open)}
      >
        <ShieldCheck size={18} />
        Team administration{open ? <ChevronUp size={16} /> : <ChevronDown size={16} />}
      </button>
      <div id="team-tools" hidden={!open}>
        {open && (
          <>
            <div className="team-line">
              <div className="team-buttons">
                {tabs.map((name, i) => {
                  const Icon = icons[i]
                  return (
                    <button key={name} onClick={() => go(name)} aria-pressed={tab === name}>
                      <Icon size={15} />
                      {name}
                    </button>
                  )
                })}
              </div>
              <small>{state.workspace} · schema v2</small>
            </div>
            {tab === 'Access' ? (
              <Access actor={state.actor} />
            ) : tab === 'Integrity' ? (
              <Integrity />
            ) : tab === 'Audit log' ? (
              <Audit />
            ) : (
              <Retention />
            )}
          </>
        )}
      </div>
    </section>
  )
}
