import { useEffect, useRef, useState } from 'react'
import {
  Check,
  ClipboardList,
  GitBranch,
  ListFilter,
  LockKeyhole,
  Plus,
  Play,
  RotateCw,
  Search,
  ShieldCheck,
  X,
} from 'lucide-react'
import { request, type Case, type EventRecord, type State, type View } from '../api'
import { permissions } from '../investigate/permissions'
import './assist.css'

type Props = { current: Case; view: View; role: State['role']; model?: string }
const checkLabels = {
  linked: 'Linked file and DNS events',
  parent: 'Parent process identified',
  contrast: 'Same image under another parent',
  multiple: 'Multiple alerts',
  file: 'Linked file creation',
  dns: 'Linked DNS query',
  alert: 'At least one match',
}
type CheckID = keyof typeof checkLabels
type Scope = 'focus' | 'context'
type Ticket = 'process_review' | 'network_review' | 'launch_review'
type PlayNode =
  | 'trigger'
  | `condition:${CheckID}`
  | `enrichment:${Scope}`
  | `draft:${Ticket}`
  | 'approval'
  | 'simulation'
const checkIDs = Object.keys(checkLabels) as CheckID[]
type Finding = {
  kind: string
  claim: string
  evidence: string[]
  counter: string[]
  start: string
  end: string
  query: string
  review: string
}
type Run = {
  id: string
  condition: CheckID
  action: Ticket
  plan?: PlayNode[]
  attached?: string[]
  target: string
  expires: string
  draft: string
  status: string
  revision: string
  audit: { at: string; step: string; result: string }[]
}
type Brief = {
  findings: Finding[]
  next: string
  linked: boolean
  checks: Record<CheckID, boolean>
  snapshot: string
  run: Run | null
}
type Command = 'inspect' | 'prepare' | 'approve' | 'reject' | 'cancel' | 'simulate'

function stamp(time: string) {
  return time.replace('T', ' ').replace('Z', ' UTC')
}

function Citations({ ids, events }: { ids: string[]; events: EventRecord[] }) {
  return (
    <div className="assist-links">
      {ids.map((id) => {
        const row = events.find((e) => e.id === id)
        return row ? (
          <details key={id}>
            <summary>
              <code>{id}</code>
            </summary>
            <div>
              {stamp(row.ts)} · {row.kind} · {row.host}
            </div>
            <dl>
              {Object.entries({
                User: row.user,
                Process: row.proc,
                Parent: row.parent,
                Image: row.attrs.Image,
                ParentImage: row.attrs.ParentImage,
                File: row.attrs.path,
                Domain: row.attrs.domain,
                Source: row.source,
                Locator: row.locator,
                SHA256: row.hash,
              }).map(
                ([field, value]) =>
                  typeof value === 'string' &&
                  value && (
                    <div key={field}>
                      <dt>{field}</dt>
                      <dd>{value}</dd>
                    </div>
                  ),
              )}
            </dl>
          </details>
        ) : (
          <span role="alert" key={id}>
            Evidence unavailable
          </span>
        )
      })}
    </div>
  )
}

const prompts = {
  lineage: 'Which process started the matched process?',
  contrast: 'Did the same image run under another parent?',
  gap: 'Do these events establish a transfer?',
  next: 'What evidence should I check next?',
}
type Question = keyof typeof prompts
type Answer = Pick<Finding, 'evidence' | 'counter' | 'start' | 'end' | 'query'> & {
  question: Question
  answer: string
  snapshot: string
} & (
    | { provider: 'deterministic-local' }
    | {
        provider: 'ollama-local'
        usage: {
          model: string
          input_tokens: number
          output_tokens: number
          elapsed_ms: number
          cost: null
        }
      }
  )

function CaseQuestions({
  current,
  view,
  snapshot,
  model,
  findings,
}: Pick<Props, 'current' | 'view' | 'model'> & Pick<Brief, 'snapshot' | 'findings'>) {
  const [question, choose] = useState<Question>('lineage')
  const [answer, setAnswer] = useState<Answer>()
  const [error, setError] = useState('')
  const pending = useRef<AbortController | null>(null)
  const [active, setActive] = useState<Answer['provider']>()
  const busy = !!active
  useEffect(() => () => pending.current?.abort(), [])
  const query = `/api/v1/cases/${current.id}/replay`
  const starts =
    answer?.question === 'lineage'
      ? view.events.filter((row) => row.kind === 'process_start' && answer.evidence.includes(row.id))
      : []
  const parent = starts.length === 2 ? starts.find((row) => row.id === answer?.evidence[0]) : undefined
  async function ask(provider: Answer['provider']) {
    const useModel = provider === 'ollama-local'
    if (pending.current || (useModel && !model)) return
    const controller = new AbortController()
    pending.current = controller
    setActive(provider)
    setError('')
    setAnswer(undefined)
    try {
      const body = {
        case_id: current.id,
        version: current.version,
        snapshot,
        question,
      }
      const reply = await request<Answer>(
        useModel ? '/questions/model' : '/questions',
        body,
        'POST',
        {},
        controller.signal,
      )
      if (controller.signal.aborted) return
      const ids = new Set(view.events.map((e) => e.id))
      if (
        reply.provider !== provider ||
        (reply.provider === 'ollama-local' && reply.usage?.model !== model) ||
        reply.snapshot !== snapshot ||
        reply.question !== question ||
        reply.query !== query ||
        !reply.evidence.length ||
        [...reply.evidence, ...reply.counter].some((id) => !ids.has(id))
      ) {
        throw new Error('Evidence changed. Refresh the case before asking again.')
      }
      setAnswer(reply)
    } catch (e) {
      if (controller.signal.aborted) return
      const message = e instanceof Error ? e.message : 'This answer is unavailable.'
      setError(useModel ? `${message} Choose Ask locally to use the built-in checks.` : message)
    } finally {
      pending.current = null
      setActive(undefined)
    }
  }
  return (
    <details className="assist-questions">
      <summary>Ask about this case</summary>
      <label>
        Question
        <select
          aria-label="Case question"
          value={question}
          disabled={busy}
          onChange={(e) => {
            choose(e.target.value as Question)
            setAnswer(undefined)
            setError('')
          }}
        >
          {Object.entries(prompts).map(([id, text]) => (
            <option key={id} value={id}>
              {text}
            </option>
          ))}
        </select>
      </label>
      <div className="assist-preview">
        <b>Read-only query preview</b>
        <code>POST /api/v1/questions · {question}</code>
        <code>Evidence · GET {query}</code>
        <small>
          {current.workspace} · {current.source} · {current.host} · {view.events.length} events
        </small>
        <small>
          {stamp(current.start)} to {stamp(current.end)} (end excluded)
        </small>
        <small>
          Case v{current.version} · snapshot {snapshot.slice(0, 12)} · local analysis
        </small>
      </div>
      <button aria-label="Ask locally" disabled={busy} onClick={() => ask('deterministic-local')}>
        <Search size={14} />
        {active === 'deterministic-local' ? 'Checking citations…' : 'Ask locally'}
      </button>
      {model && (
        <div className="assist-preview">
          <b>Optional local model · {model}</b>
          <code>POST /api/v1/questions/model</code>
          <small>
            Ollama receives only the question key and numbered finding categories in a fixed prompt. Case
            data, event IDs and notes stay in this app.
          </small>
          <code>Question · {question}</code>
          <code>{findings.map((f, index) => `${index} · ${f.kind}`).join(' / ')}</code>
          <small>
            The model can select one index. It cannot approve or run actions. The app verifies the
            selection and citations.
          </small>
          <div className="assist-controls">
            <button aria-label="Ask local model" disabled={busy} onClick={() => ask('ollama-local')}>
              {active === 'ollama-local' ? 'Checking selection…' : 'Ask local model'}
            </button>
            {active === 'ollama-local' && (
              <button
                aria-label="Cancel model request"
                onClick={() => {
                  pending.current?.abort()
                  setError('Model request cancelled. You can still ask locally.')
                }}
              >
                Cancel model request
              </button>
            )}
          </div>
        </div>
      )}
      {error && <p role="alert">{error}</p>}
      {answer && (
        <div>
          {answer.provider === 'ollama-local' && (
            <small>
              Verified selection · {answer.usage.model} · {answer.usage.input_tokens} input tokens ·{' '}
              {answer.usage.output_tokens} output tokens · {answer.usage.elapsed_ms} ms · Cost unknown
            </small>
          )}
          {model && answer.provider === 'deterministic-local' && <small>Built-in checks only</small>}
          <p role="status">{answer.answer}</p>
          {parent && (
            <p>
              Recorded parent ·{' '}
              <code>{typeof parent.attrs.Image === 'string' ? parent.attrs.Image : parent.proc}</code> (
              {parent.id})
            </p>
          )}
          <small>
            Supporting records · {stamp(answer.start)} – {stamp(answer.end)}
          </small>
          <Citations ids={answer.evidence} events={view.events} />
          {answer.counter.length > 0 && (
            <>
              <small>Contrasting records</small>
              <Citations ids={answer.counter} events={view.events} />
            </>
          )}
        </div>
      )}
    </details>
  )
}

export function Assist(props: Props) {
  if (!permissions(props.role).canReview) return null
  return (
    <Workspace
      key={JSON.stringify([
        props.current.workspace,
        props.current.id,
        props.current.version,
        props.role,
        props.model,
      ])}
      {...props}
    />
  )
}

function Workspace({ current, view, role, model }: Props) {
  const { canEdit, canApprove } = permissions(role)
  const [brief, setBrief] = useState<Brief>()
  const [checks, setChecks] = useState<CheckID[]>(['alert'])
  const [scope, setScope] = useState<Scope>('focus')
  const [action, setAction] = useState<Ticket>('process_review')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  const draftID = useRef('')
  const run = brief?.run
  const editing = !run || !['pending', 'approved'].includes(run.status)
  const locked = busy || !editing || !canEdit
  const plan: PlayNode[] = [
    'trigger',
    ...checks.map((id) => `condition:${id}` as const),
    `enrichment:${scope}`,
    `draft:${action}`,
    'approval',
    'simulation',
  ]
  const unmet = checks.filter((id) => !brief?.checks[id])
  const nextCheck =
    checkIDs.find((id) => !checks.includes(id) && brief?.checks[id]) ??
    checkIDs.find((id) => !checks.includes(id))
  const complete =
    view.events.length === current.event_ids.length &&
    view.events.every((e) => e.workspace === current.workspace && e.source === current.source)

  async function send(op: Command) {
    if (lock.current || !complete) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      if (op === 'prepare' && !draftID.current) draftID.current = crypto.randomUUID()
      const args =
        op === 'inspect'
          ? {}
          : {
              snapshot: brief?.snapshot,
              target: current.host,
              ...(op === 'prepare'
                ? { condition: checks[0], action, plan, id: draftID.current }
                : {
                    plan: run?.plan,
                    condition: run?.condition,
                    action: run?.action,
                    id: run?.id,
                    revision: run?.revision,
                  }),
            }
      const result = await request<Brief>('/assist', {
        op,
        case_id: current.id,
        version: current.version,
        ...args,
      })
      const available = new Set(view.events.map((row) => row.id))
      if (result.findings.some((f) => [...f.evidence, ...f.counter].some((id) => !available.has(id)))) {
        setBrief(undefined)
        throw new Error('Evidence changed. Reopen this case to refresh the snapshot.')
      }
      draftID.current = ''
      setBrief(result)
      const saved = result.run?.plan
      setChecks(
        saved
          ? saved.slice(1, -4).map((n) => n.slice('condition:'.length) as CheckID)
          : [result.run?.condition ?? (result.linked ? 'linked' : 'alert')],
      )
      setScope(saved?.includes('enrichment:context') ? 'context' : 'focus')
      setAction(result.run?.action ?? (result.linked ? 'network_review' : 'process_review'))
    } catch (e) {
      setError(
        e instanceof Error ? e.message : 'Local review failed. Refresh to see the last committed step.',
      )
    } finally {
      lock.current = false
      setBusy(false)
    }
  }

  useEffect(() => {
    if (complete) void send('inspect')
  }, [complete])

  if (!complete)
    return <p className="sheet">Return to the complete case timeline to review the evidence.</p>
  const changed = run?.plan && run.plan.join() !== plan.join()
  const done = (step: string) => (!changed && run?.audit.some((a) => a.step === step) ? 'done' : '')
  return (
    <div className="assist">
      <header className="spread">
        <div>
          <h1>Local review</h1>
          <p>
            {current.host} · {view.events.length} events · {stamp(current.start)}
          </p>
        </div>
        <button disabled={busy} onClick={() => send('inspect')}>
          <RotateCw size={15} /> Refresh
        </button>
      </header>
      {error && <p role="alert">{error}</p>}
      {!brief && !error && <p role="status">Checking case evidence…</p>}
      {brief && (
        <div className="assist-columns">
          <section>
            <h2>Evidence review</h2>
            <p>
              {model
                ? 'Built-in checks produced these findings. The local model runs only when you choose Ask local model.'
                : 'Deterministic analysis of the current case. Model inference and external lookups are off.'}
            </p>
            {brief.findings.map((f) => (
              <article key={f.kind}>
                <div className="spread">
                  <h3>{f.kind}</h3>
                  <span>{f.review}</span>
                </div>
                <p>{f.claim}</p>
                <Citations ids={f.evidence} events={view.events} />
                {f.counter.length > 0 && (
                  <>
                    <small>Contrasting evidence</small>
                    <Citations ids={f.counter} events={view.events} />
                  </>
                )}
                <details className="assist-bounds">
                  <summary>Source and time bounds</summary>
                  <div>
                    {stamp(f.start)} – {stamp(f.end)}
                  </div>
                  <code>GET {f.query}</code>
                </details>
              </article>
            ))}
            <aside>
              <h3>Next check</h3>
              <p>{brief.next}</p>
            </aside>
            <CaseQuestions
              key={brief.snapshot}
              snapshot={brief.snapshot}
              findings={brief.findings}
              model={model}
              current={current}
              view={view}
            />
            <details className="assist-bounds">
              <summary>Input snapshot</summary>
              <code>{brief.snapshot}</code>
            </details>
          </section>
          <section>
            <h2>Response simulator</h2>
            <p>
              The only effect is a local audit record. No ticket, message or endpoint command is sent.
            </p>
            <ol className="assist-steps">
              <li className={done('trigger')}>
                <GitBranch />
                <div>
                  <b>Trigger</b>
                  {current.alerts.length} alerts on {current.host}
                </div>
              </li>
              {checks.map((id, i) => (
                <li className={done('condition')} key={i}>
                  <ListFilter />
                  <div>
                    <div className="assist-check">
                      <label>
                        {i === 0 ? 'Condition' : `Required check ${i + 1}`}
                        <select
                          value={id}
                          disabled={locked}
                          onChange={(e) =>
                            setChecks(checks.map((v, j) => (j === i ? (e.target.value as CheckID) : v)))
                          }
                        >
                          {checkIDs.map((key) => (
                            <option key={key} value={key} disabled={key !== id && checks.includes(key)}>
                              {checkLabels[key]}
                            </option>
                          ))}
                        </select>
                      </label>
                      {i > 0 && editing && canEdit && (
                        <button
                          aria-label={`Remove check ${i + 1}`}
                          disabled={locked}
                          onClick={() => setChecks(checks.filter((_, j) => j !== i))}
                        >
                          <X size={15} />
                        </button>
                      )}
                    </div>
                    <div className="assist-check-state">
                      <span className={brief.checks[id] ? 'met' : 'unmet'}>
                        {brief.checks[id] ? 'Met' : 'Not met'}
                      </span>
                      {nextCheck &&
                        i === checks.length - 1 &&
                        checks.length < 3 &&
                        editing &&
                        canEdit && (
                          <button
                            className="ghost"
                            disabled={locked}
                            onClick={() => setChecks([...checks, nextCheck])}
                          >
                            <Plus size={13} /> Add check
                          </button>
                        )}
                    </div>
                  </div>
                </li>
              ))}
              <li className={done('enrichment')}>
                <Search />
                <div>
                  <label>
                    Evidence to attach
                    <select
                      value={scope}
                      disabled={locked}
                      onChange={(e) => {
                        const value = e.target.value as Scope
                        setScope(value)
                        if (value === 'focus' && action === 'launch_review') setAction('process_review')
                      }}
                    >
                      <option value="focus">Matched process and related events</option>
                      <option value="context" disabled={!brief.checks.contrast}>
                        Include contrasting launches
                      </option>
                    </select>
                  </label>
                  <small>
                    Event IDs ·{' '}
                    {brief.findings
                      .filter(
                        (f) =>
                          f.kind === 'Correlation' || (scope === 'context' && f.kind === 'Alternative'),
                      )
                      .flatMap((f) => f.evidence)
                      .join(', ')}
                  </small>
                </div>
              </li>
              <li className={done('draft')}>
                <ClipboardList />
                <label>
                  Ticket draft
                  <select
                    value={action}
                    disabled={locked}
                    onChange={(e) => setAction(e.target.value as Ticket)}
                  >
                    <option value="process_review">Review process authorization</option>
                    {brief.linked && <option value="network_review">Check network evidence</option>}
                    {scope === 'context' && (
                      <option value="launch_review">Compare launches with the schedule</option>
                    )}
                  </select>
                </label>
              </li>
              <li className={done('approval')}>
                <LockKeyhole />
                <div>
                  <b>Operator approval</b>Valid for five minutes from preparation.
                </div>
              </li>
              <li className={done('simulation')}>
                <ShieldCheck />
                <div>
                  <b>Simulation</b>Record the result locally.
                </div>
              </li>
            </ol>
            {run && (
              <div className="assist-proposal">
                <h3 role="status">Simulation · {run.status}</h3>
                <p>{run.draft}</p>
                {run.attached && <small>Attached · {run.attached.join(', ')}</small>}
                <small>
                  Target · {run.target} · case v{current.version}
                </small>
                <small>Approval deadline · {stamp(run.expires)}</small>
                <details className="assist-bounds">
                  <summary>Revision {run.revision.slice(0, 12)}</summary>
                  <code>{run.revision}</code>
                </details>
              </div>
            )}
            {editing && unmet.length > 0 && (
              <p role="status">
                All checks must pass. Review {unmet.map((id) => checkLabels[id]).join(', ')}.
              </p>
            )}
            <div className="assist-controls">
              {editing ? (
                canEdit ? (
                  <button
                    className="primary"
                    disabled={busy || unmet.length > 0}
                    onClick={() => send('prepare')}
                  >
                    <ClipboardList size={15} />
                    {run ? 'Prepare another draft' : 'Prepare draft'}
                  </button>
                ) : (
                  <p>An analyst or admin can prepare a draft. Refresh to check for a new one.</p>
                )
              ) : (
                <>
                  {!canApprove ? (
                    <p>
                      An approver or admin can review and run this simulation. Refresh to check its
                      status.
                    </p>
                  ) : run?.status === 'pending' ? (
                    <>
                      <button className="primary" disabled={busy} onClick={() => send('approve')}>
                        <Check size={16} /> Approve simulation
                      </button>
                      <button disabled={busy} onClick={() => send('reject')}>
                        Reject
                      </button>
                    </>
                  ) : (
                    <button className="primary" disabled={busy} onClick={() => send('simulate')}>
                      <Play size={15} /> Run simulation
                    </button>
                  )}
                  <button disabled={busy} onClick={() => send('cancel')}>
                    Cancel run
                  </button>
                </>
              )}
            </div>
            {run && (
              <article>
                <h3>Run audit</h3>
                {run.audit.map((a) => (
                  <div className="assist-audit" key={a.step}>
                    <strong>{a.step}</strong>
                    <time dateTime={a.at}>{stamp(a.at)}</time>
                    <div>{a.result}</div>
                  </div>
                ))}
              </article>
            )}
          </section>
        </div>
      )}
    </div>
  )
}
