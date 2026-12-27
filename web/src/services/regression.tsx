import { useState } from 'react'
import type { Test } from '../api'
import { Export } from '../transfer'
import { useRussian } from '../language'
import { failure, post, useAction, useRead } from './client'
import { regressionReason } from './daily'
import { eventLink, servicePath, translate } from './model'
import type { Props } from './types'

type Guide = {
  available: boolean
  reason: string
  rule: string
  wrong_rule: string
  snapshot: string
  positive: number
  negative: number
}
type Check = { pass: boolean; matches: string[]; missed: string[]; unexpected: string[] }
type Saved = { test: Test; passed: boolean }
type Scope = { workspace: string; service: string; evidence: string[] }

function ResultRecords({
  workspace,
  service,
  evidence,
  label,
  ids,
}: Scope & { label: string; ids?: string[] }) {
  const t = translate(useRussian())
  if (!ids?.length) return null
  const allowed = new Set(evidence)
  return (
    <details className="svc-daily-results">
      <summary>
        {label} · {ids.length}
      </summary>
      <small>{t('Open evidence in a new tab', 'Открыть запись в новой вкладке')}</small>
      <ul>
        {ids.map((id) => {
          const href = allowed.has(id) && eventLink(workspace, service, id)
          return (
            <li key={id}>
              {href ? (
                <a href={href} target="_blank" rel="noreferrer">
                  <code>{id}</code>
                </a>
              ) : (
                <code>{id}</code>
              )}
            </li>
          )
        })}
      </ul>
    </details>
  )
}

function supported(guide: Guide) {
  return (
    /^[a-f0-9]{64}$/.test(guide.snapshot) &&
    !!guide.rule &&
    [guide.positive, guide.negative].every((value) => Number.isSafeInteger(value) && value > 0)
  )
}

function matchesGuide(test: Test, incident: string, guide: Guide) {
  return (
    !!test?.id &&
    test.case_id === incident &&
    test.rule === guide.rule &&
    test.snapshot === guide.snapshot &&
    test.positive?.length === guide.positive &&
    test.negative?.length === guide.negative
  )
}

// Reuse the same test runner and sanitized export as the existing case editor.
export function Regression({
  service,
  incident,
  apiIssue,
  evidence,
  compare,
  state,
  onAccessRevoked,
  onRefresh,
  go,
}: Props & {
  service: string
  incident: string
  apiIssue: boolean
  evidence: string[]
  compare?: () => void
}) {
  const t = translate(useRussian())
  const scope = { workspace: state.workspace, service, evidence }
  const [expanded, expand] = useState(false)
  const [revision, bump] = useState(0)
  const [saved, setSaved] = useState<Saved & { guide: Guide }>()
  const [check, show] = useState<Check & { draft: boolean }>()
  const [review, exportFile] = useState(false)
  const path = servicePath(service) + '/cases/' + encodeURIComponent(incident) + '/regression'
  const result = useRead<Guide>(
    expanded && !saved ? path : '',
    onAccessRevoked,
    revision,
    0,
    JSON.stringify([path, revision]),
  )
  const action = useAction(onAccessRevoked, () => {})
  const guide = saved?.guide || result?.data
  const test = saved?.test
  const stale = !test && action.status === 409
  function loadGuide() {
    action.clear()
    bump((v) => v + 1)
  }
  function tryRule(wrong: boolean) {
    if (!guide || !test) return
    show(undefined)
    void action.run(
      (signal) =>
        post<Check>(
          '/tests/' + encodeURIComponent(test.id) + '/run',
          wrong ? { rule: guide.wrong_rule } : {},
          signal,
        ),
      (result) => show({ ...result, draft: wrong }),
    )
  }

  return (
    <details
      className="svc-regression"
      onToggle={(e) => {
        if (e.target !== e.currentTarget) return
        const open = e.currentTarget.open
        expand(open)
        if (open && !saved && !action.error && !action.busy) bump((v) => v + 1)
      }}
    >
      <summary>{t('Regression test', 'Регрессионный тест')}</summary>
      <div className="svc-stack">
        {!result && !saved ? (
          <p role="status">{t('Checking case evidence…', 'Проверяем доказательства…')}</p>
        ) : result?.failed || !guide || (guide.available && !supported(guide)) ? (
          <p role="alert">
            {t('Regression is unavailable.', 'Регрессия недоступна.')}{' '}
            <button onClick={loadGuide}>{t('Retry', 'Повторить')}</button>
          </p>
        ) : !guide.available ? (
          <p>{regressionReason(guide.reason, t)}</p>
        ) : (
          <>
            <p>
              {apiIssue
                ? t(
                    'Check gateway 5xx responses against 2xx controls on the same route. Both have matching application records. The filter tests individual events. Live detection also evaluates requests and latency over time. Running a draft leaves detection unchanged.',
                    'Сравните ответы шлюза 5xx с контрольными ответами 2xx на том же маршруте. Для обеих групп есть связанные записи приложения. Фильтр проверяет отдельные события. При обнаружении инцидента система также оценивает запросы и задержки за интервал. Проверка черновика не меняет обнаружение.',
                  )
                : t(
                    'This test checks whether a filter identifies confirmed application refusals. Live detection also pairs proxy and application records and checks how the refusal share changed. Running a draft leaves detection unchanged.',
                    'Тест проверяет фильтр подтверждённых отказов в журнале приложения. Для обнаружения инцидента система также связывает записи приложения и прокси и оценивает рост доли отказов. Проверка черновика не меняет обнаружение.',
                  )}
            </p>
            {!test && !stale && (
              <p>
                {t('Expected matches', 'Ожидаемые совпадения')} · {guide.positive} ·{' '}
                {t('Expected exclusions', 'Ожидаемые исключения')} · {guide.negative}
              </p>
            )}
            <details>
              <summary>{t('Rule under test', 'Проверяемое правило')}</summary>
              <pre>{guide.rule}</pre>
              <p>
                {t('Evidence snapshot', 'Снимок доказательств')} · <code>{guide.snapshot}</code>
              </p>
            </details>
            {!test ? (
              <button
                type="button"
                disabled={action.busy || !!action.error}
                onClick={() =>
                  void action.run(
                    (signal) => post<Saved>(path, { snapshot: guide.snapshot }, signal),
                    (saved) => {
                      if (!matchesGuide(saved.test, incident, guide))
                        throw Error('Unexpected regression result')
                      setSaved({ ...saved, guide })
                      onRefresh({
                        ...state,
                        tests: [
                          saved.test,
                          ...(state.tests || []).filter((x) => x.id !== saved.test.id),
                        ],
                      })
                    },
                  )
                }
              >
                {t('Save regression test', 'Сохранить регрессионный тест')}
              </button>
            ) : (
              <>
                <p role="status">
                  {t('Saved test', 'Тест сохранён')} · <code>{test.id}</code> ·{' '}
                  {saved.passed ? t('Passed', 'Пройден') : t('Failed', 'Не пройден')}
                </p>
                <p>
                  {t('Required', 'Обязательные')} {test.positive?.length} ·{' '}
                  {t('Excluded', 'Исключённые')} {test.negative?.length}
                </p>
                <div className="svc-actions">
                  {guide.wrong_rule && (
                    <button type="button" disabled={action.busy} onClick={() => tryRule(true)}>
                      {t('Try a nonmatching draft', 'Проверить неверный черновик')}
                    </button>
                  )}
                  <button type="button" disabled={action.busy} onClick={() => tryRule(false)}>
                    {t('Run saved rule', 'Запустить сохранённое правило')}
                  </button>
                  {compare && (
                    <button type="button" disabled={action.busy} onClick={compare}>
                      {t('Check impact', 'Проверить изменения')}
                    </button>
                  )}
                  {state.role === 'local' && (
                    <button type="button" onClick={() => exportFile(true)}>
                      {t('Review sanitized export', 'Проверить обезличенный экспорт')}
                    </button>
                  )}
                  <button type="button" onClick={() => go('Tests')}>
                    {t('Open Tests', 'Открыть тесты')}
                  </button>
                </div>
                {check && (
                  <div role="status">
                    {check.draft
                      ? t('Draft result', 'Результат черновика')
                      : t('Saved rule result', 'Результат сохранённого правила')}{' '}
                    ·{' '}
                    <strong data-tone={check.pass ? 'ok' : 'warn'}>
                      {check.pass ? t('Passed', 'Пройден') : t('Failed', 'Не пройден')}
                    </strong>
                    <ResultRecords {...scope} label={t('Missed', 'Пропущены')} ids={check.missed} />
                    <ResultRecords
                      {...scope}
                      label={t('Unexpected', 'Лишние совпадения')}
                      ids={check.unexpected}
                    />
                    <ResultRecords {...scope} label={t('Matched', 'Совпадения')} ids={check.matches} />
                  </div>
                )}
                {review && <Export test={test} close={() => exportFile(false)} />}
              </>
            )}
          </>
        )}
        {stale ? (
          <p role="alert">
            {t(
              'The evidence changed before saving. Review the current examples before confirming again.',
              'Состав доказательств изменился до сохранения. Сверьте новые примеры перед повторным подтверждением.',
            )}{' '}
            <button onClick={loadGuide}>{t('Review current evidence', 'Проверить новые данные')}</button>
          </p>
        ) : (
          action.error && (
            <p role="alert">
              {failure(t)}{' '}
              <button onClick={() => go('Tests')}>{t('Open Tests', 'Открыть тесты')}</button>
            </p>
          )
        )}
      </div>
    </details>
  )
}
