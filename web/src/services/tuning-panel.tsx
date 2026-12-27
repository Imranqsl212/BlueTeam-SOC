import { useEffect, useState } from 'react'
import { useRussian } from '../language'
import { post, useAction } from './client'
import { stamp, translate, type Text } from './model'
import { ruleName } from './signals'
import {
  applied,
  applyRequest,
  compareRows,
  defaults,
  parseMinimums,
  previewRequest,
  profileDraft,
  sameMinimums,
  validComparison,
  validProfile,
  type Comparison,
  type ComparisonRow,
  type ProfileDraft,
  type Settings,
} from './tuning'

type Props = {
  service: string
  path: string
  current: Settings
  manage: boolean
  reload: (saved?: Settings) => void
  revoke: () => void
}

function reason(row: ComparisonRow, t: Text) {
  if (row.training) return t('Standard thresholds', 'Стандартные пороги')
  switch (row.reason) {
    case 'raised_minimum':
      return t('Higher minimum', 'Минимум повышен')
    case 'lowered_minimum':
      return t('Lower minimum', 'Минимум понижен')
    case 'unchanged':
      return t('Same outcome', 'Результат не меняется')
    default:
      return row.reason
  }
}

function RouteOutcomes({ rows, training }: { rows: ComparisonRow[]; training: boolean }) {
  const t = translate(useRussian())
  const { changed, steady, matchingBefore, matchingAfter } = compareRows(rows, training)
  if (training && !steady.length) return null
  const match = (yes: boolean) => (yes ? t('Match', 'Сработает') : t('No match', 'Не сработает'))
  const draw = (r: ComparisonRow, i: number) => (
    <li key={i}>
      <div className="svc-spread">
        <strong>
          {ruleName(r.rule, t)} · <code>{r.route || '—'}</code>
        </strong>
        <span>
          {match(r.before)} → {match(r.after)}
        </span>
      </div>
      <small>
        {t('Requests', 'Запросы')} · {r.requests} · {reason(r, t)}
      </small>
    </li>
  )
  return (
    <section>
      <h4>
        {training ? t('Training records', 'Учебные записи') : t('Service records', 'Записи сервиса')}
      </h4>
      {training && (
        <p>
          {t(
            'Training always uses standard thresholds. These examples cannot measure the effect on service records.',
            'Для учебных записей всегда действуют стандартные пороги. По ним нельзя оценить влияние изменений на сервис.',
          )}
        </p>
      )}
      {!changed.length && !steady.length ? (
        <p className="svc-warn">
          {t(
            'No service windows to compare. There is no measured effect for this change.',
            'Нет интервалов сервиса для сравнения. Влияние изменения не измерено.',
          )}
        </p>
      ) : (
        <>
          <p>
            {t('Matching rule and route pairs', 'Совпадения по правилам и маршрутам')} · {matchingBefore}{' '}
            → {matchingAfter}
          </p>
          {!!changed.length && <ul className="svc-outcomes">{changed.map(draw)}</ul>}
          {!!steady.length && (
            <details>
              <summary>
                {t('Unchanged outcomes', 'Без изменений')} · {steady.length}
              </summary>
              <ul className="svc-outcomes">{steady.map(draw)}</ul>
            </details>
          )}
        </>
      )}
    </section>
  )
}

function ComparisonView({ current, preview }: { current: Settings; preview: Comparison }) {
  const t = translate(useRussian())
  return (
    <>
      <h3>{t('Current → proposed', 'Текущие → предложенные')}</h3>
      <dl className="svc-facts">
        <div>
          <dt>{t('Sign-in refusals', 'Отказы входа')}</dt>
          <dd>
            {current.min_denied} → {preview.min_denied}
          </dd>
        </div>
        <div>
          <dt>{t('5xx responses', 'Ответы 5xx')}</dt>
          <dd>
            {current.min_errors} → {preview.min_errors}
          </dd>
        </div>
      </dl>
      <p>
        {t('Observations', 'Наблюдения')} · {preview.observations}.{' '}
        {t(
          'Each route uses its latest available minute and the preceding minute, independently of the dashboard period.',
          'Для каждого маршрута используются последняя доступная минута и минута до неё независимо от периода на панели.',
        )}
      </p>
      {preview.truncated && (
        <p className="svc-warn">
          {t(
            'Only part of the available history was compared. These results may omit changes.',
            'Сравнение охватывает только часть истории. Некоторые изменения могли не попасть в результат.',
          )}
        </p>
      )}
      <RouteOutcomes rows={preview.rows} training={false} />
      <RouteOutcomes rows={preview.rows} training />
      <small>
        {t('Review expires', 'Сравнение действительно до')} ·{' '}
        <time dateTime={preview.expires_at}>{stamp(preview.expires_at)}</time>
      </small>
    </>
  )
}

function Editor({ current, manage, service, path, revoke, reload }: Props) {
  const t = translate(useRussian())
  const [base, edit] = useState<ProfileDraft>()
  const [preview, show] = useState<Comparison>()
  const [confirmed, confirm] = useState(false)
  const [expired, expire] = useState(false)
  const [saving, save] = useState(false)
  const action = useAction(revoke, () => {})
  const draft = base || profileDraft(current)
  const candidate = parseMinimums(draft)
  const proposal = previewRequest(current, draft, manage)
  const stale = draft.revision !== current.revision || action.status === 409
  const blocked = action.busy || stale || !!action.error
  useEffect(() => {
    if (!preview) return
    const delay = Date.parse(preview.expires_at) - Date.now()
    const timer = window.setTimeout(() => expire(true), Math.max(0, delay))
    return () => window.clearTimeout(timer)
  }, [preview])

  function change(value: ProfileDraft) {
    if (blocked) return
    edit(value)
    show(undefined)
    confirm(false)
    expire(false)
  }
  function compare() {
    if (blocked || !proposal) return
    change(draft)
    save(false)
    void action.run(
      (signal) => post<Comparison>(path + '/preview', proposal, signal),
      (value) => {
        if (!validComparison(proposal, value)) throw new Error('Unexpected comparison')
        show(value)
      },
    )
  }
  function apply() {
    if (blocked || expired || !proposal) return
    const body = applyRequest(proposal, preview, confirmed, Date.now())
    if (!body) {
      expire(true)
      return
    }
    save(true)
    confirm(false)
    void action.run(
      (signal) => post<{ scoped: boolean; tuning: Settings }>(path + '/apply', body, signal),
      (response) => {
        if (response.scoped !== true || !applied(proposal, response.tuning))
          throw new Error('Unconfirmed revision')
        reload(response.tuning)
      },
    )
  }

  return (
    <div className="svc-stack">
      <form
        className="svc-stack"
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          compare()
        }}
      >
        <div className="svc-fields">
          <label>
            {t('Minimum sign-in refusals', 'Минимум отказов входа')} (4–20)
            <input
              type="number"
              inputMode="numeric"
              min="4"
              max="20"
              step="1"
              required
              disabled={blocked}
              value={draft.denied}
              onChange={(e) => change({ ...draft, denied: e.target.value })}
            />
          </label>
          <label>
            {t('Minimum 5xx responses', 'Минимум ответов 5xx')} (3–20)
            <input
              type="number"
              inputMode="numeric"
              min="3"
              max="20"
              step="1"
              required
              disabled={blocked}
              value={draft.errors}
              onChange={(e) => change({ ...draft, errors: e.target.value })}
            />
          </label>
        </div>
        {!candidate && (
          <p role="alert">
            {t(
              'Use a whole number within each displayed range.',
              'Введите целые числа в указанных пределах.',
            )}
          </p>
        )}
        <div className="svc-actions">
          <button className={preview ? '' : 'primary'} disabled={blocked || !proposal}>
            {t('Compare thresholds', 'Сравнить пороги')}
          </button>
          <button
            type="button"
            disabled={blocked || !!(candidate && sameMinimums(candidate, current))}
            onClick={() => change(profileDraft(current))}
          >
            {t('Keep current values', 'Вернуть текущие значения')}
          </button>
          <button
            type="button"
            disabled={blocked || !!(candidate && sameMinimums(candidate, defaults))}
            onClick={() => change(profileDraft({ ...defaults, revision: current.revision }))}
          >
            {t('Use defaults', 'Подставить стандартные')}
          </button>
        </div>
      </form>
      {stale || action.error ? (
        <p role="alert">
          {stale
            ? t(
                'The profile or comparison changed. Read the current thresholds and compare again.',
                'Профиль или сравнение изменились. Сверьте текущие пороги и повторите сравнение.',
              )
            : saving
              ? t(
                  'The server did not confirm the new profile. Check its current revision before trying again.',
                  'Сервер не подтвердил новый профиль. Проверьте действующую версию перед повтором.',
                )
              : t(
                  'The comparison is unavailable. Review the current profile before trying again.',
                  'Сравнение недоступно. Проверьте текущий профиль перед повтором.',
                )}{' '}
          <button onClick={() => reload()}>{t('Reload thresholds', 'Обновить пороги')}</button>
        </p>
      ) : (
        preview &&
        proposal && (
          <section className="svc-source svc-stack">
            <ComparisonView current={current} preview={preview} />
            {expired ? (
              <p role="status" className="svc-warn">
                {t(
                  'The comparison expired. Compare again before applying.',
                  'Срок сравнения истёк. Перед применением повторите сравнение.',
                )}
              </p>
            ) : (
              <>
                <p>
                  {t(
                    'Only future live records and imports will use this profile. Existing incidents stay open. The gateway policy is unchanged.',
                    'Профиль будет действовать на новые записи потока и импорты. Открытые дела сохранятся. Политика шлюза не изменится.',
                  )}
                </p>
                <label className="svc-check">
                  <input
                    type="checkbox"
                    checked={confirmed}
                    disabled={blocked}
                    onChange={(e) => confirm(e.target.checked)}
                  />
                  {t('I reviewed these thresholds for', 'Я проверил пороги для сервиса')} {service}.
                </label>
                <button
                  type="button"
                  className="primary"
                  disabled={blocked || !confirmed}
                  onClick={apply}
                >
                  {t('Apply thresholds', 'Применить пороги')}
                </button>
              </>
            )}
          </section>
        )
      )}
      {action.busy && (
        <p role="status">
          {saving ? t('Saving thresholds…', 'Сохраняем пороги…') : t('Comparing…', 'Сравниваем…')}
        </p>
      )}
    </div>
  )
}

export function TuningPanel(props: Props) {
  const { current, manage } = props
  const t = translate(useRussian())
  if (!validProfile(current))
    return <p role="alert">{t('Current thresholds unavailable.', 'Текущие пороги недоступны.')}</p>
  return (
    <details className="svc-tuning">
      <summary>
        {t('Detection thresholds', 'Пороги срабатывания')} · {t('Refusals', 'Отказы')}{' '}
        {current.min_denied} · 5xx {current.min_errors}
      </summary>
      <div className="svc-stack">
        <p>
          {t(
            'Raising a minimum can reduce alerts and hide smaller changes. Required shares, time windows and latency checks stay the same. Training uses defaults of 4 refusals and 3 errors.',
            'Повышение минимума может сократить число сигналов и скрыть небольшие изменения. Доли, интервалы и проверка задержки сохраняются. Для обучения используются стандартные пороги в 4 отказа и 3 ошибки.',
          )}
        </p>
        <p>
          {t('Current revision', 'Текущая версия')} · <code>{current.revision}</code>
          {current.actor && <> · {current.actor}</>}
          {current.changed_at && <> · {stamp(current.changed_at)}</>}
        </p>
        {manage && current.can_change === true ? (
          <Editor {...props} />
        ) : (
          <p>
            {t(
              'Only the local operator or a service administrator can change thresholds.',
              'Изменить пороги может администратор сервиса или локальный оператор.',
            )}
          </p>
        )}
      </div>
    </details>
  )
}
