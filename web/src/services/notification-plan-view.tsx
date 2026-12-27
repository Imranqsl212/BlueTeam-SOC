import { useLayoutEffect, useRef } from 'react'
import { ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { actionLabel } from './protection-view'
import { ruleName } from './signals'
import { stamp, translate, type Text } from './model'
import type { Example, NotificationPlan } from './notification-plan'

function explanation(reason: Example['reason'], t: Text) {
  const labels: Record<Example['reason'], string> = {
    above_threshold: t('Meets the minimum severity.', 'Важность не ниже порога.'),
    below_threshold: t('Below the minimum severity.', 'Важность ниже порога.'),
    paused: t('This route would be paused.', 'Этот маршрут был бы на паузе.'),
    update_only: t(
      'The case was revised. Updates alone do not send a new alert.',
      'Дело обновлено. Само обновление не создаёт нового уведомления.',
    ),
    prior_incident: t(
      'A prior alert is pending or accepted. Recovery waits for acceptance.',
      'Первое уведомление принято или ожидает отправки. Восстановление будет ждать его приёма.',
    ),
    no_prior_incident: t(
      'No pending or accepted alert for this case at this receiver.',
      'У этого получателя нет принятого или ожидающего уведомления по делу.',
    ),
  }
  return labels[reason]
}

export function PlanView({ plan, inspect }: { plan: NotificationPlan; inspect: (id: string) => void }) {
  const ru = useRussian()
  const t = translate(ru)
  const {
    reviewed,
    training,
    eligible,
    eligible_training: samples,
    pending,
    capacity,
    waiting,
    sending,
    proposed,
  } = plan
  const title = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => {
    if (document.activeElement === document.body) title.current?.focus()
  }, [plan])
  return (
    <section
      className="svc-stack svc-notice svc-plan"
      aria-label={t('Route preview', 'Предпросмотр маршрута')}
    >
      <div>
        <h3 ref={title} tabIndex={-1}>
          {proposed.enabled
            ? t('What would qualify', 'Что подошло бы для отправки')
            : t('New alerts would be paused', 'Новые уведомления встанут на паузу')}
        </h3>
        <p>
          <strong>{proposed.receiver}</strong> · {humanizeStatus(proposed.min_severity, ru)}{' '}
          {t('and above', 'и выше')}
        </p>
        <p>
          {t(
            'This preview saves nothing and sends no messages. Earlier incidents will not be replayed.',
            'Предпросмотр ничего не сохраняет и не отправляет. Старые события не будут разосланы заново.',
          )}
        </p>
      </div>
      <dl className="svc-facts">
        <div>
          <dt>{t('Service matches', 'Подошло по сервису')}</dt>
          <dd>{training === reviewed ? '—' : `${eligible - samples} / ${reviewed - training}`}</dd>
        </div>
        {training > 0 && (
          <div>
            <dt>{t('Training matches', 'Учебные примеры')}</dt>
            <dd>
              {samples} / {training}
            </dd>
          </div>
        )}
        <div>
          <dt>{t('Service queue, including tests', 'Очередь сервиса с тестами')}</dt>
          <dd>
            {pending} / {capacity}
          </dd>
        </div>
      </dl>
      <div>
        <p>
          {t('Case notifications for this receiver', 'Уведомления по делам этому получателю')} ·{' '}
          {t('Waiting', 'В очереди')} · {waiting} {' · '}
          {t('Sending', 'Отправляется')} · {sending}
        </p>
        {!proposed.enabled && (
          <p>
            {t(
              'Pending alerts remain on hold. Sends already in progress can finish.',
              'Сообщения в очереди останутся на паузе. Начатые отправки могут завершиться.',
            )}
          </p>
        )}
        {proposed.enabled && !plan.current.enabled && waiting > 0 && (
          <p>
            {t(
              'Enabling this route can resume messages already queued for this receiver.',
              'После включения возобновится обработка сообщений, уже поставленных в очередь этому получателю.',
            )}
          </p>
        )}
        {pending === capacity && (
          <p className="svc-warn">
            {t(
              'The queue is full. New notifications may be dropped.',
              'Очередь заполнена. Новые уведомления могут быть потеряны.',
            )}
          </p>
        )}
        <small>
          {t('Last 24 hours', 'Последние сутки')} · {stamp(plan.from)} – {stamp(plan.to)}
        </small>
        <p>
          {t(
            'Matches may be skipped as duplicates or when the queue is full. Check delivery history for receipts.',
            'Повторы и заполненная очередь могут помешать отправке. Квитанции смотрите в истории доставки.',
          )}
        </p>
        {plan.truncated && (
          <p className="svc-warn">
            {t('Only the latest 100 changes were reviewed.', 'Учтены только последние 100 изменений.')}
          </p>
        )}
        {!reviewed && (
          <p>
            {t('No case changes in the last 24 hours.', 'За последние сутки изменений в делах не было.')}
          </p>
        )}
      </div>
      {!!plan.examples.length && (
        <div>
          <h3>{t('Recent examples', 'Недавние примеры')}</h3>
          <ol className="svc-links">
            {plan.examples.map((row, i) => (
              <li key={i}>
                <button type="button" data-case-entry={row.case_id} onClick={() => inspect(row.case_id)}>
                  <span>
                    <strong>
                      {row.training && t('Training · ', 'Учебный пример · ')}
                      {ruleName(row.rule, t)}
                    </strong>
                    <small>
                      {actionLabel(row.action, t)} · {humanizeStatus(row.severity, ru)} · {stamp(row.at)}
                    </small>
                    <span>
                      {row.eligible ? t('Eligible', 'Подходит') : t('Excluded', 'Не подходит')} ·{' '}
                      {explanation(row.reason, t)}
                    </span>
                  </span>
                  <ArrowRight size={16} />
                </button>
              </li>
            ))}
          </ol>
        </div>
      )}
      <details>
        <summary>
          {t('Rules at initial severity', 'Правила с исходной важностью')} · {plan.rules.length}
        </summary>
        <p>
          {t(
            'An actual case can open at a different severity. Recovery requires a prior notification for the same case and receiver.',
            'Фактическая важность нового дела может измениться. Для сообщения о восстановлении нужна предыдущая тревога по тому же делу и получателю.',
          )}
        </p>
        <dl className="svc-values">
          {plan.rules.map((rule) => (
            <div key={rule.rule}>
              <dt>
                {ruleName(rule.rule, t)} · {humanizeStatus(rule.severity, ru)}
              </dt>
              <dd>{rule.eligible ? t('Eligible', 'Подходит') : t('Excluded', 'Не подходит')}</dd>
            </div>
          ))}
        </dl>
      </details>
    </section>
  )
}
