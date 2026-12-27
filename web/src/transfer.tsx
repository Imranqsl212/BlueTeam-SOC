import { ImpactPanel, ImpactHistory, type ImpactScope } from './rules/ImpactPanel'
import { useRussian } from './language'
import { ruleDiagnostic } from './rules/diagnostic'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Download, UploadCloud, X, FlaskConical, Play } from 'lucide-react'
import { request, type State, type Test } from './api'
import { permissions } from './investigate/permissions'
import { unlabeledMatches } from './rules/comparison'
export function Dialog({
  title,
  children,
  close,
}: {
  title: string
  children: ReactNode
  close: () => void
}) {
  const ru = useRussian()
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const el = ref.current!
    el.showModal()
    return () => el.close()
  }, [])
  return (
    <dialog ref={ref} className="pop" aria-label={title} onCancel={close}>
      <div className="spread">
        <h2>{title}</h2>
        <button className="ghost" aria-label={ru ? 'Закрыть окно' : 'Close dialog'} onClick={close}>
          <X size={18} />
        </button>
      </div>
      {children}
    </dialog>
  )
}
export function Import({
  state,
  file,
  done,
  close,
}: {
  state: State
  file?: File
  done: (w: string) => void
  close: () => void
}) {
  const ru = useRussian()
  const [data, setData] = useState(''),
    [err, error] = useState(''),
    [preview, inspect] = useState(''),
    [busy, wait] = useState(false)
  const [append, setAppend] = useState(
    !state.can_create || (state.workspace.startsWith('local-') && state.count === 0),
  )
  const [source, src] = useState('local-file'),
    [host, setHost] = useState('LOCAL-01'),
    [user, setUser] = useState('')
  const [format, setFormat] = useState('jsonl')
  const [filename, name] = useState('')
  const seq = useRef(0),
    lastFile = useRef<File | undefined>(undefined)
  async function read(f?: File, mode = format) {
    lastFile.current = f
    const key = ++seq.current
    setData('')
    inspect('')
    error('')
    name(f?.name || '')
    if (!f) return
    if (f.size > 16 * 1024 * 1024) {
      error(ru ? 'Выберите файл размером до 16 МиБ.' : 'Select a file under 16 MiB.')
      return
    }
    try {
      const bytes = await f.arrayBuffer()
      if (mode === 'artifact') {
        const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), (b) =>
          b.toString(16).padStart(2, '0'),
        ).join('')
        if (key === seq.current)
          setData(
            JSON.stringify({
              kind: 'artifact_observed',
              ts: new Date(f.lastModified).toISOString(),
              filename: f.name,
              bytes: f.size,
              artifact_sha256: digest,
              time_basis: 'file last modified',
              product: 'artifact',
            }),
          )
        return
      }
      const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
      if (key !== seq.current) return
      if (f.name.endsWith('.bluesoc') || /^\s*\{\s*"manifest"\s*:/.test(text)) {
        if (!state.can_create)
          throw new Error(
            ru
              ? 'Открывать дела может глобальный администратор.'
              : 'Opening a case requires a global administrator.',
          )
        const check = await request<{ count: number; positive: string[] }>('/bundles/inspect', {
          data: text,
        })
        if (key !== seq.current) return
        inspect(
          check.count +
            (ru
              ? ' обезличенных событий · обязательные совпадения '
              : ' sanitized events · required matches ') +
            check.positive.join(', '),
        )
      }
      setData(text)
    } catch (e) {
      if (key === seq.current) error(String(e))
    }
  }
  useEffect(() => {
    if (file) void read(file)
  }, [file])
  async function send() {
    wait(true)
    error('')
    try {
      const result = preview
        ? await request<{ workspace: string }>('/bundles/open', { data })
        : await request<{ workspace: string }>('/imports', {
            data,
            format: format === 'artifact' ? 'jsonl' : format,
            source: append ? state.source : source,
            host,
            user,
            product: 'windows',
            append,
          })
      done(result.workspace)
    } catch (e) {
      error(String(e))
      wait(false)
    }
  }
  return (
    <Dialog title={ru ? 'Импорт доказательств' : 'Import evidence'} close={close}>
      <p>
        {ru
          ? 'Перенесите сюда JSONL или проверенный пакет Blue SOC. Данные остаются на этом компьютере.'
          : 'Drop local JSONL or a reviewed Blue SOC bundle here. Files stay on this computer.'}
      </p>
      <label
        className="drop"
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          e.preventDefault()
          e.stopPropagation()
          void read(e.dataTransfer.files[0])
        }}
      >
        <UploadCloud size={24} />
        {filename || (ru ? 'Выберите файл' : 'Choose a file')}
        <input type="file" id="import-file" onChange={(e) => void read(e.target.files?.[0])} />
      </label>
      {preview ? (
        <>
          <p>{preview}</p>
          <p>
            {ru
              ? 'Контрольные суммы совпали. Проверьте отправителя отдельно. Пакет откроется в новом пространстве.'
              : 'Checksums verified. Confirm the sender separately. Opening creates a fresh workspace.'}
          </p>
        </>
      ) : (
        <>
          {state.workspace.startsWith('local-') && (
            <label>
              <input
                type="checkbox"
                disabled={!state.can_create}
                checked={append}
                onChange={(e) => setAppend(e.target.checked)}
              />{' '}
              {ru ? 'Добавить в это пространство' : 'Append to this workspace'}
            </label>
          )}
          <label>
            {ru ? 'Формат данных' : 'Input format'}{' '}
            <select
              value={format}
              onChange={(e) => {
                setFormat(e.target.value)
                void read(lastFile.current, e.target.value)
              }}
            >
              <option value="jsonl">Blue SOC JSONL</option>
              <option value="sysmon">Sysmon JSONL</option>
              <option value="wazuh">Wazuh JSONL</option>
              <option value="auth">
                {ru ? 'Журнал SSH Linux · RFC3339' : 'Linux SSH log · RFC3339'}
              </option>
              <option value="zeek">Zeek conn JSONL</option>
              <option value="suricata">{ru ? 'Оповещения Suricata EVE' : 'Suricata EVE alerts'}</option>
              <option value="cloudtrail">CloudTrail JSONL</option>
              <option value="artifact">
                {ru ? 'Метаданные файла и SHA-256' : 'Artifact metadata and SHA-256'}
              </option>
            </select>
          </label>
          <div className="formrow">
            <label>
              {ru ? 'Источник' : 'Source'}
              <input
                value={append ? state.source : source}
                disabled={append}
                onChange={(e) => src(e.target.value)}
              />
            </label>
            <label>
              {ru ? 'Узел по умолчанию' : 'Default host'}
              <input value={host} onChange={(e) => setHost(e.target.value)} />
            </label>
            <label>
              {ru ? 'Пользователь по умолчанию' : 'Default user'}
              <input value={user} onChange={(e) => setUser(e.target.value)} />
            </label>
          </div>
          {format === 'artifact' ? (
            <>
              <p>
                {ru
                  ? 'Импортируются только имя, размер, время изменения и SHA-256 файла. Время из метаданных может быть неточным.'
                  : 'Only the file name, size, last-modified time and SHA-256 are imported. The timestamp is file metadata, which may be inaccurate.'}
              </p>
              <pre>{data}</pre>
            </>
          ) : (
            <p>
              {ru
                ? 'В каждой строке Blue SOC JSONL нужны ts и kind. Можно задать host, user и product. По умолчанию product имеет значение windows.'
                : 'For Blue SOC JSONL, each line requires ts and kind. Rows can override host, user and product. The default product is windows.'}
            </p>
          )}
        </>
      )}
      {err && <p role="alert">{err}</p>}
      <button disabled={!data || busy} className="primary" onClick={send}>
        {busy
          ? ru
            ? 'Открываем…'
            : 'Opening…'
          : preview
            ? ru
              ? 'Открыть пространство'
              : 'Open workspace'
            : ru
              ? 'Импортировать события'
              : 'Import events'}
      </button>
    </Dialog>
  )
}
export function Export({ test, close }: { test: Test; close: () => void }) {
  // A different test must never inherit the previous file or its labels, even for one render.
  return <ExportDialog key={test.id} id={test.id} close={close} />
}

type BundlePreview = {
  service: boolean
  data: string
  formatted: string
  positive: string[]
  negative: string[]
}

const currentMapping = 'event-attrs/2'
const rc3Mapping = 'event-attrs/1'

function ExportDialog({ id, close }: { id: string; close: () => void }) {
  const ru = useRussian()
  const [preview, setPreview] = useState<BundlePreview>()
  const [mapping, setMapping] = useState(currentMapping)
  const [compatible, setCompatible] = useState<boolean>()
  const [err, error] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    request<{ data: string; supports_rc3: boolean }>(
      '/bundles/preview',
      { id, mapping },
      'POST',
      {},
      controller.signal,
    )
      .then(({ data, supports_rc3 }) => {
        if (controller.signal.aborted) return
        const bundle = JSON.parse(data)
        if (
          bundle.manifest?.version !== 2 ||
          bundle.manifest?.mapping !== mapping ||
          typeof supports_rc3 !== 'boolean' ||
          (mapping === rc3Mapping && !supports_rc3)
        )
          throw new Error(
            ru
              ? 'Версия полей не соответствует выбору.'
              : 'The export does not match the selected mapping.',
          )
        const { positive, negative } = bundle.case
        if (
          ![positive, negative].every(
            (ids) => Array.isArray(ids) && ids.every((value) => typeof value === 'string'),
          ) ||
          !positive.length
        )
          throw new Error(ru ? 'Неверные ожидаемые совпадения в пакете.' : 'Invalid bundle expectations')
        setCompatible(supports_rc3)
        setPreview({
          data,
          formatted: JSON.stringify(bundle, null, 2),
          positive,
          negative,
          service: bundle.case.events?.[0]?.product === 'bluesoc-service',
        })
      })
      .catch((e) => {
        if (!controller.signal.aborted) error(e instanceof Error ? e.message : String(e))
      })
    return () => controller.abort()
  }, [id, mapping])
  function download(data: string) {
    const url = URL.createObjectURL(new Blob([data], { type: 'application/json' }))
    const a = document.createElement('a')
    a.href = url
    const name = preview?.service ? 'service-case-v2' : 'case-' + id
    a.download = name + (mapping === rc3Mapping ? '-rc3' : '') + '.json'
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <Dialog title={ru ? 'Проверка обезличенного экспорта' : 'Review sanitized export'} close={close}>
      {compatible === true && (
        <label>
          {ru ? 'Версия у получателя' : 'Recipient version'}
          <select
            value={mapping}
            disabled={!preview && !err}
            onChange={(e) => {
              setPreview(undefined)
              error('')
              setMapping(e.target.value)
            }}
          >
            <option value={currentMapping}>
              {ru ? 'Текущая сборка' : 'Current build'} · {currentMapping}
            </option>
            <option value={rc3Mapping}>
              {ru ? 'Ранняя RC3' : 'Earlier RC3'} · {rc3Mapping}
            </option>
          </select>
        </label>
      )}
      {compatible === false && (
        <p>
          {ru
            ? 'Правило шлюза требует event-attrs/2. В ранней RC3 такое дело не откроется.'
            : 'Gateway rules require event-attrs/2. Earlier RC3 builds cannot open this case.'}
        </p>
      )}
      {err ? (
        <div role="alert">
          <strong>
            {ru ? 'Тест сохранён. Экспорт недоступен.' : 'Regression saved. Export unavailable.'}
          </strong>
          <p>{err}</p>
          <p>
            {ru
              ? 'Закройте окно и откройте раздел «Тесты», чтобы запустить сохранённый тест в этой рабочей области.'
              : 'Close this dialog and open Tests to run the saved regression in this workspace.'}
          </p>
        </div>
      ) : preview ? (
        <>
          <p>
            {ru ? 'Тест сохранён. Обязательные совпадения' : 'Regression saved. Required matches'} ·{' '}
            {preview.positive.join(', ')}. {ru ? 'Исключённые совпадения' : 'Excluded matches'} ·{' '}
            {preview.negative.join(', ') || (ru ? 'нет' : 'none')}.
          </p>
          <p>
            {preview.service
              ? ru
                ? 'Сервис, маршруты, ресурсы и ID запросов заменены локальными метками. Перед загрузкой проверьте время UTC, методы, коды ответов, задержки, результаты входа и решения шлюза.'
                : 'The service, routes, resources and request IDs use case-local labels. Review UTC times, methods, status codes, latencies, sign-in outcomes and gateway decisions before downloading.'
              : ru
                ? 'Исходные журналы, заметки, имена узлов и пользователей исключены. Перед загрузкой проверьте отметки UTC, имена программ, правило и ID событий.'
                : 'Raw logs, notes and original host and user names are excluded. Review UTC times, executable names, rule and event IDs before downloading.'}
          </p>
          <pre>{preview.formatted}</pre>
          <button className="primary" onClick={() => download(preview.data)}>
            <Download size={15} /> {ru ? 'Скачать пакет' : 'Download bundle'}
          </button>
        </>
      ) : (
        <p role="status">
          {ru
            ? 'Тест сохранён. Проверяем обезличенные данные…'
            : 'Regression saved. Checking the sanitized export…'}
        </p>
      )}
    </Dialog>
  )
}
type RunResult = {
  pass: boolean
  matches: string[]
  missed: string[]
  unexpected: string[]
}

function SavedTest({
  test,
  role,
  review,
  impact,
}: {
  impact: ImpactScope
  test: Test
  role: State['role']
  review: (test: Test) => void
}) {
  const ru = useRussian()
  const { admin, canEdit } = permissions(role)
  const [draft, edit] = useState(test.rule)
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const [result, show] = useState<{ report: RunResult; candidate: boolean }>()
  const none = ru ? 'нет' : 'none'
  const update = (value: string) => {
    edit(value)
    show(undefined)
    setError('')
  }
  async function run(candidate = false) {
    if (running) return
    setRunning(true)
    setError('')
    show(undefined)
    try {
      const report = await request<RunResult>(
        '/tests/' + test.id + '/run',
        candidate ? { rule: draft } : {},
      )
      show({ report, candidate })
    } catch (e) {
      setError(ruleDiagnostic(e instanceof Error ? e.message : String(e), ru))
    } finally {
      setRunning(false)
    }
  }
  const report = result?.report
  const unlabeled = report ? unlabeledMatches(report.matches, test) : []
  return (
    <article className="saved-test">
      <div className="spread">
        <h3>
          <FlaskConical size={16} /> {test.case_id.slice(0, 12)} · {test.id.slice(0, 8)}
        </h3>
        {canEdit && (
          <div className="test-actions">
            <button className="primary" disabled={running} onClick={() => void run()}>
              <Play size={14} /> {ru ? 'Запустить тест' : 'Run test'}
            </button>
            {admin && (
              <button onClick={() => review(test)}>{ru ? 'Проверить экспорт' : 'Review export'}</button>
            )}
          </div>
        )}
      </div>
      <p>
        {ru ? 'Обязательные' : 'Required'} · <code>{test.positive.join(', ')}</code> &nbsp;{' '}
        {ru ? 'Исключённые' : 'Excluded'} · <code>{test.negative.join(', ') || none}</code>
      </p>
      <div role="status">
        {running && (ru ? 'Сверяем с сохранёнными событиями…' : 'Checking frozen evidence…')}
        {report && (
          <div className="test-result" data-result={report.pass ? 'pass' : 'fail'}>
            <span>
              {result.candidate
                ? ru
                  ? 'Черновик'
                  : 'Draft'
                : ru
                  ? 'Сохранённое правило'
                  : 'Saved rule'}
            </span>
            <strong>
              {report.pass ? (ru ? 'Пройден' : 'Passed') : ru ? 'Не пройден' : 'Failed'} ·{' '}
              {report.matches.join(', ') || none}
            </strong>
            {!!report.missed.length && (
              <div>
                {ru ? 'Пропущены' : 'Missed'} · {report.missed.join(', ')}
              </div>
            )}
            {!!report.unexpected.length && (
              <div>
                {ru ? 'Лишние совпадения' : 'Unexpected'} · {report.unexpected.join(', ')}
              </div>
            )}
            {!!unlabeled.length && (
              <div>
                {ru
                  ? 'Совпадения без метки не влияют на результат'
                  : 'Unlabeled matches do not affect the result'}{' '}
                · {unlabeled.join(', ')}
              </div>
            )}
          </div>
        )}
      </div>
      {error && <p role="alert">{error}</p>}
      <details>
        <summary>{ru ? 'Сохранённое правило' : 'Saved rule'}</summary>
        <pre>{test.rule}</pre>
      </details>
      {canEdit && (
        <details>
          <summary>{ru ? 'Проверить правку' : 'Try a revision'}</summary>
          <p>
            {ru
              ? 'Правка действует только в этом тесте. Правило и сохранённые события останутся без изменений.'
              : 'The draft runs on the original evidence. It leaves your saved test and active detections unchanged.'}
          </p>
          <textarea
            aria-label={ru ? 'Черновик правила' : 'Draft rule'}
            spellCheck={false}
            disabled={running}
            rows={14}
            value={draft}
            onChange={(e) => update(e.currentTarget.value)}
          />
          <div className="test-actions">
            <button disabled={running || !draft.trim()} onClick={() => void run(true)}>
              <Play size={14} />
              {ru ? 'Проверить черновик' : 'Test draft'}
            </button>
            <button disabled={running || draft === test.rule} onClick={() => update(test.rule)}>
              {ru ? 'Вернуть сохранённый текст' : 'Restore saved rule'}
            </button>
          </div>
          <ImpactPanel {...impact} caseID={test.case_id} testID={test.id} draft={draft} />
        </details>
      )}
    </article>
  )
}

export function Tests({ state, review, revoke, done }: ImpactScope & { review: (test: Test) => void }) {
  const ru = useRussian()
  const { canEdit } = permissions(state.role)
  return (
    <section className="sheet">
      <h1>{ru ? 'Тесты обнаружения' : 'Detection tests'}</h1>
      {canEdit ? (
        <p>
          {ru
            ? 'Запустите сохранённую версию на исходных событиях или проверьте следующую правку. Чтобы добавить тест, откройте инцидент и выберите «Сравнить правила».'
            : 'Run a saved revision against its frozen case evidence or try a new draft. To add a test, open an incident and choose Compare rules.'}
        </p>
      ) : (
        <p>
          {ru
            ? 'Вам доступен просмотр тестов и ожидаемых совпадений.'
            : 'Saved tests are read only for your role. Open a rule to inspect its expected matches.'}
        </p>
      )}
      {state.role !== 'viewer' && <ImpactHistory {...{ state, revoke, done }} />}
      {!state.tests.length && <p>{ru ? 'Сохранённых тестов пока нет.' : 'No saved tests yet.'}</p>}
      {state.tests.map((test) => (
        <SavedTest
          key={state.workspace + '-' + test.id}
          test={test}
          role={state.role}
          review={review}
          impact={{ state, revoke, done }}
        />
      ))}
    </section>
  )
}
