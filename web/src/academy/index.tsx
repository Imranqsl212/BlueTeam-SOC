import { useEffect, useState } from 'react'
import { Check, GraduationCap, Lightbulb, RotateCcw, X } from 'lucide-react'
import { request, type EventRecord } from '../api'
import './academy.css'

type Lesson = {
  id: string
  title: string
  prompt: string
  events: EventRecord[]
  conclusions: string[]
  checks: string[]
  completed: boolean
}
type Answer = { evidence: string[]; conclusion: string; check: string }
type Scores = { evidence: boolean; timeline: boolean; uncertainty: boolean; next: boolean }
type Review = {
  answer: Answer
  scores: Scores
  explanation: string
  rules?: Record<string, { tp: number; fp: number; fn: number }>
  candidates?: number
}
const empty: Answer = { evidence: [], conclusion: '', check: '' }
const scoreLabels: Record<keyof Scores, string> = {
  evidence: 'Relevant evidence',
  timeline: 'Event order',
  uncertainty: 'Uncertainty',
  next: 'Next check',
}
function message(error: unknown) {
  return error instanceof Error ? error.message : 'Could not load this exercise.'
}

export function Academy() {
  const [lessons, set] = useState<Lesson[]>()
  const [index, choose] = useState(0)
  const [error, fail] = useState('')
  useEffect(() => {
    let active = true
    request<Lesson[]>('/academy')
      .then((data) => {
        if (active) set(data)
      })
      .catch((e) => {
        if (active) fail(message(e))
      })
    return () => {
      active = false
    }
  }, [])
  return (
    <section className="academy">
      <h1>
        <GraduationCap size={24} aria-hidden /> Academy
      </h1>
      <p>
        Local self-study with synthetic evidence. This shared demo is unsuitable for a proctored exam.
      </p>
      {error ? (
        <p role="alert">{error}</p>
      ) : !lessons ? (
        <p role="status">Loading exercises…</p>
      ) : (
        <>
          <nav aria-label="Exercises">
            {lessons.map((l, i) => (
              <button type="button" key={l.id} onClick={() => choose(i)} aria-current={index === i}>
                {i + 1}. {l.title}
                {l.completed && <Check size={14} aria-label="Submitted" />}
              </button>
            ))}
          </nav>
          <Exercise
            key={lessons[index].id}
            lesson={lessons[index]}
            completed={() =>
              set((list) => list?.map((l, i) => (i === index ? { ...l, completed: true } : l)))
            }
          />
        </>
      )}
    </section>
  )
}

function Exercise({ lesson, completed }: { lesson: Lesson; completed: () => void }) {
  const [answer, set] = useState<Answer>(empty)
  const [review, show] = useState<Review>()
  const [hint, suggest] = useState('')
  const [error, fail] = useState('')
  const [pending, wait] = useState(false)
  const locked = pending || !!review
  async function send(action: 'submit' | 'hint' | 'review') {
    wait(true)
    fail('')
    try {
      const params = { id: lesson.id, action }
      if (action === 'hint') {
        const data = await request<{ hint: string }>('/academy', params)
        suggest(data.hint)
      } else {
        const data = await request<Review>(
          '/academy',
          action === 'submit' ? { ...params, answer } : params,
        )
        set(data.answer)
        show(data)
        completed()
      }
    } catch (e) {
      fail(message(e))
    } finally {
      wait(false)
    }
  }
  function toggle(id: string) {
    const evidence = answer.evidence.includes(id)
      ? answer.evidence.filter((x) => x !== id)
      : [...answer.evidence, id]
    set({ ...answer, evidence })
  }
  return (
    <>
      <h2>{lesson.title}</h2>
      <p className="academy-prompt">{lesson.prompt}</p>
      <div className="academy-grid">
        <section aria-label="Exercise evidence">
          <h3>Evidence · arrival order</h3>
          <p>Choose the relevant records in UTC event order. Select a record again to remove it.</p>
          {lesson.events.map((e) => {
            const i = answer.evidence.indexOf(e.id)
            const attrs = Object.entries({ user: e.user, process: e.proc, parent: e.parent, ...e.attrs })
              .filter(([, v]) => v !== '')
              .map(([k, v]) => k + '=' + String(v))
              .join(' · ')
            return (
              <button
                key={e.id}
                className="academy-event"
                type="button"
                disabled={locked}
                aria-pressed={i >= 0}
                onClick={() => toggle(e.id)}
              >
                <span>{i < 0 ? '' : i + 1}</span>
                <span>
                  <strong>{e.id}</strong> · <time dateTime={e.ts}>{e.ts.slice(11, 19)}</time> ·{' '}
                  {e.kind.replaceAll('_', ' ')}
                  <code>{attrs}</code>
                </span>
              </button>
            )
          })}
        </section>
        <section aria-label="Your assessment">
          <h3>Your timeline</h3>
          <p>{answer.evidence.join(' → ') || 'Choose at least two records.'}</p>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              void send('submit')
            }}
          >
            {(['conclusion', 'check'] as const).map((field) => (
              <fieldset key={field} disabled={locked}>
                <legend>
                  {field === 'conclusion' ? 'What can you conclude?' : 'What would you check next?'}
                </legend>
                {(field === 'conclusion' ? lesson.conclusions : lesson.checks).map((value) => (
                  <label key={value}>
                    <input
                      type="radio"
                      name={field}
                      checked={answer[field] === value}
                      required
                      onChange={() => set({ ...answer, [field]: value })}
                    />
                    {value}
                  </label>
                ))}
              </fieldset>
            ))}
            {!review && (
              <div className="academy-actions">
                <button
                  type="submit"
                  className="primary"
                  disabled={pending || answer.evidence.length < 2}
                >
                  Submit assessment
                </button>
                {!hint && (
                  <button type="button" disabled={pending} onClick={() => send('hint')}>
                    <Lightbulb size={15} aria-hidden />
                    Hint
                  </button>
                )}
                {lesson.completed && (
                  <button type="button" disabled={pending} onClick={() => send('review')}>
                    Last submission
                  </button>
                )}
              </div>
            )}
          </form>
          {hint && !review && <p role="status">{hint}</p>}
          {error && <p role="alert">{error}</p>}
          {review && (
            <Feedback
              review={review}
              reset={() => {
                set(empty)
                show(undefined)
                suggest('')
              }}
            />
          )}
        </section>
      </div>
    </>
  )
}

function Feedback({ review, reset }: { review: Review; reset: () => void }) {
  const { scores, rules, explanation, candidates } = review
  return (
    <div className="academy-feedback" role="status">
      <h3>Assessment · {Object.values(scores).filter(Boolean).length} / 4</h3>
      <ul>
        {(Object.keys(scores) as (keyof Scores)[]).map((key) => (
          <li key={key}>
            {scores[key] ? (
              <Check size={14} aria-label="Correct" />
            ) : (
              <X size={14} aria-label="Review" />
            )}
            {scoreLabels[key]}
          </li>
        ))}
      </ul>
      <p>{explanation}</p>
      {rules && (
        <>
          <table>
            <caption>Review priority · {candidates} labeled candidates</caption>
            <thead>
              <tr>
                <th>Rule</th>
                <th>TP</th>
                <th>FP</th>
                <th>FN</th>
              </tr>
            </thead>
            <tbody>
              {Object.entries(rules).map(([name, m]) => (
                <tr key={name}>
                  <th scope="row">{name}</th>
                  <td>{m.tp}</td>
                  <td>{m.fp}</td>
                  <td>{m.fn}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <p>
            TP counts correctly flagged exports. FP counts routine exports flagged for review. FN counts
            missed review candidates. A sample of {candidates} labeled candidates is too small to
            establish general accuracy.
          </p>
        </>
      )}
      <button type="button" onClick={reset}>
        <RotateCcw size={14} aria-hidden />
        Try again
      </button>
    </div>
  )
}
