import { useState } from 'react'
import { ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import { failure, post, useAction } from './client'
import { labReady, servicePath, trainingSource, translate } from './model'
import type { Controls } from './sources'
import type { Incident } from './types'

type ExerciseSet = 'control' | 'incident'

export function Exercise({
  service,
  catalog,
  revoke,
  refresh,
  cases,
  inspect,
}: Controls & { cases: Incident[]; inspect: (id: string) => void }) {
  const t = translate(useRussian())
  const action = useAction(revoke, refresh)
  const [receipt, sent] = useState<{ set: ExerciseSet; accepted: number }>()
  if (!labReady(catalog, service)) return null
  if (service.sources.some((s) => trainingSource(s.id) && s.status === 'revoked'))
    return (
      <p>
        {t(
          'A training source was revoked. Use a fresh disposable lab to repeat the exercise.',
          'Учебный источник отозван. Для повторения нужен новый временный стенд.',
        )}
      </p>
    )
  const target = cases?.find(
    (c) => c.example && c.rule === 'auth_denials' && c.route === '/api/login' && c.status === 'open',
  )
  function exercise(set: ExerciseSet) {
    sent(undefined)
    void action.run(
      (signal) => post<{ accepted: number }>(servicePath(service.id) + '/exercise', { set }, signal),
      (result) => sent({ set, accepted: result.accepted }),
    )
  }
  return (
    <details className="svc-panel">
      <summary>{t('Test the workflow', 'Проверить сценарий')}</summary>
      <p>
        {t(
          'Load a fixed set of synthetic log records in separate training sources. Neither set sends requests to the website. The protection check uses real Nginx in this lab.',
          'Загрузите подготовленные вымышленные записи в отдельные учебные источники. Наборы не отправляют запросов к сайту. Для проверки ограничения используется настоящий Nginx стенда.',
        )}
      </p>
      <div className="svc-actions">
        <button type="button" disabled={action.busy} onClick={() => exercise('control')}>
          {t('Load normal activity', 'Загрузить обычную активность')}
        </button>
        <button type="button" disabled={action.busy} onClick={() => exercise('incident')}>
          {t('Load sign-in refusals', 'Загрузить отказы входа')}
        </button>
      </div>
      {receipt && (
        <p role="status">
          {receipt.set === 'control'
            ? t('Normal activity', 'Обычная активность')
            : t('Sign-in refusals', 'Отказы входа')}{' '}
          · {t('Accepted', 'Принято')} {receipt.accepted}
        </p>
      )}
      {target && (
        <div className="svc-actions">
          <button
            className="primary"
            type="button"
            data-case-entry={target.id}
            onClick={() => inspect(target.id)}
          >
            {t('Open incident', 'Открыть инцидент')}
            <ArrowRight size={15} />
          </button>
        </div>
      )}
      {action.error && <p role="alert">{failure(t)}</p>}
    </details>
  )
}
