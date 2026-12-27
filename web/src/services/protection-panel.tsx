import { LabGuide } from './connection-guide'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, CircleAlert, ShieldCheck, ShieldQuestion } from 'lucide-react'
import { useRussian } from '../language'
import { post, useAction, useRead } from './client'
import { stamp, translate, type Text } from './model'
import {
  confirmation,
  equivalentWindows,
  protectionMode,
  sameConfirmation,
  validTarget,
  type Confirmation,
  type Decision,
  type Protection,
} from './protection'
import {
  Controls,
  Effects,
  History,
  actionLabel,
  duration,
  modeLabel,
  protectionPath,
  statusLabel,
} from './protection-view'
import { explain, signalName, trainingPrefix } from './signals'
import type { Detail, Incident } from './types'
import './protection.css'

export type ReadProps = {
  detail: Detail
  refresh: number
  retry: () => void
  revoke: () => void
}

type Props = ReadProps & {
  selected: string
  allowObservation: boolean
  choose: (id: string) => void
  inspect: (id: string) => void
}

function decisionName(decision: Decision, t: Text) {
  return {
    propose: t('Propose limit', 'Предложить ограничение'),
    approve: t('Approve and apply', 'Согласовать и применить'),
    rollback: t('Roll back limit', 'Отменить ограничение'),
    cancel: t('Cancel proposal', 'Отозвать предложение'),
  }[decision]
}

function scopeText(decision: Decision, t: Text) {
  return {
    propose: t(
      'This submits the plan for approval. Traffic continues under the current policy.',
      'Предложение поступит на согласование. Текущая политика обработки запросов сохранится.',
    ),
    approve: t(
      'The lab gateway will limit this route to one request per second per client address. Extra requests may receive HTTP 429, including legitimate requests.',
      'Шлюз стенда разрешит один запрос в секунду с каждого адреса клиента на этом маршруте. Дополнительные запросы, в том числе обычные, могут получить HTTP 429.',
    ),
    rollback: t(
      'Return this exact operation to observation. A newer administrator policy must be preserved.',
      'Верните эту операцию в режим наблюдения. Более поздняя политика администратора должна сохраниться.',
    ),
    cancel: t(
      'Withdraw this pending proposal. The gateway policy will stay unchanged.',
      'Отзовите ожидающее предложение. Политика шлюза останется без изменений.',
    ),
  }[decision]
}

function reviewMode(data: Protection) {
  return data.proposal?.status === 'pending'
}

function Review({
  plan,
  valid,
  submit,
  close,
  busy,
}: {
  plan: Confirmation
  valid: boolean
  submit: () => void
  close: () => void
  busy: boolean
}) {
  const t = translate(useRussian())
  const [confirmed, consent] = useState(false)
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const element = dialog.current
    element?.showModal()
    return () => element?.close()
  }, [])
  return (
    <dialog
      ref={dialog}
      className="svc-dialog"
      aria-labelledby="svc-review"
      onCancel={(event) => {
        event.preventDefault()
        if (!busy) close()
      }}
    >
      <div className="svc-stack">
        <h2 id="svc-review">{decisionName(plan.decision, t)}</h2>
        <p>{scopeText(plan.decision, t)}</p>
        <dl className="svc-facts">
          <div>
            <dt>{t('Service', 'Сервис')}</dt>
            <dd>{plan.service}</dd>
          </div>
          <div>
            <dt>{t('Environment', 'Среда')}</dt>
            <dd>{plan.environment}</dd>
          </div>
          <div>
            <dt>{t('Route', 'Маршрут')}</dt>
            <dd>
              <code>{plan.route}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Duration', 'Длительность')}</dt>
            <dd>{duration(plan.seconds, t)}</dd>
          </div>
        </dl>
        <dl className="svc-values">
          <div>
            <dt>{t('Profile', 'Профиль')}</dt>
            <dd>
              <code>{plan.profile}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Current policy version', 'Текущая версия политики')}</dt>
            <dd>
              <code>{plan.policy}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Incident', 'Инцидент')}</dt>
            <dd>
              <code>{plan.caseID}</code> · {t('Evidence revision', 'Версия доказательств')}{' '}
              {plan.evidence}
            </dd>
          </div>
          {plan.proposer && (
            <div>
              <dt>{t('Proposed by', 'Предложил')}</dt>
              <dd>{plan.proposer}</dd>
            </div>
          )}
          {plan.operation && (
            <div>
              <dt>{t('Operation', 'Операция')}</dt>
              <dd>
                <code>{plan.operation}</code>
              </dd>
            </div>
          )}
          {plan.reason && (
            <div>
              <dt>{t('Reason', 'Основание')}</dt>
              <dd>{plan.reason}</dd>
            </div>
          )}
        </dl>
        {plan.decision === 'approve' && (
          <p>
            {t(
              'Rollback requires a verified active limit and current permission. The running gateway worker attempts local removal at expiry, even when the panel is unavailable.',
              'Для отмены нужны подтверждённое активное ограничение и действующее разрешение. По истечении срока работающий исполнитель шлюза попытается снять ограничение локально, даже если панель недоступна.',
            )}
          </p>
        )}
        {!valid ? (
          <p role="alert">
            {t(
              'The proposal, access or policy changed. Close and review the current state.',
              'Предложение, доступ или политика изменились. Закройте окно и проверьте текущее состояние.',
            )}
          </p>
        ) : (
          <label className="svc-check">
            <input
              type="checkbox"
              disabled={busy}
              checked={confirmed}
              onChange={(e) => consent(e.target.checked)}
            />
            {t(
              'I confirm this exact action for the named service and route.',
              'Подтверждаю выбранное действие для указанного сервиса и маршрута.',
            )}
          </label>
        )}
        <div className="svc-actions">
          <button type="button" disabled={busy} onClick={close}>
            {t('Back', 'Назад')}
          </button>
          <button
            type="button"
            disabled={busy || !valid || !confirmed}
            className="primary"
            onClick={submit}
          >
            {busy
              ? t('Waiting for receipt…', 'Ожидаем ответ…')
              : t('Confirm decision', 'Подтвердить решение')}
          </button>
        </div>
      </div>
    </dialog>
  )
}

function Plan({
  data,
  issue,
  review,
  now,
  inspect,
  locked,
}: {
  data: Protection
  issue?: Incident
  review: (decision: Decision) => Confirmation | undefined
  now: number
  inspect: (id: string) => void
  locked: boolean
}) {
  const ru = useRussian()
  const t = translate(ru)
  const p = data.proposal
  const preview = data.preview
  const explanation = issue && explain(issue, ru)
  return (
    <section className="svc-panel svc-stack">
      <header className="svc-spread">
        <h2>{t('Login rate limit', 'Ограничение частоты входа')}</h2>
        {(issue || p) && (
          <button
            className="ghost"
            data-case-entry={issue?.id || p!.case_id}
            onClick={() => inspect(issue?.id || p!.case_id)}
          >
            {t('Open incident', 'Открыть инцидент')}
            <ArrowRight size={15} />
          </button>
        )}
      </header>
      <p>
        {t(
          'One request per second per client address. An extra request can receive HTTP 429. Only this lab route is eligible.',
          'Один запрос в секунду с каждого адреса клиента. Следующий запрос может получить HTTP 429. Действие доступно только для этого маршрута стенда.',
        )}
      </p>
      {issue && explanation && (
        <p>
          <strong>{trainingPrefix(issue, t)}</strong>
          {explanation.reason}
        </p>
      )}
      <dl className="svc-facts">
        <div>
          <dt>{t('Route', 'Маршрут')}</dt>
          <dd>
            <code>{data.route}</code>
          </dd>
        </div>
        <div>
          <dt>{t('Duration', 'Длительность')}</dt>
          <dd>{duration(data.duration_seconds, t)}</dd>
        </div>
        {p && (
          <div>
            <dt>{t('Proposal', 'Предложение')}</dt>
            <dd>{statusLabel(p.status, t)}</dd>
          </div>
        )}
        {p?.proposer && (
          <div>
            <dt>{t('Proposed by', 'Предложил')}</dt>
            <dd>{p.proposer}</dd>
          </div>
        )}
        {p?.approver && (
          <div>
            <dt>{t('Approved by', 'Согласовал')}</dt>
            <dd>{p.approver}</dd>
          </div>
        )}
        {p?.status === 'pending' && (
          <div>
            <dt>{t('Approve by', 'Согласовать до')}</dt>
            <dd>{stamp(p.expires_at)}</dd>
          </div>
        )}
      </dl>
      {p?.status === 'pending' && Date.parse(p.expires_at) <= now && (
        <p className="svc-warn">
          {t(
            'The approval window ended. Check the latest decision.',
            'Срок согласования истёк. Проверьте последнее решение.',
          )}
        </p>
      )}
      {p?.status === 'pending' && !data.can_approve && (
        <p>
          {t(
            'A designated approver must confirm this proposal.',
            'Предложение должен подтвердить назначенный согласующий.',
          )}
        </p>
      )}
      {issue && !p && !data.can_propose && (
        <p>
          {t(
            'This incident or role is ineligible for a proposal. You can continue investigating.',
            'Инцидент или роль не допускает предложение. Расследование доступно.',
          )}
        </p>
      )}
      {(!p || reviewMode(data)) && (
        <div className="svc-stack">
          <h3>{t('Preview from observation', 'Прогноз по наблюдениям')}</h3>
          {preview?.enough ? (
            <p>
              {t('Would limit', 'Могло быть ограничено')}{' '}
              <strong>
                {preview.would_limit} / {preview.observed}
              </strong>{' '}
              {t('requests with an observed decision.', 'запросов с зафиксированным решением.')}{' '}
              {t('Total recorded', 'Всего записано')} {preview.requests} · {stamp(preview.from, true)} –{' '}
              {stamp(preview.to, true)} UTC
            </p>
          ) : (
            <p className="svc-warn">
              {t(
                'Too few gateway observations to estimate the impact.',
                'Недостаточно наблюдений шлюза для прогноза.',
              )}
            </p>
          )}
          <p>
            {t(
              'Observation does not block requests. A temporary limit can be rolled back here or expire automatically at the gateway.',
              'Наблюдение не блокирует запросы. Ограничение можно отменить здесь. По истечении срока шлюз снимет его самостоятельно.',
            )}
          </p>
        </div>
      )}
      {!issue && !p && (
        <p>
          {t(
            'Select a related incident to prepare a proposal.',
            'Для подготовки предложения выберите связанный инцидент.',
          )}
        </p>
      )}
      <details>
        <summary>{t('Profile and policy version', 'Профиль и версия политики')}</summary>
        <p>
          <code>{data.profile}</code> · <code>{data.policy?.version || '—'}</code>
        </p>
        {p && (
          <p>
            {t('Proposal ID', 'ID предложения')} · <code>{p.id}</code> · {t('Revision', 'Редакция')}{' '}
            {p.revision}
          </p>
        )}
      </details>
      {!locked && review('propose') && (
        <small>
          {t('Proposing does not change traffic.', 'Предложение не меняет обработку трафика.')}
        </small>
      )}
    </section>
  )
}

export function ProtectionPanel({
  detail,
  selected,
  allowObservation,
  choose,
  inspect,
  refresh,
  retry,
  revoke,
}: Props) {
  const t = translate(useRussian())
  const service = detail.service
  const configured = service.gateway === 'configured'
  const [plan, ask] = useState<Confirmation>()
  const [now, tick] = useState(Date.now)
  const [epoch, advance] = useState(0)
  const [interrupted, unknown] = useState(false)
  const [changed, stale] = useState(false)
  const [observed, setObserved] = useState(false)
  const action = useAction(revoke, () => {
    ask(undefined)
    advance((v) => v + 1)
    retry()
  })
  const path = configured ? protectionPath(service.id, selected) : ''
  const result = useRead<Protection>(path, revoke, refresh, 4000, path + '|' + epoch)
  const data = result?.data
  const p = data?.proposal
  const caseID = selected || p?.case_id || ''
  const issue = detail.cases?.find((i) => i.id === caseID)
  useEffect(() => {
    if (!plan && p?.status !== 'pending' && p?.status !== 'active') return
    tick(Date.now())
    const timer = window.setInterval(() => tick(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [!!plan, p?.status])
  const review = (decision: Decision, at = now) =>
    data
      ? confirmation(decision, data, service, caseID, at, issue?.reason, issue?.case?.version)
      : undefined
  const valid = !!plan && sameConfirmation(plan, review(plan.decision))
  function submit() {
    if (!plan || action.busy) return
    if (!sameConfirmation(plan, review(plan.decision, Date.now()))) {
      ask(undefined)
      stale(true)
      return
    }
    const decision = plan.decision
    setObserved(false)
    // Never show a POST receipt as the effective policy. Hide the old state
    // and require an independent GET, even after an interrupted response.
    unknown(true)
    void action.run(
      (signal) => post<Protection>(protectionPath(service.id) + '/' + decision, plan.body, signal),
      () => unknown(false),
    )
  }
  if (!configured)
    return (
      <section className="svc-panel svc-stack">
        <h2>{t('Observation only', 'Только наблюдение')}</h2>
        <p>
          {t(
            'The managed Nginx adapter is available only for the configured shop in the private lab. A log source cannot apply a limit. An operator must prepare the dedicated gateway separately.',
            'Управляемый Nginx доступен только для настроенного магазина в частном стенде. Источник журналов не применяет ограничения. Выделенный шлюз настраивает администратор отдельно.',
          )}
        </p>
        <LabGuide />
      </section>
    )
  if (!result)
    return <p role="status">{t('Checking the gateway state…', 'Проверяем состояние шлюза…')}</p>
  if (!data || result.failed || !validTarget(data, service, selected))
    return (
      <section className="svc-panel svc-stack">
        <h2>{t('Unconfirmed', 'Не подтверждено')}</h2>
        <p role="alert">
          {t(
            'The gateway state could not be verified. Check the connection before making another decision.',
            'Не удалось проверить состояние шлюза. Проверьте подключение перед новым решением.',
          )}
        </p>
        <button onClick={retry}>{t('Check state', 'Проверить состояние')}</button>
      </section>
    )
  const mode = protectionMode(data, service, selected)
  const eligible: Decision[] = ['propose', 'approve', 'rollback', 'cancel']
  const uncertain = mode === 'unconfirmed' || mode === 'conflict'
  const desired = detail.cases?.filter((i) => i.route === data.route) || []
  const decisions = eligible.filter((d) => review(d))
  const gateway = data.policy
  const canObserve = allowObservation && (mode === 'observe' || mode === 'restored')
  function checkObservation() {
    if (!canObserve || action.busy || interrupted) return
    setObserved(false)
    unknown(true)
    void action.run(
      (signal) => post<Protection>(protectionPath(service.id) + '/observe', {}, signal),
      () => {
        unknown(false)
        setObserved(true)
      },
    )
  }
  return (
    <div className="svc-stack">
      <section className="svc-notice svc-spread" aria-label={t('Verified state', 'Состояние шлюза')}>
        <div className="svc-fact">
          {uncertain || mode === 'unavailable' ? (
            <ShieldQuestion className="svc-warn" size={24} />
          ) : (
            <ShieldCheck size={24} />
          )}
          <div>
            <h2 data-tone={uncertain ? 'warn' : mode === 'active' || mode === 'restored' ? 'ok' : ''}>
              {modeLabel(mode, t)} · {service.name}
            </h2>
            <p>
              {service.environment} · <code>{data.route}</code>
              {mode === 'active' && (
                <>
                  {' '}
                  · {t('Expires', 'До')} {stamp(gateway.expires_at)}
                </>
              )}
              {mode === 'restored' && (
                <>
                  {' '}
                  · {t('Ended', 'Завершено')} {stamp(gateway.ended_at)}
                </>
              )}
            </p>
          </div>
        </div>
        <div className="svc-actions">
          {decisions.map((d) => (
            <button
              type="button"
              key={d}
              className={d === 'cancel' ? '' : 'primary'}
              disabled={action.busy || interrupted}
              onClick={() => {
                stale(false)
                ask(review(d, Date.now()))
              }}
            >
              {decisionName(d, t)}
            </button>
          ))}
          <button type="button" onClick={retry}>
            {t('Check state', 'Проверить состояние')}
          </button>
        </div>
      </section>
      {uncertain && (
        <div role="alert" className="svc-fact">
          <CircleAlert size={18} />
          {mode === 'conflict'
            ? t(
                'A newer policy may exist. Blue SOC will not overwrite it. The previous limit may remain active after expiry. Ask the gateway operator to reconcile versions.',
                'Возможно, действует более новая политика. Blue SOC не перезапишет её. Прежнее ограничение может действовать и после окончания срока. Попросите администратора сверить версии.',
              )
            : t(
                'The gateway has not confirmed the outcome. Check its current version and the control results.',
                'Шлюз не подтвердил результат. Сверьте текущую версию и ответы на контрольные запросы.',
              )}
        </div>
      )}
      {(action.error || (interrupted && !action.busy)) && (
        <p role="alert">
          {t(
            'The receipt did not arrive. No action was retried. Review the freshly read gateway state and history.',
            'Ответ не получен. Повторной отправки не было. Сверьте заново прочитанное состояние шлюза и историю.',
          )}{' '}
          <button
            onClick={() => {
              unknown(false)
              action.clear()
              advance((v) => v + 1)
            }}
          >
            {t('Read state again', 'Перечитать состояние')}
          </button>
        </p>
      )}
      {changed && (
        <p role="alert">
          {t(
            'The proposal changed. Start a new review.',
            'Предложение изменилось. Проверьте его заново.',
          )}
        </p>
      )}
      <div className="svc-spread">
        <label>
          {t('Incident for this route', 'Инцидент на маршруте')}
          <select value={selected} disabled={action.busy} onChange={(e) => choose(e.target.value)}>
            <option value="">{t('Latest proposal', 'Последнее предложение')}</option>
            {desired.map((i) => (
              <option key={i.id} value={i.id}>
                {signalName(i, t)} · {stamp(i.started_at)}
              </option>
            ))}
            {selected && !desired.some((i) => i.id === selected) && (
              <option value={selected}>{selected}</option>
            )}
          </select>
        </label>
        {p?.status === 'active' && gateway?.expires_at && Date.parse(gateway.expires_at) <= now && (
          <p className="svc-warn">
            {t(
              'Deadline reached. Waiting for gateway verification.',
              'Срок истёк. Ждём подтверждения шлюза.',
            )}
          </p>
        )}
      </div>
      <div className="svc-protection">
        <Plan
          data={data}
          issue={issue}
          now={now}
          review={review}
          locked={action.busy || interrupted}
          inspect={inspect}
        />
        {gateway && (
          <Controls gateway={gateway}>
            {canObserve && (
              <div className="svc-stack svc-source">
                <p>
                  {t(
                    'Send two GET requests to login, one to orders and one to the second site in this private lab. The gateway remains in observation mode.',
                    'На частном стенде отправим два GET-запроса ко входу, по одному к заказам и ко второму сайту. Шлюз останется в режиме наблюдения.',
                  )}
                </p>
                <button type="button" onClick={checkObservation} disabled={action.busy || interrupted}>
                  {t('Check in observation mode', 'Проверить в режиме наблюдения')}
                </button>
                {observed && (
                  <p role="status">
                    {t(
                      'Checks completed. The preview updates when the reader receives the logs.',
                      'Проверки выполнены. Прогноз обновится после поступления журналов.',
                    )}
                  </p>
                )}
              </div>
            )}
          </Controls>
        )}
      </div>
      {!!(p?.started_at || data.effect?.before?.requests || data.effect?.after?.requests) && (
        <Effects effect={data.effect} />
      )}
      <History items={data.history} />
      {plan && (
        <Review
          plan={plan}
          valid={valid}
          busy={action.busy}
          close={() => ask(undefined)}
          submit={submit}
        />
      )}
    </div>
  )
}

export function ProtectionSummary({ detail, refresh, revoke, open }: ReadProps & { open: () => void }) {
  const t = translate(useRussian())
  const { service } = detail
  const path = service.gateway === 'configured' ? protectionPath(service.id) : ''
  const result = useRead<Protection>(path, revoke, refresh, 7000)
  const data = !result?.failed ? result?.data : undefined
  const mode = data ? protectionMode(data, service) : 'unconfirmed'
  const p = data?.proposal
  const latest = data?.history?.find(
    (entry) => entry.operation_id || entry.action === 'observation_checked',
  )
  return (
    <div className="svc-fact">
      {path && (mode === 'active' || mode === 'restored') ? (
        <ShieldCheck size={18} />
      ) : (
        <ShieldQuestion size={18} />
      )}
      <div>
        <h3>{t('Active protection', 'Активная защита')}</h3>
        {!path ? (
          <p>
            {t(
              'No managed gateway. Logging cannot change traffic.',
              'Нет управляемого шлюза. Чтение журнала не меняет трафик.',
            )}
          </p>
        ) : !result ? (
          <p>{t('Checking…', 'Проверяем…')}</p>
        ) : (
          <p
            data-tone={
              mode === 'conflict' || mode === 'unconfirmed'
                ? 'warn'
                : mode === 'active' || mode === 'restored'
                  ? 'ok'
                  : ''
            }
          >
            {modeLabel(mode, t)}
            {p?.status === 'pending' && <> · {statusLabel(p.status, t)}</>}
            {mode === 'active' && (
              <>
                {' '}
                · {t('Until', 'До')} {stamp(data?.policy.expires_at, true)} UTC
              </>
            )}
            {mode === 'restored' && p && <> · {statusLabel(p.status, t)}</>}
          </p>
        )}
        {latest && (
          <p>
            {actionLabel(latest.action, t)} · {latest.actor} ·{' '}
            <time dateTime={latest.at}>{stamp(latest.at)}</time>
          </p>
        )}
        {data && equivalentWindows(data.effect) && (
          <p>
            {t('Limited before and after', 'Ограничено до и после')} · {data.effect.before.limited} →{' '}
            {data.effect.after.limited}
          </p>
        )}
        <button className="ghost" onClick={open}>
          {t('View protection', 'Открыть защиту')}
          <ArrowRight size={15} />
        </button>
      </div>
    </div>
  )
}
