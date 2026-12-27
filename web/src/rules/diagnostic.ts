// Keep the parser's line number and technical field names. The editor must
// never rewrite YAML or turn a failed parse into a valid comparison.
export function issueLine(message: string) {
  const found =
    /^(?:(?:candidate|base) rule: )?(?:provide one YAML rule: yaml: )?line ([1-9]\d{0,5}): /.exec(
      message,
    )
  return found ? Number(found[1]) : undefined
}

export function lineSelection(value: string, line?: number) {
  if (line === undefined || !Number.isInteger(line) || line < 1) return
  let start = 0
  for (let n = 1; n < line; n++) {
    const end = value.indexOf('\n', start)
    if (end < 0) return
    start = end + 1
  }
  const end = value.indexOf('\n', start)
  return [start, end < 0 ? value.length : end] as const
}

export function conditionLabel(op: string, ru: boolean) {
  if (!ru) return op
  switch (op) {
    case 'equals':
      return 'равно'
    case 'contains':
      return 'содержит'
    case 'startswith':
      return 'начинается с'
    case 'endswith':
      return 'оканчивается на'
    default:
      return op
  }
}

const messages = new Map([
  [
    'unsupported detection: provide one named selection and set condition to its name',
    'В detection задайте один именованный набор условий. В condition укажите только имя этого набора.',
  ],
  ['keep the same rule ID when comparing revisions', 'Для сравнения сохраните исходный id правила.'],
  [
    'logsource.product must be a literal product name',
    'В logsource.product укажите точное название продукта.',
  ],
  [
    'unsupported logsource.category, provide a literal category name',
    'Укажите поддерживаемую категорию в logsource.category, например http_request.',
  ],
  ['provide a UTF-8 rule of at most 16384 bytes', 'Используйте UTF-8 и правило размером до 16 КиБ.'],
  [
    'expected exactly one YAML document, remove trailing content',
    'Оставьте один документ YAML и удалите текст после него.',
  ],
  ['empty selection: add a field predicate', 'Добавьте хотя бы одно условие в набор полей.'],
  ['use a literal attribute name', 'Укажите точное имя поля.'],
  [
    'use a plain string key of at most 140 bytes',
    'Укажите простой строковый ключ размером до 140 байт.',
  ],
  [
    'use a simple rule ID up to 128 characters and a title up to 256 characters',
    'Укажите простой идентификатор длиной до 128 символов и название длиной до 256 символов.',
  ],
  [
    'invalid predicate value, wildcards are unsupported',
    'Знаки подстановки не поддерживаются. Укажите точное значение или используйте |contains, |startswith либо |endswith.',
  ],
  [
    'invalid predicate value, provide a non-empty string of up to 1024 bytes',
    'Нужна непустая строка размером до 1024 байт. Числа и логические значения в строковом поле заключите в кавычки.',
  ],
  ['invalid predicate value, provide a list of 1–32 strings', 'Укажите от 1 до 32 строковых значений.'],
  ['unsupported technique tag, provide a list of 1–32 ATT&CK tags', 'Укажите от 1 до 32 меток ATT&CK.'],
  [
    'unsupported technique tag, expected attack.tXXXX or attack.tXXXX.XXX',
    'Используйте метки формата attack.tXXXX или attack.tXXXX.XXX.',
  ],
  [
    'a required event cannot also be excluded',
    'Одно событие нельзя одновременно требовать и исключать.',
  ],
  ['evidence changed, refresh preview', 'Данные изменились. Повторите предварительную проверку.'],
  ['choose at least one required positive', 'Отметьте хотя бы одно обязательное событие.'],
  ['expected IDs must be unique and in scope', 'Укажите уникальные ID событий из этой выборки.'],
  [
    'expectations disagree with this revision',
    'Ожидаемые результаты расходятся с этой редакцией. Сверьте метки.',
  ],
  ['provide a non-empty candidate rule', 'Добавьте текст проверяемого правила.'],
  [
    'The snapshots differ. Run the preview again.',
    'Снимки событий различаются. Повторите предварительную проверку.',
  ],
  ['Preview unavailable.', 'Предварительная проверка недоступна.'],
])

function translateIssue(message: string) {
  const known = messages.get(message)
  if (known) return known
  const modifier = /^unsupported modifier ("[^"]{0,140}"), use a plain field,/.exec(message)
  if (modifier)
    return (
      'Модификатор ' +
      modifier[1] +
      ' не поддерживается. Проверьте поле без модификатора или укажите |endswith, |startswith либо |contains.'
    )
  const category = /^unsupported logsource\.category ("[^"]{1,128}"), use a mapped event category$/.exec(
    message,
  )
  if (category)
    return (
      'Категория ' +
      category[1] +
      ' не поддерживается. Проверьте logsource.category. Для HTTP укажите http_request.'
    )
  const missing = /^(id|title|status|description|author|level) must be a non-empty string$/.exec(message)
  if (missing) return 'Поле ' + missing[1] + ' должно содержать непустую строку.'
  const map =
    /^(rule|detection|selection|logsource) must be a YAML map without aliases, anchors or tags$/.exec(
      message,
    )
  if (map)
    return 'В разделе ' + map[1] + ' нужны пары ключей и значений YAML без ссылок, якорей и тегов.'
  const key = /^(duplicate|unsupported) (rule|detection|selection|logsource) key (".*")$/.exec(message)
  if (key)
    return (
      'Ключ ' +
      key[3] +
      ' в разделе ' +
      key[2] +
      (key[1] === 'duplicate' ? ' повторяется.' : ' не поддерживается.')
    )
  const limit = /^(rule|detection|selection|logsource) exceeds the (\d+)-entry limit$/.exec(message)
  if (limit) return 'В разделе ' + limit[1] + ' допускается до ' + limit[2] + ' элементов.'
  return message
}

export function ruleDiagnostic(message: string, ru: boolean) {
  if (!ru) return message
  const line = issueLine(message)
  const location = line ? 'Строка ' + line + '. ' : ''
  const text = message.replace(/^(candidate|base) rule: /, '')
  if (text.startsWith('provide one YAML rule: '))
    return (
      location +
      'Проверьте отступы, кавычки и структуру одного правила YAML. ' +
      text.replace(/^provide one YAML rule: (?:yaml: )?(?:line \d+: )?/, '')
    )
  return location + translateIssue(text.replace(/^line [1-9]\d{0,5}: /, ''))
}
