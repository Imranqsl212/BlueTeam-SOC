export function timeLabel(value: string, ru: boolean) {
  return new Date(value).toLocaleString(ru ? 'ru-RU' : 'en-US', {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    timeZoneName: 'short',
  })
}

export function tokenLabel(v: { input_tokens: number; output_tokens: number }, ru: boolean) {
  return ru
    ? 'Токены на входе ' + v.input_tokens + ' · на выходе ' + v.output_tokens
    : 'Input tokens ' + v.input_tokens + ' · output ' + v.output_tokens
}

const codes: Record<string, [string, string]> = {
  copilot: ['Copilot', 'Помощник'],
  investigate: ['Autonomous investigation', 'Автоматическое расследование'],
  supervised: ['Supervised autopilot', 'Автоматизация под контролем'],
  complete: ['Complete', 'Завершено'],
  limited: ['Limited', 'Данных недостаточно'],
  proposed: ['Proposed', 'Предложено'],
  observation: ['Observation', 'Наблюдение'],
  hypothesis: ['Hypothesis', 'Версия'],
  limitation: ['Limitation', 'Ограничение'],
  provider_order: ['Provider order', 'По порядку провайдера'],
  weekly_tokens_text: ['Weekly text ranking', 'Текстовые модели за неделю'],
  supported: ['Supported', 'Есть поддержка'],
  unsupported: ['Unsupported', 'Нет поддержки'],
  unknown: ['Unknown', 'Нет сведений'],
  verified: ['Control passed', 'Контрольный ответ верен'],
  unsupported_answer: ['Answer did not match the control', 'Ответ не прошёл проверку'],
  blocked: ['Blocked by policy or budget', 'Запрос заблокирован политикой или лимитом'],
  models_excluded: [
    'These models are unavailable because they lack text output or require remote processing in local-only mode.',
    'Эти модели недоступны. Они не поддерживают текстовый ответ или требуют удалённой обработки в локальном режиме.',
  ],
  unavailable: ['Model unavailable', 'Модель недоступна'],
}

export function label(code: string, ru: boolean) {
  return Object.hasOwn(codes, code) ? codes[code][ru ? 1 : 0] : code
}

// Keep server error details out of the UI. A cached catalog is not proof
// of the result of a later request, nor is a listed model a tested model.
const failures = {
  load: [
    'Could not load settings. Retry the request.',
    'Не удалось загрузить настройки. Повторите запрос.',
  ],
  session: [
    'Could not load case memory. Retry the request.',
    'Не удалось загрузить историю дела. Повторите запрос.',
  ],
  save: [
    'Could not save defaults. Check the selected models and try again.',
    'Не удалось сохранить выбор. Проверьте модели и повторите запрос.',
  ],
  catalog: [
    'Catalog check failed. Check the server address and try again.',
    'Не удалось получить каталог. Проверьте адрес сервера и повторите запрос.',
  ],
  run: [
    'Investigation failed. Review your model selection or use local rules.',
    'Не удалось выполнить анализ. Проверьте выбор моделей или используйте локальные правила.',
  ],
  stream: [
    'Stream unavailable. Check provider support and budget.',
    'Поток недоступен. Проверьте поддержку у провайдера и остаток бюджета.',
  ],
  compare: [
    'Comparison failed. Check the selected models and try again.',
    'Сравнить модели не удалось. Проверьте выбор и повторите запрос.',
  ],
  timeout: [
    'Request timed out. Check usage before retrying.',
    'Время ожидания истекло. Перед повтором проверьте расход.',
  ],
  limit: [
    'Session limit reached. Use local rules or check the allowance.',
    'Исчерпан лимит сеанса. Перейдите на локальные правила или проверьте остаток.',
  ],
  inUse: [
    'Another model request is running. Try again when it finishes.',
    'Другой запрос к модели ещё выполняется. Дождитесь его завершения.',
  ],
  credentials: [
    'Provider denied access. Ask the operator to check credentials and model access.',
    'Провайдер отказал в доступе. Попросите оператора проверить ключ и права на модель.',
  ],
  rate: [
    'Provider rate limit reached. Try again later.',
    'Достигнут лимит частоты запросов. Повторите позже.',
  ],
  rejection: [
    'Provider rejected the request. Check the model and API protocol.',
    'Провайдер отклонил запрос. Проверьте модель и протокол API.',
  ],
  invalid: [
    'Provider returned an incomplete or invalid response.',
    'Провайдер вернул неполный или некорректный ответ.',
  ],
  noDiscovery: [
    'This endpoint has no model catalog for the connection test. Use a configured model or deployment ID for a synthetic test.',
    'Для этого адреса недоступна проверка по каталогу. Для синтетического теста выберите настроенную модель или развёртывание.',
  ],
  cancelRun: [
    'Investigation interrupted. Check case memory and usage.',
    'Запрос прерван. Проверьте историю дела и расход.',
  ],
  cancelStream: [
    'Request cancelled. Check the session allowance for charges.',
    'Запрос отменён. Проверьте расход за сеанс.',
  ],
} as const
export type Failure = keyof typeof failures

export function failureText(code: Failure, ru: boolean) {
  return failures[code][ru ? 1 : 0]
}

export function failureCode(error: unknown, fallback: Failure): Failure {
  if (!(error instanceof Error)) return fallback
  if (error.name === 'TimeoutError') return 'timeout'
  switch (error.message) {
    case 'operation cancelled or timed out':
      return 'timeout'
    case 'provider budget hard cap exceeded':
      return 'limit'
    case 'model already in use':
      return 'inUse'
    case 'provider rejected authorization, check credential and model access':
      return 'credentials'
    case 'provider rate limit reached, try again later':
      return 'rate'
    case 'provider rejected the request, check model and protocol support':
      return 'rejection'
    case 'provider returned an invalid, partial or oversized response':
      return 'invalid'
    case 'catalog unavailable for this endpoint, specify a deployment or model ID':
      return 'noDiscovery'
    default:
      return fallback
  }
}
