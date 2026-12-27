import type { Text } from './model'

type Signal = {
  rule: string
  reason: string
  next: string
  status: string
  confidence: string
  example?: boolean
}
const rules: Record<string, [string, string]> = {
  auth_denials: ['Sign-in refusals', 'Отказы входа'],
  admin_change: ['Administrative access', 'Административный доступ'],
  api_errors: ['API availability', 'Доступность API'],
  availability_failed: ['Local application readiness', 'Готовность локального приложения'],
  service_stopped: ['Service stopped', 'Служба остановлена'],
  unexpected_process: ['Unexpected process', 'Непредусмотренный процесс'],
  file_review: ['File review', 'Сверка файла'],
  visibility_lost: ['Missing telemetry', 'Потеря наблюдения'],
  cloud_change: ['Cloud configuration change', 'Изменение в облаке'],
  container_restarts: ['Container restarts', 'Перезапуски контейнера'],
}
export function ruleName(rule: string, t: Text) {
  return Object.hasOwn(rules, rule) ? t(...rules[rule]) : rule
}
export function trainingPrefix(signal: Signal, t: Text) {
  return signal.example || signal.reason?.startsWith('Training records. ')
    ? t('Training · ', 'Учебный пример · ')
    : ''
}
export function signalName(signal: Signal, t: Text) {
  return trainingPrefix(signal, t) + ruleName(signal.rule, t)
}
export function countLabel(rule: string, t: Text) {
  return ['auth_denials', 'api_errors'].includes(rule)
    ? t('Requests', 'Запросы')
    : t('Events', 'События')
}
export function openQuestion(rule: string, t: Text) {
  switch (rule) {
    case 'auth_denials':
      return t(
        'These records do not establish who initiated the requests or why.',
        'По этим данным нельзя установить, кто отправил запросы и с какой целью.',
      )
    case 'availability_failed':
      return t(
        'These checks only cover the local application. Public access and the cause of the failure remain unknown.',
        'Эти проверки охватывают только локальное приложение. Доступность извне и причина сбоя неизвестны.',
      )
    case 'api_errors':
      return t('The failing component is still unknown.', 'Пока неизвестно, какой компонент дал сбой.')
    case 'admin_change':
      return t(
        'The record does not establish whether the work was authorized.',
        'Пока неизвестно, было ли действие согласовано.',
      )
    case 'service_stopped':
      return t(
        'A service log alone cannot confirm current application availability.',
        'Одного журнала службы недостаточно, чтобы подтвердить доступность приложения.',
      )
    case 'file_review':
      return t(
        'The record does not establish the cause. A missing comparison cannot establish that the file changed.',
        'Причина неизвестна. Отсутствие результата сравнения не доказывает изменение файла.',
      )
    case 'unexpected_process':
      return t(
        'A process name alone cannot identify the software or explain why it ran.',
        'По одному имени процесса нельзя установить программу и причину запуска.',
      )
    case 'visibility_lost':
      return t(
        'Records may be missing from the gap in coverage.',
        'За период перерыва могут отсутствовать записи.',
      )
    case 'cloud_change':
      return t(
        'An audit event alone cannot confirm the final state of the resource.',
        'По одной записи аудита нельзя подтвердить итоговое состояние ресурса.',
      )
    case 'container_restarts':
      return t(
        'The restart history alone cannot establish cause or user impact.',
        'История перезапусков сама по себе не объясняет причину и влияние на пользователей.',
      )
    default:
      return ''
  }
}
export function confidenceName(value: string, t: Text) {
  switch (value) {
    case 'paired':
      return t('App and proxy', 'Приложение и прокси')
    case 'direct':
      return t('Explicit record', 'Явная запись')
    case 'requested':
      return t('Request recorded', 'Запрос зарегистрирован')
    case 'observed':
      return t('Observed', 'Наблюдение')
    case 'limited':
      return t('Partial evidence', 'Неполные данные')
    default:
      return value || '—'
  }
}

// Recognize the server's documented templates only. Keep the original
// explanation available so new rule variants never acquire invented facts.
export function explain(signal: Signal, ru: boolean) {
  const { rule, next, status } = signal
  const reason = (signal.reason || '').replace(/^Training records\. /, '')
  if (!ru) return { reason, next }
  let short = ''
  let recommendation = ''
  const recovered = status === 'recovered'
  switch (rule) {
    case 'auth_denials': {
      const counts = reason.match(
        /^The application and proxy confirm (\d+) refusals among (\d+) requests to this route in 60 seconds\./,
      )
      short = counts
        ? 'За минуту приложение и прокси подтвердили отказы входа в ' +
          counts[1] +
          ' из ' +
          counts[2] +
          ' запросов.'
        : 'Выявлен сигнал по отказам входа.'
      const previous = reason.match(/The preceding minute had (\d+) of (\d+)\./)
      if (previous) short += ' За предыдущую минуту — ' + previous[1] + ' из ' + previous[2] + '.'
      if (reason.includes('Too little paired history'))
        short += ' Для сравнения с предыдущей минутой данных мало.'
      if (reason.includes('A deployment was recorded nearby.'))
        short += ' Почти одновременно зафиксировано обновление.'
      recommendation =
        'Сверьте результаты авторизации и последние изменения с владельцем. Причина пока неизвестна.'
      break
    }
    case 'api_errors': {
      const values = reason.match(
        /^Availability signal\. (\d+) of (\d+) requests returned 5xx\. The 95th percentile was ([\d.]+) ms over 60 seconds\./,
      )
      short = values
        ? 'За минуту ' +
          values[1] +
          ' из ' +
          values[2] +
          ' запросов вернули 5xx. Задержка p95 — ' +
          values[3].replace('.', ',') +
          ' мс.'
        : 'Сигнал доступности API.'
      const previous = reason.match(/The previous minute had (\d+) of (\d+) and ([\d.]+) ms\./)
      if (previous)
        short +=
          ' За предыдущую минуту — ' +
          previous[1] +
          ' из ' +
          previous[2] +
          ', p95 — ' +
          previous[3].replace('.', ',') +
          ' мс.'
      if (reason.includes('Limited prior traffic.'))
        short += ' Для сравнения с предыдущей минутой данных мало.'
      if (reason.includes('A recent deployment'))
        short += ' Одно из возможных объяснений — недавнее обновление.'
      recommendation =
        'Проверьте состояние приложения и недавние обновления. Сам по себе этот сигнал не подтверждает инцидент безопасности.'
      break
    }
    case 'admin_change':
      short = 'Источник явно зарегистрировал вход администратора или изменение роли.'
      recommendation =
        'Сверьте запись с заявкой и владельцем сервиса. Код ответа HTTP сам по себе не подтверждает вход.'
      break
    case 'availability_failed':
      short = recovered
        ? 'Локальное приложение снова подтвердило готовность. Доступность извне неизвестна.'
        : 'Две локальные проверки подряд не подтвердили готовность приложения. Доступность извне неизвестна.'
      recommendation =
        'Сверьте работу приложения, метку ответа и последние обновления. Это сигнал работы сервиса, сам по себе он не доказывает инцидент безопасности.'
      break
    case 'service_stopped':
      short = recovered
        ? 'Та же служба вновь запустилась. Доступность приложения требует отдельной проверки.'
        : 'Журнал Linux сообщает об остановке службы.'
      recommendation = 'Проверьте окно обслуживания и состояние службы после перезапуска.'
      break
    case 'cloud_change':
      short =
        'Зарегистрирован запрос на изменение одного облачного ресурса. Итоговое состояние не подтверждено.'
      recommendation =
        'Сверьте действие, заявку, учётную запись и состояние ресурса с владельцем облака.'
      break
    case 'container_restarts': {
      const observed = reason.match(/^Docker recorded (\d+) restarts for one container in 60 seconds\./)
      short = observed
        ? 'Перезапусков одного контейнера Docker за 60 секунд — ' + observed[1] + '.'
        : 'Docker зарегистрировал повторные перезапуски одного контейнера.'
      recommendation = 'Сверьте время обновлений, проверки доступности и политику перезапуска.'
      break
    }
    case 'file_review':
      short =
        reason === 'The observed file digest differs from the approved value.'
          ? 'Результат проверки файла отличается от согласованного эталона.'
          : reason === 'The approved file could not be checked.'
            ? 'Проверить согласованный файл не удалось. Состояние файла неизвестно.'
            : reason === 'A later file observation matched the approved digest.'
              ? 'Более поздняя проверка подтвердила совпадение файла с эталоном.'
              : 'Требуется сверить результаты проверки файла.'
      recommendation =
        'Сверьте согласованную версию, время обновления и доступ к файлу с владельцем сервиса.'
      break
    case 'unexpected_process':
      short = 'Имя процесса отсутствует в согласованном профиле.'
      recommendation = 'Уточните пакет и владельца службы на разрешённом узле.'
      break
    case 'visibility_lost':
      short = recovered
        ? 'Чтение возобновилось. Проверьте пропуски за время перерыва.'
        : 'Настроенный источник перестал передавать данные.'
      recommendation = 'Сверьте последнюю успешную проверку и состояние чтения.'
      break
    default:
      return { reason, next }
  }
  if (status === 'superseded') short += ' Поздние данные изменили первоначальную оценку.'
  if (reason.includes('window reached its record limit'))
    short += ' Достигнут лимит записей для анализа.'
  return {
    reason: short,
    next: recovered ? 'Проверьте новые наблюдения перед закрытием дела.' : recommendation,
  }
}
