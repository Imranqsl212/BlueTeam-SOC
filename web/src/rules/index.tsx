import { useRussian } from '../language'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { conditionLabel, issueLine, lineSelection, ruleDiagnostic } from './diagnostic'
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
  CircleDashed,
  Equal,
  FileCode2,
  FlaskConical,
  LockKeyhole,
  Minus,
  Play,
  Plus,
  RotateCcw,
  ShieldCheck,
  X,
} from 'lucide-react'
import { api, type Preview, type RulesProps, type Trace } from '../api'
import { compare, expectations, unmatched, type Comparison } from './comparison'
import './rules.css'
import './impact.css'
import { ImpactPanel } from './ImpactPanel'

export function Rules(props: RulesProps) {
  // A new scope must never inherit a draft or an in-flight save from another case.
  return (
    <Editor
      key={JSON.stringify([props.state.workspace, props.current.id, props.state.rule_b])}
      {...props}
    />
  )
}

function Editor({ current, state, selected, select, back, saved, revoke, done }: RulesProps) {
  const ru = useRussian()
  const [base, setBase] = useState(false)
  const gateway = current.alerts[0]?.rule_id === 'api_errors' && state.gateway_rule
  const initial = gateway
    ? (state.tests.find((test) => test.case_id === current.id)?.rule ?? gateway)
    : state.rule_b
  const [draft, setDraft] = useState(initial)
  const [comparison, setComparison] = useState<Comparison>({ status: 'loading' })
  const [review, setReview] = useState(false)
  const request = useRef(0)
  const gutter = useRef<HTMLDivElement>(null)
  const [caseRule, setCaseRule] = useState(state.file_initial_digest ? '' : gateway || state.rule_a)
  const source = base ? caseRule : draft
  const textArea = useRef<HTMLTextAreaElement>(null)
  const [requestedLine, jump] = useState<number>()
  const failedLine = comparison.status === 'invalid' ? issueLine(comparison.error) : undefined
  function selectLine(line: number) {
    setBase(false)
    jump(line)
  }
  useLayoutEffect(() => {
    if (!requestedLine || base) return
    const field = textArea.current
    const selection = field && lineSelection(field.value, requestedLine)
    jump(undefined)
    if (!field || !selection) return
    field.focus({ preventScroll: true })
    field.setSelectionRange(...selection)
    field.scrollLeft = 0
    const height = parseFloat(getComputedStyle(field).lineHeight)
    if (height) field.scrollTop = Math.max(0, (requestedLine - 1) * height - field.clientHeight / 2)
    field.scrollIntoView({ block: 'center' })
  }, [requestedLine, base])
  const result = comparison.status === 'ready' ? comparison.result : null
  const loading = comparison.status === 'loading'

  async function run(text: string) {
    const id = ++request.current
    setComparison({ status: 'loading' })
    const next = await compare(() => api.preview(current.id, text))
    if (request.current === id) {
      if (next.status === 'ready') setCaseRule(next.result.base_rule ?? state.rule_a)
      setComparison(next)
    }
  }

  useEffect(() => {
    void run(initial)
    return () => {
      request.current++
    }
  }, [])

  function edit(text: string) {
    request.current++
    setDraft(text)
    setComparison({ status: 'edited' })
  }

  return (
    <div className="rules">
      <header className="rules-heading">
        <button onClick={back} className="ghost">
          <ArrowLeft size={16} /> {ru ? 'Расследование' : 'Investigation'}
        </button>
        <h1>{ru ? 'Сравнение правил' : 'Rule comparison'}</h1>
        <button
          className="primary"
          disabled={!result?.candidate.matches.length}
          onClick={() => setReview(true)}
        >
          <FlaskConical size={16} /> {ru ? 'Сохранить тест' : 'Save regression'}
        </button>
      </header>
      <div className="rules-grid">
        <section className="rules-editor" aria-label={ru ? 'Редактор правил' : 'Rule editor'}>
          <div className="rules-tabs">
            <button disabled={!caseRule} aria-pressed={base} onClick={() => setBase(true)}>
              <LockKeyhole size={14} /> {ru ? 'A · Правило дела' : 'A · Case rule'}
            </button>
            <button aria-pressed={!base} onClick={() => setBase(false)}>
              <FileCode2 size={15} /> {ru ? 'B · Предложенное' : 'B · Candidate'}
            </button>
            {!base && draft !== initial && (
              <button
                className="ghost"
                onClick={() => {
                  setDraft(initial)
                  void run(initial)
                }}
              >
                <RotateCcw size={14} /> {ru ? 'Сбросить' : 'Reset'}
              </button>
            )}
          </div>
          <div className="rules-code">
            <div
              className="rules-lines"
              key={base ? 'lines-a' : 'lines-b'}
              ref={gutter}
              aria-hidden="true"
            >
              {source.split('\n').map((_, i) => (
                <div key={i}>{i + 1}</div>
              ))}
            </div>
            <textarea
              key={base ? 'a' : 'b'}
              ref={textArea}
              readOnly={base}
              spellCheck={false}
              wrap="off"
              aria-label={
                base
                  ? ru
                    ? 'Правило дела A'
                    : 'Case rule A'
                  : ru
                    ? 'Предложенное правило B'
                    : 'Candidate rule B'
              }
              value={source}
              onScroll={(e) => {
                if (gutter.current) gutter.current.scrollTop = e.currentTarget.scrollTop
              }}
              onChange={(e) => edit(e.currentTarget.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === 'Enter' && !loading && !base) {
                  e.preventDefault()
                  void run(draft)
                }
              }}
            />
          </div>
          <div className="rules-tools">
            <span>
              {base
                ? ru
                  ? 'Открыто правило дела A. Проверяется черновик B.'
                  : 'Viewing case rule A. Checks use draft B.'
                : 'Sigma YAML · Ctrl / ⌘ + Enter'}
            </span>
            {base ? (
              <button onClick={() => setBase(false)}>
                {ru ? 'Изменить B' : 'Edit B'} <ChevronRight size={14} />
              </button>
            ) : (
              <button disabled={loading} onClick={() => void run(draft)}>
                <Play size={14} /> {ru ? 'Проверить' : 'Run preview'}
              </button>
            )}
          </div>
          <details className="rules-help">
            <summary>{ru ? 'Поддерживаемый синтаксис' : 'Supported syntax'}</summary>
            <p>
              {ru ? (
                'Укажите продукт и категорию, например process_creation, authentication или network_connection. В condition укажите один набор проверок. Должны выполняться все условия. Для каждого поля задайте строку или до 32 вариантов. Сравнение, |endswith, |startswith и |contains игнорируют регистр. Для путей используйте одинарные кавычки. Подстановочные знаки не поддерживаются. Метки ATT&CK указывает автор правила.'
              ) : (
                <>
                  Use a product and category such as process_creation, authentication or
                  network_connection. Name one selection in the condition. All fields must match. A field
                  accepts one string or a list of up to 32 alternatives. Equality, |endswith, |startswith
                  and |contains ignore letter case. Use single quotes for paths. Wildcards are
                  unsupported. Optional tags such as attack.t1059 are author references.
                </>
              )}
            </p>
          </details>
        </section>
        <section
          className="rules-output"
          aria-label={ru ? 'Результаты проверки' : 'Preview results'}
          aria-busy={loading}
        >
          <ImpactPanel
            key={state.tests
              .filter((test) => test.case_id === current.id)
              .map((test) => test.id)
              .join(',')}
            state={state}
            draft={draft}
            viewingBase={base}
            selectLine={selectLine}
            caseID={current.id}
            revoke={revoke}
            done={done}
          />
          {comparison.status === 'invalid' && (
            <div role="alert" className="rules-error">
              <h2>{ru ? 'Не удалось проверить правило' : 'Preview failed'}</h2>
              <p>{ruleDiagnostic(comparison.error, ru)}</p>
              {failedLine && lineSelection(draft, failedLine) ? (
                <button onClick={() => selectLine(failedLine)}>
                  {ru ? 'К строке ' : 'Go to line '}
                  {failedLine}
                </button>
              ) : (
                base && (
                  <button onClick={() => setBase(false)}>
                    {ru ? 'Изменить правило' : 'Edit candidate'}
                  </button>
                )
              )}
            </div>
          )}
          {comparison.status === 'edited' && (
            <p role="status">
              {ru
                ? 'Чтобы увидеть условия для каждого события, нажмите «Проверить».'
                : 'Run preview to inspect each event’s conditions.'}
            </p>
          )}
          {loading && <p role="status">{ru ? 'Проверяем обе версии…' : 'Evaluating both revisions…'}</p>}
          {comparison.status === 'ready' && (
            <Results
              result={comparison.result}
              unchanged={comparison.unchanged}
              selected={selected}
              select={select}
              alerts={current.alerts.length}
            />
          )}
        </section>
      </div>
      {review && result && (
        <Review
          result={result}
          caseId={current.id}
          rule={draft}
          dismiss={() => setReview(false)}
          saved={saved}
        />
      )}
    </div>
  )
}

type ResultProps = Pick<RulesProps, 'selected' | 'select'> & {
  result: Preview
  unchanged: boolean
  alerts: number
}

function Results({ result, unchanged, selected, select, alerts }: ResultProps) {
  const ru = useRussian()
  const { base, candidate, retained, removed, added } = result
  const ids = Object.keys(candidate.traces)
  const changes = [
    { label: ru ? 'Исключены' : 'Removed', ids: removed, icon: Minus },
    { label: ru ? 'Сохранены' : 'Retained', ids: retained, icon: Equal },
    { label: ru ? 'Добавлены' : 'Added', ids: added, icon: Plus },
  ]
  const active = ids.includes(selected) ? selected : (removed[0] ?? retained[0] ?? added[0] ?? ids[0])
  const original = base.traces[active]
  const compared = candidate.traces[active]
  const additions =
    original?.predicates.length && compared?.predicates.length
      ? compared.predicates.filter(
          (next) =>
            !original.predicates.some(
              (prior) =>
                prior.field === next.field && prior.op === next.op && prior.expected === next.expected,
            ),
        )
      : []
  return (
    <>
      <div className="rules-summary rules-counts">
        <h2>{ru ? 'Изменения совпадений' : 'Match changes'}</h2>
        <span role="status">
          A <strong>{base.matches.length}</strong>
          <ArrowRight size={16} /> B <strong>{candidate.matches.length}</strong>
        </span>
      </div>
      <p className="rules-production">
        <ShieldCheck size={15} />{' '}
        {ru
          ? 'Исходные оповещения без изменений · ' + alerts
          : alerts + (alerts === 1 ? ' original alert unchanged' : ' original alerts unchanged')}
      </p>
      {unchanged && <p>{ru ? 'Совпадения не изменились.' : 'No change in matched events.'}</p>}
      <div className="rules-changes">
        {changes.map(({ label, ids, icon: Icon }) => (
          <div className="rules-group" key={label}>
            <span>
              <Icon size={15} />
              {label} <strong>{ids.length}</strong>
            </span>
            <div>
              {ids.length ? (
                ids.map((id) => (
                  <button aria-pressed={active === id} key={id} onClick={() => select(id)}>
                    {id}
                  </button>
                ))
              ) : (
                <span>{ru ? 'Нет' : 'None'}</span>
              )}
            </div>
          </div>
        ))}
      </div>
      {active && (
        <div className="rules-debug">
          <div className="rules-summary">
            <h2>{ru ? 'Проверка условий' : 'Condition trace'}</h2>
            <select
              aria-label={ru ? 'Событие для проверки' : 'Trace event'}
              value={active}
              onChange={(e) => select(e.target.value)}
            >
              {ids.map((id) => (
                <option value={id} key={id}>
                  {id}
                </option>
              ))}
            </select>
          </div>
          {additions.length > 0 && (
            <div className="rules-delta">
              <span>{ru ? 'Новые условия в B' : 'New conditions in B'}</span>
              {additions.map((item) => (
                <code key={item.field + '|' + item.op}>
                  <strong>{item.field}</strong> {conditionLabel(item.op, ru)} {item.expected}
                </code>
              ))}
            </div>
          )}
          <TracePanel label={ru ? 'A · Правило дела' : 'A · Case rule'} trace={base.traces[active]} />
          <TracePanel
            label={ru ? 'B · Предложенное' : 'B · Candidate'}
            trace={candidate.traces[active]}
          />
        </div>
      )}
      {!candidate.matches.length && (
        <p>
          {ru
            ? 'Чтобы сохранить тест, добейтесь хотя бы одного совпадения в B.'
            : 'Include a positive match in B to save a regression test.'}
        </p>
      )}
      <details className="rules-meta">
        <summary>
          {ru
            ? 'Детали проверки · событий — ' + ids.length
            : 'Evaluation details · ' + ids.length + ' events'}
        </summary>
        <dl>
          <dt>{ru ? 'Проверено' : 'Evaluated'}</dt>
          <dd>{candidate.at}</dd>
          <dt>{ru ? 'Движок' : 'Engine'}</dt>
          <dd>{candidate.engine}</dd>
          <dt>{ru ? 'Сопоставление' : 'Mapping'}</dt>
          <dd>{candidate.mapping}</dd>
          <dt>{ru ? 'Снимок' : 'Snapshot'}</dt>
          <dd>{candidate.snapshot}</dd>
          <dt>{ru ? 'Хеш A' : 'A digest'}</dt>
          <dd>{base.digest}</dd>
          <dt>{ru ? 'Хеш B' : 'B digest'}</dt>
          <dd>{candidate.digest}</dd>
        </dl>
      </details>
    </>
  )
}

function TracePanel({ label, trace }: { label: string; trace?: Trace }) {
  const ru = useRussian()
  if (!trace)
    return (
      <p>
        {label} · {ru ? 'Данные проверки недоступны' : 'Trace unavailable'}
      </p>
    )
  return (
    <section className="rules-trace">
      <header>
        <h3>{label}</h3>
        <span className={trace.match ? 'is-pass' : ''}>
          {trace.match ? (ru ? 'Совпало' : 'Matched') : ru ? 'Не совпало' : 'No match'}
        </span>
      </header>
      {trace.predicates.map((p) => {
        const Icon = p.state === 'pass' ? Check : p.state === 'missing' ? CircleDashed : X
        return (
          <div className="rules-predicate" key={p.field + '|' + p.op}>
            <span className={'is-' + p.state}>
              <Icon size={14} />
              {ru ? (p.state === 'pass' ? 'Да' : p.state === 'missing' ? 'Нет поля' : 'Нет') : p.state}
            </span>
            <div>
              <code>
                <b>{p.field}</b> {conditionLabel(p.op, ru)} {p.expected}
              </code>
              <small>
                {p.matched_index !== undefined && p.matched_index >= 0 && (
                  <strong>
                    {ru ? 'Совпал вариант' : 'Matched alternative'} {p.matched_index + 1} ·{' '}
                  </strong>
                )}
                {p.state === 'missing' ? (
                  ru ? (
                    'Поле недоступно'
                  ) : (
                    'Field unavailable'
                  )
                ) : (
                  <>
                    {ru ? 'Значение' : 'Observed'} <code>{p.actual || '“”'}</code>
                  </>
                )}
              </small>
            </div>
          </div>
        )
      })}
      {(!trace.match || !trace.predicates.length) && <p>{trace.reason}</p>}
    </section>
  )
}

type ReviewProps = Pick<RulesProps, 'saved'> & {
  result: Preview
  rule: string
  caseId: string
  dismiss: () => void
}

function Review({ result, caseId, rule, dismiss, saved }: ReviewProps) {
  const ru = useRussian()
  const dialog = useRef<HTMLDialogElement>(null)
  const [toggled, setToggled] = useState(new Set<string>())
  const [limit, setLimit] = useState(100)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const { positive, negative, snapshot } = expectations(result, toggled)
  const optional = unmatched(result)
  const selected = optional.filter((id) => toggled.has(id)).length
  const groups = [
    { label: ru ? 'Должны совпасть' : 'Must match', ids: [...result.retained, ...result.added] },
    { label: ru ? 'Не должны совпасть' : 'Must not match', ids: result.removed },
  ]
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])

  function choices(ids: string[], suggested: boolean) {
    return ids.map((id) => (
      <label key={id}>
        <input
          type="checkbox"
          checked={suggested !== toggled.has(id)}
          onChange={(e) => {
            const next = new Set(toggled)
            if (e.target.checked === suggested) next.delete(id)
            else next.add(id)
            setToggled(next)
          }}
        />
        {id}
      </label>
    ))
  }

  async function save() {
    setBusy(true)
    setError('')
    try {
      const test = await api.saveTest(caseId, rule, positive, negative, snapshot)
      if (dialog.current?.open) {
        dismiss()
        saved(test)
      }
    } catch (e) {
      setError(
        e instanceof Error
          ? ruleDiagnostic(e.message, ru)
          : ru
            ? 'Не удалось сохранить.'
            : 'Save failed.',
      )
      setBusy(false)
    }
  }
  return (
    <dialog
      ref={dialog}
      className="rules-review"
      aria-labelledby="review-title"
      onCancel={(e) => {
        e.preventDefault()
        if (!busy) dismiss()
      }}
    >
      <h2 id="review-title">{ru ? 'Ожидаемые результаты' : 'Review expectations'}</h2>
      <p>
        {ru
          ? 'Укажите, какие события проверять по правилу B. Снимите отметки с событий, которые вы не просмотрели.'
          : 'Confirm which events this test should check against candidate B. Uncheck any event you have not reviewed.'}
      </p>
      {groups.map((group) => (
        <fieldset disabled={busy} key={group.label}>
          <legend>{group.label}</legend>
          {group.ids.length ? choices(group.ids, true) : <span>{ru ? 'Нет' : 'None'}</span>}
        </fieldset>
      ))}
      {optional.length > 0 && (
        <details>
          <summary>
            {ru ? 'Дополнительные исключения' : 'Additional negatives'} · {selected} / {optional.length}
          </summary>
          <p>
            {ru
              ? 'Эти события не совпали ни с A, ни с B. Отметьте те, при совпадении с которыми тест должен завершиться ошибкой.'
              : 'Neither rule matched these events. Select any that should fail the test if a future revision matches them.'}
          </p>
          <fieldset disabled={busy}>
            <legend>{ru ? 'Не должны совпасть' : 'Must not match'}</legend>
            {choices(optional.slice(0, limit), false)}
            {optional.length > limit && (
              <button onClick={() => setLimit(limit + 100)}>{ru ? 'Показать ещё' : 'Show more'}</button>
            )}
          </fieldset>
        </details>
      )}
      {!positive.length && (
        <p>
          {ru ? 'Укажите хотя бы одно обязательное совпадение.' : 'Keep at least one required positive.'}
        </p>
      )}
      {error && (
        <p role="alert" className="rules-error">
          {error}
        </p>
      )}
      <footer>
        <button disabled={busy} onClick={dismiss}>
          {ru ? 'Отмена' : 'Cancel'}
        </button>
        <button className="primary" disabled={busy || !positive.length} onClick={save}>
          {busy ? (ru ? 'Сохраняем…' : 'Saving…') : ru ? 'Подтвердить и сохранить' : 'Confirm & save'}
        </button>
      </footer>
    </dialog>
  )
}
