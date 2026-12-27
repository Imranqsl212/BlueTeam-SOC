import { useState } from 'react'
import { useRussian } from '../language'
import { useRead } from './client'
import { formatName, servicePath, translate, type Text } from './model'
import { ruleName } from './signals'
import { defaults, sameMinimums, validProfile, type Settings } from './tuning'
import { TuningPanel } from './tuning-panel'
import type { ReadProps } from './protection-panel'

type Rule = {
  id: string
  revision: string
  severity: 'high' | 'medium' | 'low'
  required: string[]
  condition: string
  reason: string
  next: string
  positive: string
  negative: string
  late: string
  group_by: string
}

type Rules = { rules: Rule[]; scoped: boolean; tuning?: Settings }
type Row = [string, string]
type Explanation = Pick<
  Rule,
  'condition' | 'reason' | 'next' | 'positive' | 'negative' | 'late' | 'group_by'
> & { sources: string }

// Only localize revisions that match the documented server definitions.
// A newer revision always falls back to the current text from the server.
const ruV1: Record<string, Explanation> = {
  auth_denials: {
    sources: 'Nginx и приложение',
    group_by: 'Маршрут',
    condition:
      'За 60 секунд поступило не менее пяти запросов. Как минимум четыре и не менее половины получили отказ в приложении и ответ 401 или 403 на прокси. Если за предыдущую минуту было от пяти пар записей, доля отказов должна вырасти также на 25 процентных пунктов.',
    reason:
      'Отказы могут помешать клиентам войти. Если недавно обновляли приложение, важность понижается до средней.',
    next: 'Сравните обе записи каждого отказа с предыдущей минутой и проверьте последние обновления.',
    positive: 'Шесть подтверждённых отказов в восьми запросах после минуты без отказов.',
    negative: 'Рост обычного трафика, неподтверждённые 401 или прежняя доля отказов.',
    late: 'Запоздалая вторая запись может подтвердить отказ. Новые данные уточняют оценку, заметки аналитика сохраняются.',
  },
  admin_change: {
    sources: 'Приложение или Linux',
    group_by: 'Источник, результат входа и маршрут',
    condition:
      'При входе или запросе приложения явно зафиксирован результат admin_success или role_changed.',
    reason: 'Для действий с повышенными правами стоит проверить согласование.',
    next: 'Сверьте исполнителя, согласованное время и заявку с владельцем сервиса.',
    positive: 'Приложение зафиксировало изменение роли.',
    negative: 'Обычный успешный вход или только ответ HTTP 200.',
    late: 'Приоритет имеет последний явно указанный результат в группе. Отсутствие событий не подтверждает восстановление.',
  },
  api_errors: {
    sources: 'Nginx или приложение',
    group_by: 'Маршрут',
    condition:
      'За 60 секунд поступило от пяти запросов. Не менее трёх и не менее 30% вернули 5xx. При пяти и более запросах за прошлую минуту доля должна вырасти минимум на 20 процентных пунктов. Второе основание — p95 от 1000 мс и рост как минимум вдвое по сравнению с пятью или более предыдущими запросами.',
    reason: 'Это показатель доступности. Возможны обновление или сбой зависимой службы.',
    next: 'Сверьте состояние сервиса и время обновлений. Установите причину независимо.',
    positive: 'После десяти успешных запросов три из десяти вернули 502.',
    negative: 'Один медленный запрос или ещё десять успешных.',
    late: 'Соседние интервалы пересчитываются. Восстановление можно увидеть при пяти и более запросах, не менее 90% успешных ответов и p95 ниже 1000 мс.',
  },
  availability_failed: {
    sources: 'Локальная проверка приложения',
    group_by: 'Источник и узел приложения',
    condition: 'Две последовательные проверки не подтвердили готовность за 90 секунд.',
    reason:
      'Локальное приложение не подтвердило готовность. Доступность по внешнему адресу может отличаться.',
    next: 'Проверьте согласованный процесс, ответ приложения на проверку и последние обновления.',
    positive: 'Ответ 503 с ожидаемой меткой, через 30 секунд превышено время ожидания.',
    negative:
      'Один тайм-аут, повтор той же записи, разные приложения или успешная проверка между сбоями.',
    late: 'Определяющим остаётся время последней проверки. Восстановление подтверждает успешный ответ с ожидаемой меткой. Отсутствия записей недостаточно.',
  },
  service_stopped: {
    sources: 'Linux',
    group_by: 'Источник и служба',
    condition: 'В журнале указано событие service_stop или service_failed для наблюдаемой службы.',
    reason: 'Остановка зависимости может прервать работу сайта.',
    next: 'Сверьте план обслуживания, состояние службы и доступность приложения.',
    positive: 'Наблюдаемая служба сообщила о сбое.',
    negative: 'Та же служба запустилась после остановки.',
    late: 'Учитывается более позднее событие. Более ранний запуск или запуск другой службы не снимает сигнал.',
  },
  file_review: {
    sources: 'Linux · отдельная проверка файла через Fleet',
    group_by: 'Источник и метка файла',
    condition:
      'Результат проверки отличается от согласованного эталона или получить результат не удалось.',
    reason:
      'Согласованную версию подтвердить не удалось. Возможны обновление или изменение прав доступа.',
    next: 'Сверьте версию, время обновления и доступ к файлу с владельцем сервиса.',
    positive: 'Проверка сообщила об отличии от эталона или о недоступности файла.',
    negative: 'Метаданные изменились, но проверка подтверждает совпадение файла с эталоном.',
    late: 'Только более позднее совпадение для той же метки и источника подтверждает восстановление. При равном времени сначала учитывается отличие, затем ошибка чтения, затем совпадение.',
  },
  unexpected_process: {
    sources: 'Linux и заданный список процессов',
    group_by: 'Источник и процесс',
    condition:
      'При запуске или наблюдении обнаружен процесс за пределами непустого списка этого источника.',
    reason: 'Наблюдаемые процессы отличаются от согласованного профиля.',
    next: 'Проверьте пакет, владельца службы и план изменений.',
    positive: 'Появился worker на узле, где ожидается только server.',
    negative: 'Процесс в списке или список не задан.',
    late: 'Показывается последнее подходящее наблюдение. Отсутствие событий не подтверждает завершение процесса.',
  },
  visibility_lost: {
    sources: 'Подключённый поток',
    group_by: 'Источник',
    condition: 'Чтение включённого источника прервалось.',
    reason: 'При пропусках по малому числу запросов нельзя судить о доступности и восстановлении.',
    next: 'Проверьте последнее успешное чтение, права доступа, связь с агентом и очередь.',
    positive: 'Настроенный журнал стал недоступен.',
    negative: 'Файл читается, новых записей нет или оператор поставил чтение на паузу.',
    late: 'Более позднее подтверждение от того же источника может снять сигнал. Старые записи его не снимают.',
  },
  container_restarts: {
    sources: 'Выгрузка Docker',
    group_by: 'Источник и идентификатор контейнера',
    condition: 'Как минимум три разных события перезапуска одного контейнера за 60 секунд.',
    reason: 'Повторные перезапуски могут прервать работу сервиса. Причина пока неизвестна.',
    next: 'Сверьте время обновлений, проверки доступности и политику перезапуска.',
    positive: 'Три перезапуска одного контейнера за 45 секунд.',
    negative: 'Три запуска, копии одного события или перезапуски разных контейнеров.',
    late: 'Сохраняется последний подходящий интервал. Отсутствие событий не подтверждает восстановление.',
  },
  cloud_change: {
    sources: 'Выгрузка AWS CloudTrail',
    group_by: 'Источник, идентификатор ресурса и действие',
    condition:
      'В запросе управления указан один ресурс и явный признак readOnly=false. Ошибки в записи нет.',
    reason: 'Зафиксирован запрос на изменение. Состояние ресурса ещё предстоит проверить.',
    next: 'Сверьте учётную запись в аудите, заявку и состояние ресурса с владельцем.',
    positive: 'Запрос UpdateRole для одного ресурса с явным признаком записи.',
    negative: 'Чтение, зарегистрированная ошибка, отсутствующий признак или неоднозначный ресурс.',
    late: 'Показывается последний подходящий запрос. Последующее чтение не устанавливает результат записи.',
  },
}

function fields(rule: Rule, t: Text, localize: boolean) {
  const ru =
    localize && rule.revision === 'service-v1' && Object.hasOwn(ruV1, rule.id) ? ruV1[rule.id] : null
  const description = ru || rule
  const rows: Row[] = [
    [t('Required inputs', 'Необходимые данные'), ru?.sources || rule.required.join(' + ')],
    [t('Condition', 'Условие'), description.condition],
    [t('Why it matters', 'Почему важно'), description.reason],
    [t('Next check', 'Что проверить'), description.next],
    [t('Would match', 'Пример срабатывания'), description.positive],
    [t('Would not match', 'Когда не сработает'), description.negative],
    [t('Group by', 'Группировка'), description.group_by],
    [t('Late records', 'Запоздавшие записи'), description.late],
  ]
  return { rows, localized: !!ru }
}

function Rows({ rows }: { rows: Row[] }) {
  return (
    <dl className="svc-values">
      {rows.map(([label, value]) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  )
}

function RuleDetails({ rule, profile }: { rule: Rule; profile?: Settings }) {
  const field =
    rule.id === 'auth_denials' ? 'min_denied' : rule.id === 'api_errors' ? 'min_errors' : undefined
  const changed = field && validProfile(profile) && profile[field] !== defaults[field]
  const ru = useRussian()
  const t = translate(ru)
  const { rows, localized } = fields(rule, t, ru)
  const level = {
    high: t('High', 'Высокая'),
    medium: t('Medium', 'Средняя'),
    low: t('Low', 'Низкая'),
  }[rule.severity]
  return (
    <details className="svc-rule">
      <summary>
        {ruleName(rule.id, t)} · {level} · {rows[0][1]}
      </summary>
      <div className="svc-stack">
        <p>
          <code>{rule.id}</code> · {t('Revision', 'Версия')} <code>{rule.revision}</code>
        </p>
        {changed && field && profile && (
          <p className="svc-warn">
            {field === 'min_denied'
              ? t('Service minimum for sign-in refusals', 'Минимум отказов входа для сервиса')
              : t('Service minimum for 5xx responses', 'Минимум ответов 5xx для сервиса')}{' '}
            · {profile[field]}.{' '}
            {t(
              'The baseline rule and examples below use',
              'Базовое правило и примеры ниже используют порог',
            )}{' '}
            {defaults[field]}.
          </p>
        )}
        <Rows rows={rows} />
        {localized && (
          <details>
            <summary>Описание сервера на английском</summary>
            <div lang="en">
              <Rows rows={fields(rule, translate(false), false).rows} />
            </div>
          </details>
        )}
      </div>
    </details>
  )
}

export function DetectionRules({ detail, revoke, refresh, retry }: ReadProps) {
  const t = translate(useRussian())
  const [open, toggle] = useState(false)
  const [generation, bump] = useState(0)
  const [receipt, record] = useState<Settings>()
  const path = servicePath(detail.service.id) + '/rules'
  const result = useRead<Rules>(
    open ? path : '',
    revoke,
    refresh,
    15000,
    JSON.stringify([path, generation]),
  )
  const profile = result?.data?.tuning
  function reload(saved?: Settings) {
    record(saved)
    bump((v) => v + 1)
  }
  const sources = [
    ...new Set(
      detail.service.sources?.filter((s) => s.status !== 'revoked').map((s) => formatName(s.format, t)),
    ),
  ]
  return (
    <details
      className="svc-panel svc-rules"
      onToggle={(event) => {
        // React also dispatches toggles from the nested rule and comparison details.
        if (event.target !== event.currentTarget) return
        toggle(event.currentTarget.open)
        if (event.currentTarget.open) reload()
      }}
    >
      <summary>{t('Detection rules', 'Правила обнаружения')}</summary>
      {open && (
        <div className="svc-stack">
          <p>
            {t('Registered inputs', 'Зарегистрированные источники')} ·{' '}
            {sources.join(', ') || t('None', 'Нет')}.{' '}
            {t(
              'Check source health and the required fields before interpreting a rule. A saved regression test does not change these rules.',
              'Чтобы оценить применимость правила, проверьте состояние источников и наличие нужных полей. Сохранённый тест не меняет эти правила.',
            )}
          </p>
          {!result ? (
            <p role="status">{t('Loading rules…', 'Загружаем правила…')}</p>
          ) : result.failed || result.data?.scoped !== true || !Array.isArray(result.data.rules) ? (
            <p role="alert">
              {t('Rules are unavailable.', 'Правила недоступны.')}{' '}
              <button onClick={retry}>{t('Retry', 'Повторить')}</button>
            </p>
          ) : (
            <>
              {receipt &&
                (profile?.revision === receipt.revision && sameMinimums(profile, receipt) ? (
                  <p role="status" data-tone="ok">
                    {t(
                      'Thresholds saved and verified for new service records.',
                      'Пороги сохранены и проверены для новых записей сервиса.',
                    )}
                  </p>
                ) : (
                  <p role="alert">
                    {t(
                      'The current profile differs from the saved revision. Check the latest settings.',
                      'Текущий профиль отличается от сохранённой версии. Проверьте последние настройки.',
                    )}
                  </p>
                ))}
              {profile && (
                <TuningPanel
                  service={detail.service.id}
                  current={profile}
                  manage={detail.capabilities.manage}
                  path={path}
                  revoke={revoke}
                  reload={reload}
                />
              )}
              {result.data.rules.length ? (
                result.data.rules.map((r) => (
                  <RuleDetails key={r.id + '-' + r.revision} rule={r} profile={profile} />
                ))
              ) : (
                <p>
                  {t('No rules returned for this service.', 'Для этого сервиса правила не получены.')}
                </p>
              )}
            </>
          )}
        </div>
      )}
    </details>
  )
}
