import type { Category, Limitation, Question, Selection } from './analysis'
import type { Text } from './model'
import { ruleName } from './signals'

export function questionName(key: Question, t: Text) {
  const text: Record<Question, string> = {
    lineage: t('What do the records confirm?', 'Что подтверждают записи?'),
    contrast: t('Is there other evidence?', 'Есть ли другие данные?'),
    gap: t('What is still unknown?', 'Что пока неизвестно?'),
    next: t('What should I check next?', 'Что проверить дальше?'),
  }
  return text[key]
}

export function factName(key: Category, rule: string, t: Text) {
  const text: Record<Category, string> = {
    records: t('Retained case records', 'Сохранённые записи дела'),
    paired_denials: t(
      'Sign-in refusals confirmed by the app and gateway on this route',
      'Отказы входа на этом маршруте, подтверждённые приложением и шлюзом',
    ),
    successful_sign_ins: t(
      'Successful sign-ins reported by the app on this route',
      'Успешные входы на этом маршруте по данным приложения',
    ),
    successful_orders: t('2xx responses on /api/orders', 'Ответы 2xx на /api/orders'),
    server_errors: t(
      '5xx on this route in retained records',
      'Ответы 5xx на этом маршруте в сохранённых записях',
    ),
    deployments: t('Recorded deployments', 'Зарегистрированные развёртывания'),
    unlinked: t('HTTP records without a unique match', 'Записи HTTP без однозначной пары'),
    trigger: t('Trigger', 'Срабатывание') + ' · ' + ruleName(rule, t),
  }
  return text[key]
}

export function limitName(key: Limitation, t: Text) {
  const text: Record<Limitation, string> = {
    cause: t('The cause is still unknown.', 'Причина пока неизвестна.'),
    intent: t('The records do not establish intent.', 'По записям нельзя установить намерения.'),
    impact: t(
      'The effect on customers is unconfirmed.',
      'Влияние на пользователей пока не подтверждено.',
    ),
    partial: t(
      'Only some of the relevant records were available.',
      'Доступна только часть относящихся к делу записей.',
    ),
    changed: t(
      'The assessment changed. Check the latest history before drawing conclusions.',
      'Оценка изменилась. Перед выводами проверьте последние изменения в деле.',
    ),
    example: t(
      'Training records cannot establish a live incident.',
      'Учебные записи не подтверждают реальный инцидент.',
    ),
    deployment_cause: t(
      'Timing alone cannot establish a link to a deployment.',
      'По одному совпадению во времени нельзя установить связь с развёртыванием.',
    ),
  }
  return text[key]
}

export function focusName({ focus, question }: Selection, t: Text) {
  switch (focus) {
    case 'limits':
      return question === 'next'
        ? t('Suggested next check', 'Что проверить дальше')
        : t('Limits of the evidence', 'Границы наблюдения')
    case 'evidence':
      return question === 'contrast'
        ? t(
            'Review the evidence. No contrasting records appear here.',
            'Проверьте факты. В выборке нет записей для сравнения.',
          )
        : t('Supporting records', 'Подтверждающие записи')
    case 'alternative':
      return t('Other outcomes and context', 'Другие результаты и контекст')
  }
}
