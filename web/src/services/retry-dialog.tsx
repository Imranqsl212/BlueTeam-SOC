import { useLayoutEffect, useRef } from 'react'
import { useRussian } from '../language'
import { stamp, translate } from './model'
import { cycleLimit, receiptReason, type RetryPlan } from './delivery'
import { ruleName } from './signals'

export function RetryDialog({
  plan,
  service,
  busy,
  valid,
  close,
  submit,
}: {
  plan: RetryPlan
  service: string
  busy: boolean
  valid: boolean
  close: () => void
  submit: () => void
}) {
  const t = translate(useRussian())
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
      aria-labelledby="delivery-review"
      onCancel={(event) => {
        event.preventDefault()
        if (!busy) close()
      }}
    >
      <div className="svc-stack">
        <h2 id="delivery-review">{t('Retry delivery', 'Повторить доставку')}</h2>
        <p>
          {t(
            'Send the same notification to the same receiver. The delivery ID stays unchanged. If the first receipt was lost, the receiver may see the message again.',
            'Система повторно отправит то же уведомление прежнему получателю с тем же ID. Если первое подтверждение потерялось, получатель может увидеть сообщение повторно.',
          )}
        </p>
        <dl className="svc-values">
          <div>
            <dt>{t('Service and receiver', 'Сервис и получатель')}</dt>
            <dd>
              {service} · {plan.receiver}
            </dd>
          </div>
          <div>
            <dt>
              {plan.kind === 'incident' ? t('Incident', 'Инцидент') : t('Recovery', 'Восстановление')}
            </dt>
            <dd>
              {ruleName(plan.rule, t)} {plan.route && '· ' + plan.route} · {stamp(plan.created)}
            </dd>
          </div>
          <div>
            <dt>{t('Case', 'Дело')}</dt>
            <dd>
              <code>{plan.caseID}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Delivery ID', 'ID доставки')}</dt>
            <dd>
              <code>{plan.id}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Previous attempts', 'Всего попыток')}</dt>
            <dd>{plan.attempts}</dd>
          </div>
          <div>
            <dt>{t('Manual retry cycle', 'Ручной цикл повтора')}</dt>
            <dd>
              {plan.cycle} / {cycleLimit}
            </dd>
          </div>
        </dl>
        <p className="svc-warn">{receiptReason(plan.reason, t)}</p>
        {!valid && !busy && (
          <p role="alert">
            {t(
              'This delivery changed or can no longer be retried. Close this review and check its current status.',
              'Состояние доставки изменилось или повтор недоступен. Закройте окно и проверьте текущее состояние.',
            )}
          </p>
        )}
        <div className="svc-actions">
          <button type="button" disabled={busy} onClick={close}>
            {t('Cancel', 'Отмена')}
          </button>
          <button className="primary" type="button" disabled={busy || !valid} onClick={submit}>
            {t('Confirm retry', 'Подтвердить повтор')}
          </button>
        </div>
      </div>
    </dialog>
  )
}
