import { useEffect, useState } from 'react'
import { request } from './api'
import './coverage.css'

type Report = {
  workspace: string
  source: string
  as_of: string
  engine: string
  mapping: string
  executable_revisions: number
  skipped_revisions: number
  rule_ids: number
  active_id: string
  active_digest: string
  active_recorded: string
  product: string
  category: string
  events: number
  sources: number
  kinds: number
  first_event: string
  last_event: string
  eligible: number
  matches: number
  fields: { name: string; text: number; missing: number; other_type: number }[]
  tests: number
  active_tests: number
  attack_references: number
  verified_techniques: number
  techniques: { id: string; name?: string }[]
}

function Stamp({ value }: { value: string }) {
  return value ? (
    <time dateTime={value}>{value.replace('T', ' ').replace('Z', ' UTC')}</time>
  ) : (
    <>Unavailable</>
  )
}

function Summary({ data }: { data: Report }) {
  return (
    <div>
      <p>
        Workspace <code>{data.workspace}</code> · Source <code>{data.source}</code>
        <br />
        As of <Stamp value={data.as_of} />
      </p>
      <dl>
        <div>
          <dt>Executable revisions</dt>
          <dd>{data.executable_revisions}</dd>
        </div>
        <div>
          <dt>Distinct rule IDs</dt>
          <dd>{data.rule_ids}</dd>
        </div>
        <div>
          <dt>Observed sources</dt>
          <dd>{data.sources}</dd>
        </div>
        <div>
          <dt>Event kinds</dt>
          <dd>{data.kinds}</dd>
        </div>
        <div>
          <dt>Saved tests</dt>
          <dd>{data.tests}</dd>
        </div>
        <div>
          <dt>Tests for active revision</dt>
          <dd>{data.active_tests}</dd>
        </div>
        <div>
          <dt>ATT&amp;CK references</dt>
          <dd>{data.attack_references}</dd>
        </div>
        <div>
          <dt>Recognized ATT&amp;CK IDs</dt>
          <dd>{data.verified_techniques}</dd>
        </div>
      </dl>
      <p>
        Executable revisions include supported previews. Only the active rule runs on import.
        {data.skipped_revisions > 0 &&
          ' Excluded unsupported or mismatched revisions · ' + data.skipped_revisions + '.'}{' '}
        Saved tests count frozen expectations. This check does not rerun tests. Recognized IDs are tags
        from the active rule found in the local ATT&amp;CK catalog. A catalog match alone cannot
        establish detection effectiveness.
      </p>
      {data.techniques?.length > 0 && (
        <ul>
          {data.techniques.map(({ id, name }) => (
            <li key={id}>
              {name ? (
                <a
                  href={'https://attack.mitre.org/techniques/' + id.replace('.', '/') + '/'}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {id} · {name}
                </a>
              ) : (
                <span>{id} · Outside local catalog</span>
              )}
            </li>
          ))}
        </ul>
      )}
      <h3>Active rule</h3>
      <p>
        <code>{data.active_id}</code> · {data.engine} · {data.mapping}
        <br />
        SHA-256 · <code>{data.active_digest}</code>
        <br />
        Revision recorded · <Stamp value={data.active_recorded} />
      </p>
      {data.events > 0 ? (
        <p>
          Stored event times · <Stamp value={data.first_event} /> to <Stamp value={data.last_event} />
        </p>
      ) : (
        <p>No stored events in this workspace.</p>
      )}
      <p>
        Log source ·{' '}
        <code>
          {data.product} / {data.category}
        </code>
        <br />
        Eligible events · {data.eligible} of {data.events} stored · Rule matches · {data.matches}
      </p>
      {data.eligible > 0 ? (
        <>
          <table>
            <caption>
              Attribute availability · {data.eligible} eligible{' '}
              {data.eligible === 1 ? 'event' : 'events'}
            </caption>
            <thead>
              <tr>
                <th scope="col">Attribute</th>
                <th scope="col">Text</th>
                <th scope="col">Missing</th>
                <th scope="col">Other type</th>
              </tr>
            </thead>
            <tbody>
              {data.fields.map((field) => (
                <tr key={field.name}>
                  <th scope="row">
                    <code>{field.name}</code>
                  </th>
                  <td>{field.text}</td>
                  <td>{field.missing}</td>
                  <td>{field.other_type}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <p>
            Missing includes absent and null values. Only text can satisfy the rule. Each attribute is
            counted once per eligible event.
          </p>
        </>
      ) : (
        <p>
          No eligible events. Attribute availability is unknown for{' '}
          {data.fields.map((field) => field.name).join(', ')}.
        </p>
      )}
      <p>Collection gaps are unknown. A rule match alone cannot confirm an attack.</p>
    </div>
  )
}

function Snapshot() {
  const [data, setData] = useState<Report>()
  const [error, fail] = useState('')
  useEffect(() => {
    let active = true
    request<Report>('/coverage')
      .then((report) => {
        if (active) setData(report)
      })
      .catch((e) => {
        if (active) fail(String(e))
      })
    return () => {
      active = false
    }
  }, [])
  if (error)
    return <p role="alert">Coverage unavailable. {error} Close and reopen this section to retry.</p>
  if (!data) return <p role="status">Checking stored events and rule revisions…</p>
  return <Summary data={data} />
}

export function Coverage() {
  const [open, setOpen] = useState(false)
  return (
    <details className="coverage" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>Detection coverage</summary>
      {open && <Snapshot />}
    </details>
  )
}
