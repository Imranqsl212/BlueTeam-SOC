import { useId, useRef, useState } from 'react'
import { Copy, Download, Plus, Trash2 } from 'lucide-react'
import {
  buildSetup,
  connection,
  isLocal,
  keyPathDraft,
  offeredKinds,
  profile,
  responseKinds,
  sensitive,
  setupErrors,
  type Connection,
  type Profile,
} from './setup-config'
import './setup.css'

type Props = { workspace: string; kinds: string[]; ru: boolean }

const titles: Record<string, string> = {
  ollama: 'Ollama',
  lmstudio: 'LM Studio',
  llamacpp: 'llama.cpp',
  vllm: 'vLLM',
  openai: 'OpenAI',
  openrouter: 'OpenRouter',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
  deepseek: 'DeepSeek',
  litellm: 'LiteLLM',
  custom: 'OpenAI-compatible',
  qwen: 'Qwen',
  mistral: 'Mistral',
  xai: 'xAI',
  groq: 'Groq',
  azure: 'Azure OpenAI',
  bedrock: 'Amazon Bedrock',
  vertex: 'Vertex AI',
}

function title(kind: string, ru: boolean) {
  return kind === 'custom' && ru ? 'Совместимый с OpenAI' : titles[kind]
}
function modelHint(kind: string, ru: boolean) {
  const t = (en: string, local: string) => (ru ? local : en)
  switch (kind) {
    case 'ollama':
      return t(
        'Use locally installed models. Ollama cloud tags are blocked, including names such as delta-cloud:latest or delta@cloud:stable.',
        'Выберите установленную локально модель. Облачные теги Ollama запрещены, в том числе в именах delta-cloud:latest и delta@cloud:stable.',
      )
    case 'gemini':
      return t(
        'Enter the bare Gemini model ID. Omit the models/ prefix and the :generateContent suffix.',
        'Введите ID модели Gemini без префикса models/ и суффикса :generateContent.',
      )
    case 'openrouter':
      return t(
        'Keep the full publisher/model ID and any suffix such as :free. Set a budget even for a free model.',
        'Сохраните полный ID вида автор/модель и суффикс, например :free. Бюджет нужен и для бесплатной модели.',
      )
    case 'anthropic':
      return t(
        'Use the API root ending in /v1. The adapter appends /messages and sends the key in the x-api-key header.',
        'Укажите базовый URL с окончанием /v1. Адаптер добавит /messages и передаст ключ в заголовке x-api-key.',
      )
    case 'openai':
    case 'custom':
      return t(
        'Omit /chat/completions and /responses from the API root. Enable Responses API only if your endpoint supports it.',
        'Укажите базовый URL без /chat/completions и /responses. Включите Responses API, только если сервер его поддерживает.',
      )
    case 'litellm':
      return t(
        'Use the proxy’s model alias. LiteLLM can forward requests even when the proxy runs on loopback.',
        'Укажите псевдоним модели в прокси. LiteLLM может переслать запросы даже с локального адреса.',
      )
    case 'azure':
      return t(
        'Enter your resource’s OpenAI API root and the deployment name as the model ID. Omit query parameters.',
        'Укажите базовый URL OpenAI для своего ресурса без параметров запроса. В качестве ID модели введите имя развёртывания.',
      )
    case 'vertex':
      return t(
        'Enter the project API root and publisher model ID manually. Model discovery is unavailable for Vertex AI.',
        'Укажите базовый URL проекта и ID модели издателя вручную. Автопоиск моделей Vertex AI недоступен.',
      )
    case 'bedrock':
      return t(
        'Enter your regional API root and model ID. The /openai/v1 route has no model discovery.',
        'Укажите базовый URL для своего региона и ID модели. Для /openai/v1 автопоиск моделей недоступен.',
      )
    case 'xai':
      return t(
        'This adapter always uses the Responses API. Enter the model ID supplied by xAI.',
        'Этот адаптер всегда использует Responses API. Введите ID модели из xAI.',
      )
    case 'lmstudio':
    case 'llamacpp':
    case 'vllm':
      return t(
        'Load the model on the server first. Use its ID from the /models response.',
        'Сначала загрузите модель на сервере. Используйте её ID из ответа /models.',
      )
    default:
      return t(
        'Use the exact ID from /models. The adapter appends /chat/completions to the API root.',
        'Укажите точный ID из ответа /models. Адаптер добавит /chat/completions к базовому URL.',
      )
  }
}

// This reference uses public adapter defaults, never configured server addresses.
export function AdapterGuide({ kinds, ru }: Pick<Props, 'kinds' | 'ru'>) {
  const t = (en: string, local: string) => (ru ? local : en)
  const choices = offeredKinds(kinds, 'external')
  const [selection, select] = useState('')
  if (!choices.length) return null
  const kind = choices.includes(selection) ? selection : choices[0]
  const adapter = connection(kind)
  const local = isLocal(adapter)
  const path =
    kind === 'ollama'
      ? '/api/generate'
      : kind === 'gemini'
        ? '/models/{id}:generateContent'
        : kind === 'anthropic'
          ? '/messages'
          : kind === 'xai'
            ? '/responses'
            : responseKinds.includes(kind)
              ? '/chat/completions · /responses'
              : '/chat/completions'
  const discovery =
    kind === 'vertex'
      ? t('Manual IDs only', 'Только ручной ввод ID')
      : kind === 'bedrock'
        ? t('Unavailable on /openai/v1', 'Недоступен на /openai/v1')
        : kind === 'ollama'
          ? '/api/tags'
          : '/models'
  return (
    <details className="ai-adapters">
      <summary>
        {t('Available adapters', 'Доступные адаптеры')} · {choices.length}
      </summary>
      <div className="ai-adapter-body">
        <label>
          {t('Adapter reference', 'Справка по адаптеру')}
          <select value={kind} onChange={(e) => select(e.target.value)}>
            {choices.map((id) => (
              <option value={id} key={id}>
                {title(id, ru)}
              </option>
            ))}
          </select>
        </label>
        <small>
          {t(
            'Examples only. Viewing an adapter sends no requests.',
            'Справочные параметры. Просмотр адаптера не отправляет запросы.',
          )}
        </small>
        <dl>
          <div>
            <dt>{t('Example API root', 'Пример базового URL')}</dt>
            <dd>
              {adapter.base ? (
                <code>{adapter.base}</code>
              ) : (
                t('Enter your deployment’s HTTPS API root', 'Укажите базовый HTTPS-адрес своего API')
              )}
            </dd>
          </div>
          <div>
            <dt>{t('Catalog', 'Каталог')}</dt>
            <dd>{discovery}</dd>
          </div>
          <div>
            <dt>{t('Generation', 'Генерация')}</dt>
            <dd>
              <code>{path}</code>
            </dd>
          </div>
          <div>
            <dt>{t('Case access', 'Доступ к делам')}</dt>
            <dd>
              {local
                ? t(
                    'Loopback only. Models receive relationship flags.',
                    'Только локально. Модели получают признаки связей событий.',
                  )
                : t(
                    'None. Manual synthetic tests require administrator approval and a budget.',
                    'Нет. Для синтетических тестов нужны разрешение администратора и бюджет.',
                  )}
            </dd>
          </div>
        </dl>
        <p>{modelHint(kind, ru)}</p>
        {kind === 'ollama' && (
          <small>
            {t(
              'The optional CLI requires an operator-pinned local executable and a fixed model. It does not stream. The configuration editor creates HTTP profiles only.',
              'Для CLI оператор должен зафиксировать хеш локальной программы и модель. Потоковый режим CLI недоступен. Редактор создаёт только HTTP-профили.',
            )}
          </small>
        )}
        {kind === 'openrouter' && (
          <small>
            {t(
              'Discovery lists text models by weekly usage. Choose allowed IDs separately before testing.',
              'Каталог содержит текстовые модели по недельному использованию. Перед тестом отдельно укажите разрешённые ID.',
            )}
          </small>
        )}
        {local && (
          <small>
            {t(
              'Confirm that the local service cannot forward requests. Use Test connection to check the catalog and a synthetic test to check generation.',
              'Убедитесь, что локальный сервис не пересылает запросы. Кнопка «Проверить соединение» запрашивает каталог. Для проверки генерации используйте синтетический тест.',
            )}
          </small>
        )}
      </div>
    </details>
  )
}

// Keep an in-progress draft local to one workspace, including when the
// administrator changes workspaces without leaving the connections screen.
export function ProviderSetup(props: Props) {
  return <Editor key={props.workspace} {...props} />
}

function Editor({ workspace, kinds, ru }: Props) {
  const formID = useId()
  const [drafts, setDrafts] = useState(() => [profile(kinds)])
  const [status, setStatus] = useState<'' | 'copied' | 'blocked' | 'secret' | 'file' | 'url'>('')
  const revision = useRef(0)
  const { json, issue } = buildSetup(workspace, kinds, drafts)
  const windowsPath = drafts.some(
    (d) => d.privacy !== 'off' && d.providers.some((c) => /^[a-z]:[\\/]/i.test(c.file)),
  )
  const t = (en: string, local: string) => (ru ? local : en)
  const update = (next: Profile[]) => {
    revision.current++
    setDrafts(next)
    setStatus('')
  }
  const rejected = status === 'secret' || status === 'file' || status === 'url'
  const ready = !!json && !rejected
  const field = (
    name: string,
    label: string,
    value: string,
    edit: (v: string) => void,
    placeholder = '',
    inputMode: 'text' | 'numeric' | 'decimal' = 'text',
    hint?: { id: string; invalid: boolean },
  ) => {
    const common = {
      name,
      value,
      placeholder,
      inputMode,
      spellCheck: false,
      autoComplete: 'off',
      'aria-describedby': hint?.id,
      'aria-invalid': hint?.invalid,
      onChange: ({
        currentTarget: { value: v },
      }: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
        const badPath = name === 'api_key_file' && !keyPathDraft(v)
        const badURL = name === 'base_url' && /[?#@]/.test(v)
        const secret = sensitive(v)
        if (secret || badPath || badURL) {
          edit('')
          setStatus(secret ? 'secret' : badPath ? 'file' : 'url')
          return
        }
        edit(v)
      },
    }
    return (
      <label>
        {label}
        {name === 'models' ? (
          <textarea rows={2} maxLength={26000} {...common} />
        ) : (
          <input {...common} maxLength={name === 'api_key_file' ? 4096 : 1024} />
        )}
      </label>
    )
  }

  const copy = async () => {
    if (!ready) return
    const version = ++revision.current
    try {
      await navigator.clipboard.writeText(json)
      if (revision.current === version) setStatus('copied')
    } catch {
      if (revision.current === version) setStatus('blocked')
    }
  }
  const download = () => {
    if (!ready) return
    const a = document.createElement('a')
    a.download = 'blue-soc-ai.json'
    const url = URL.createObjectURL(new Blob([json], { type: 'application/json' }))
    a.href = url
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  const profileLabel = (i: number) => t('Profile', 'Профиль') + ' ' + (i + 1)
  const providerLabel = (i: number) => t('Provider', 'Провайдер') + ' ' + (i + 1)
  function feedback() {
    if (rejected) return setupErrors[status][ru ? 1 : 0]
    if (issue) {
      const parts = []
      if (issue.profile !== undefined) parts.push(profileLabel(issue.profile))
      if (issue.provider !== undefined) parts.push(providerLabel(issue.provider))
      return [...parts, setupErrors[issue.code][ru ? 1 : 0]].join(' · ')
    }
    if (status === 'copied') return t('JSON copied', 'JSON скопирован')
    if (status === 'blocked')
      return t('Clipboard unavailable. Download the file.', 'Буфер обмена недоступен. Скачайте файл.')
    return t('Draft ready to export', 'Черновик готов к экспорту')
  }
  return (
    <details className="ai-setup" data-testid="provider-setup">
      <summary>{t('Create AI configuration', 'Создать конфигурацию ИИ')}</summary>
      <div
        className="ai-setup-body"
        onPasteCapture={(e) => {
          if (sensitive(e.clipboardData.getData('text/plain'))) {
            e.preventDefault()
            revision.current++
            setStatus('secret')
          }
        }}
      >
        <p>
          {t('HTTP profiles for', 'HTTP-профили для')}{' '}
          <strong>{sensitive(workspace) ? '—' : workspace}</strong>.{' '}
          {t(
            'This draft stays in your browser. It makes no requests and changes no settings. Enter only server file paths for keys.',
            'Черновик остаётся в браузере. Он не отправляет запросы и не меняет настройки. Для ключей указывайте только пути к файлам на сервере.',
          )}
        </p>
        <small>
          {t(
            'Choose No AI to disable model access on the server. To skip models for one investigation, change the analysis method above or in Investigation.',
            'Выберите «Без ИИ», чтобы отключить модели на сервере. Для разового анализа без моделей измените метод анализа здесь или в разделе «Расследование».',
          )}
        </small>
        {drafts.map((d, i) => {
          const patch = (changes: Partial<Profile>) => update(drafts.with(i, { ...d, ...changes }))
          const allowed = offeredKinds(kinds, d.privacy)
          const active = d.privacy !== 'off'
          return (
            <fieldset key={i}>
              <legend>{profileLabel(i)}</legend>
              <div className="ai-setup-line">
                <div className="ai-setup-fields">
                  <label>
                    {t('Scope', 'Доступ')}
                    <select
                      name="scope"
                      value={d.scope}
                      onChange={(e) => patch({ scope: e.target.value as Profile['scope'] })}
                    >
                      <option value="workspace">{t('Shared workspace', 'Общий профиль')}</option>
                      <option value="personal">{t('Personal', 'Личный профиль')}</option>
                    </select>
                  </label>
                  {d.scope === 'personal' &&
                    field('actor', t('Server user ID', 'ID пользователя на сервере'), d.actor, (actor) =>
                      patch({ actor }),
                    )}
                  <label>
                    {t('Privacy', 'Приватность')}
                    <select
                      name="privacy"
                      value={d.privacy}
                      onChange={(e) => patch({ privacy: e.target.value as Profile['privacy'] })}
                    >
                      <option value="off">{t('No AI', 'Без ИИ')}</option>
                      <option value="local">{t('Local only', 'Только локально')}</option>
                      <option value="external">
                        {t('Allow external tests', 'Разрешить внешние тесты')}
                      </option>
                    </select>
                  </label>
                  {active &&
                    field(
                      'output_tokens',
                      t('Output token limit', 'Лимит выходных токенов'),
                      d.tokens,
                      (tokens) => patch({ tokens }),
                      '4096',
                      'numeric',
                    )}
                  {d.privacy === 'external' &&
                    field(
                      'budget',
                      t('Budget (USD)', 'Бюджет (USD)'),
                      d.budget,
                      (budget) => patch({ budget }),
                      '0.00',
                      'decimal',
                    )}
                </div>
                {drafts.length > 1 && (
                  <button
                    type="button"
                    className="ghost"
                    aria-label={t('Remove profile ', 'Удалить профиль ') + (i + 1)}
                    onClick={() => update(drafts.filter((_, n) => n !== i))}
                  >
                    <Trash2 size={16} />
                  </button>
                )}
              </div>
              {!active && (
                <small>
                  {d.scope === 'workspace'
                    ? t(
                        'Disables AI for everyone in this workspace, including personal profiles.',
                        'Отключает ИИ для всех пользователей пространства, включая личные профили.',
                      )
                    : t(
                        'Disables AI for this user, including access to shared connections.',
                        'Отключает ИИ для этого пользователя, включая доступ к общим подключениям.',
                      )}
                </small>
              )}
              {active && (
                <>
                  <small>
                    {d.privacy === 'local'
                      ? t(
                          'Use a server loopback address and verify that the model service cannot forward data.',
                          'Укажите локальный адрес сервера и убедитесь, что сервис модели не пересылает данные.',
                        )
                      : t(
                          'External routes require approval for each synthetic test. Providers may charge for requests.',
                          'Внешние маршруты требуют подтверждения для каждого синтетического теста. Провайдер может взимать плату за запросы.',
                        )}
                  </small>
                  {d.providers.map((c, j) => {
                    const replace = (item: Connection) => patch({ providers: d.providers.with(j, item) })
                    const change = (changes: Partial<Connection>) => replace({ ...c, ...changes })
                    const local = isLocal(c)
                    const external = d.privacy === 'external' && !local
                    const fixed = external || c.catalog === 'fixed'
                    const error = issue?.profile === i && issue.provider === j ? issue.code : undefined
                    const hint = (field: 'file' | 'models') => ({
                      id: [formID, i, j, field].join('-'),
                      invalid: error === field,
                    })
                    return (
                      <div
                        key={j}
                        className="ai-setup-provider"
                        role="group"
                        aria-label={providerLabel(j)}
                      >
                        <div className="ai-setup-line">
                          <b>{providerLabel(j)}</b>
                          {d.providers.length > 1 && (
                            <button
                              type="button"
                              className="ghost"
                              aria-label={t('Remove provider ', 'Удалить провайдера ') + (j + 1)}
                              onClick={() => patch({ providers: d.providers.filter((_, n) => n !== j) })}
                            >
                              <Trash2 size={16} />
                            </button>
                          )}
                        </div>
                        <div className="ai-setup-fields">
                          <label>
                            {t('Adapter', 'Адаптер')}
                            <select
                              name="kind"
                              value={allowed.includes(c.kind) ? c.kind : ''}
                              onChange={(e) =>
                                replace(
                                  connection(
                                    e.target.value,
                                    d.providers.filter((_, n) => n !== j),
                                  ),
                                )
                              }
                            >
                              {!allowed.includes(c.kind) && (
                                <option value="" disabled>
                                  {t('Select a provider', 'Выберите провайдера')}
                                </option>
                              )}
                              {allowed.map((kind) => (
                                <option key={kind} value={kind}>
                                  {title(kind, ru)}
                                </option>
                              ))}
                            </select>
                          </label>
                          {field('id', t('Connection ID', 'ID подключения'), c.id, (id) =>
                            change({ id }),
                          )}
                          {field(
                            'base_url',
                            t('API base URL', 'Базовый URL API'),
                            c.base,
                            (base) => change({ base, file: '' }),
                            'https://…',
                          )}
                        </div>
                        <div className="ai-setup-fields">
                          <label>
                            {t('Model catalog', 'Каталог моделей')}
                            <select
                              name="catalog"
                              value={fixed ? 'fixed' : 'dynamic'}
                              disabled={external}
                              onChange={(e) =>
                                change({ catalog: e.target.value as Connection['catalog'] })
                              }
                            >
                              {!external && (
                                <option value="dynamic">
                                  {t('Discover on server', 'Получить на сервере')}
                                </option>
                              )}
                              <option value="fixed">{t('Allowed IDs', 'Разрешённые ID')}</option>
                            </select>
                          </label>
                          {field(
                            'api_key_file',
                            t('Server key file (optional)', 'Файл ключа на сервере (необязательно)'),
                            c.file,
                            (file) => change({ file }),
                            '/etc/blue-soc/keys/provider',
                            'text',
                            hint('file'),
                          )}
                          {external &&
                            field('region', t('Region', 'Регион'), c.region, (region) =>
                              change({ region }),
                            )}
                          {external &&
                            field(
                              'max_cost',
                              t('Cost per call (USD)', 'Цена запроса (USD)'),
                              c.maxCost,
                              (maxCost) => change({ maxCost }),
                              '0.00',
                              'decimal',
                            )}
                        </div>
                        <small id={hint('file').id}>
                          {error === 'file' && setupErrors.file[ru ? 1 : 0] + ' '}
                          {t(
                            'Enter only a path on the server, such as /etc/blue-soc/keys/api or C:\\BlueSOC\\keys\\api on local NTFS.',
                            'Введите только путь на сервере, например /etc/blue-soc/keys/api или C:\\BlueSOC\\keys\\api на локальном диске NTFS.',
                          )}
                        </small>
                        {fixed ? (
                          field(
                            'models',
                            t(
                              'Model IDs, comma or newline separated',
                              'ID моделей через запятую или с новой строки',
                            ),
                            c.models,
                            (models) => change({ models }),
                            '',
                            'text',
                            hint('models'),
                          )
                        ) : (
                          <small>
                            {t(
                              'After restart, use Test connection to load up to 100 models.',
                              'После перезапуска нажмите «Проверить соединение», чтобы загрузить до 100 моделей.',
                            )}
                          </small>
                        )}
                        <small id={hint('models').id}>
                          {error === 'models' && setupErrors.models[ru ? 1 : 0] + ' '}
                          {modelHint(c.kind, ru)}{' '}
                          {external
                            ? t(
                                'Manual synthetic tests only. Case data is excluded.',
                                'Только ручные синтетические тесты. Данные дел не отправляются.',
                              )
                            : local
                              ? t(
                                  'Available for case analysis after local setup.',
                                  'Доступно для анализа дел после настройки локального подключения.',
                                )
                              : null}
                        </small>
                        {responseKinds.includes(c.kind) && c.kind !== 'xai' && (
                          <label className="fc-confirm">
                            <input
                              type="checkbox"
                              name="responses"
                              checked={c.responses}
                              onChange={(e) => change({ responses: e.target.checked })}
                            />
                            {t('Use Responses API', 'Использовать Responses API')}
                          </label>
                        )}
                      </div>
                    )
                  })}
                  <button
                    type="button"
                    disabled={!allowed.length || d.providers.length >= 32}
                    onClick={() =>
                      patch({ providers: [...d.providers, connection(allowed[0], d.providers)] })
                    }
                  >
                    <Plus size={15} />
                    {t('Add provider', 'Добавить провайдера')}
                  </button>
                </>
              )}
            </fieldset>
          )
        })}
        <button
          type="button"
          className="ghost"
          disabled={drafts.length >= 128}
          onClick={() =>
            update([
              ...drafts,
              profile(
                kinds,
                drafts.some((d) => d.scope === 'workspace'),
              ),
            ])
          }
        >
          <Plus size={16} />
          {t('Add profile', 'Добавить профиль')}
        </button>
        <div className="ai-setup-export">
          <p>
            {t(
              'Merge these profiles with existing server settings. The service account must own the configuration and key files. Use mode 0600 on Linux and macOS. On Windows, disable permission inheritance and grant access only to that account. Restart without -ollama and pass the configuration path to start or serve.',
              'Объедините эти профили с настройками на сервере. Владельцем конфигурации и файлов ключей должна быть учётная запись сервиса. В Linux и macOS задайте права 0600. В Windows отключите наследование прав и оставьте доступ только этой учётной записи. При перезапуске уберите -ollama и передайте путь к конфигурации команде start или serve.',
            )}{' '}
            <code>
              {windowsPath
                ? '-ai-config C:\\BlueSOC\\blue-soc-ai.json'
                : '-ai-config /etc/blue-soc/blue-soc-ai.json'}
            </code>
          </p>
          <small>
            {t(
              'Only the file format is checked here. Confirm access and connectivity on the server. Token and cost counters reset on restart. Estimates do not cap provider billing.',
              'Здесь проверяется только формат файла. Проверьте доступ и соединение на сервере. Счётчики токенов и затрат сбрасываются при перезапуске. Оценки не ограничивают счёт провайдера.',
            )}
          </small>
          <div className="ai-setup-actions">
            <button type="button" className="primary" disabled={!ready} onClick={download}>
              <Download size={15} />
              {t('Download JSON', 'Скачать JSON')}
            </button>
            <button type="button" disabled={!ready} onClick={copy}>
              <Copy size={15} />
              {t('Copy JSON', 'Копировать JSON')}
            </button>
            <span role="status" className={!ready || status === 'blocked' ? 'ai-setup-warning' : ''}>
              {feedback()}
            </span>
          </div>
        </div>
      </div>
    </details>
  )
}
