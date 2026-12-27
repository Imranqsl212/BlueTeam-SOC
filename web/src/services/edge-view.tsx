import { ArrowRight } from 'lucide-react'
import { useRussian } from '../language'
import { edgeAction, edgeModule, validEdge, type EdgeScope } from './edge'
import { translate } from './model'
import type { Filters } from './types'

export type OpenEdge = (filters: Filters, entry: string) => void
type Group = 'action' | 'edge_source'

export function EdgeScopeNote() {
  const t = translate(useRussian())
  return (
    <p>
      {t(
        'Cloudflare can log several WAF matches for one request. A match alone cannot establish the final response. HTTP metrics and local Nginx controls exclude these imports.',
        'Cloudflare может записать несколько совпадений веб-фильтра для одного запроса. По ним нельзя установить итоговый ответ. Метрики HTTP и локальная защита Nginx не учитывают эти записи.',
      )}
    </p>
  )
}

export function EdgeSummary({ open, ...scope }: EdgeScope & { open: OpenEdge }) {
  const ru = useRussian()
  const t = translate(ru)
  const { edge, from, to } = scope
  if (edge === undefined) return null
  if (!edge || !validEdge(scope))
    return (
      <p role="alert">
        {t(
          'Unable to verify the Cloudflare totals. Refresh this service.',
          'Не удалось сверить итоги Cloudflare. Обновите сервис.',
        )}
      </p>
    )

  const number = new Intl.NumberFormat(ru ? 'ru-RU' : 'en-US').format
  const period: Filters = { from, to, kind: 'edge_decision' }
  function group(key: Group, values: Record<string, number>) {
    const actions = key === 'action'
    const title = actions
      ? t('Cloudflare action', 'Действие Cloudflare')
      : t('Cloudflare module', 'Модуль Cloudflare')
    const more = actions ? t('More actions', 'Другие действия') : t('More modules', 'Другие модули')
    const ordered = Object.entries(values).sort(([a, n], [b, m]) => m - n || a.localeCompare(b))
    const row = ([code, count]: [string, number]) => {
      const entry = 'edge:' + key + ':' + code
      const label = actions ? edgeAction(code, t) : edgeModule(code, t)
      return (
        <li key={code}>
          <button
            type="button"
            data-report-entry={entry}
            onClick={() => open({ ...period, [key]: code }, entry)}
          >
            <span className="svc-edge-code">
              {label.toLowerCase() !== code && <strong>{label}</strong>}
              <code>{code}</code>
            </span>
            <span>
              {number(count)} <ArrowRight size={13} />
            </span>
          </button>
        </li>
      )
    }
    return (
      <div>
        <h3>{title}</h3>
        <ul>{ordered.slice(0, 4).map(row)}</ul>
        {ordered.length > 4 && (
          <details>
            <summary>
              {more} · {number(ordered.length - 4)}
            </summary>
            <ul>{ordered.slice(4).map(row)}</ul>
          </details>
        )}
      </div>
    )
  }

  return (
    <details className="svc-edge">
      <summary>
        {t('Cloudflare · Imported WAF records', 'Cloudflare · Записи веб-фильтра из файла')} ·{' '}
        {number(edge.decisions)}
      </summary>
      <div className="svc-stack">
        <EdgeScopeNote />
        {edge.decisions === 0 ? (
          <p>
            {t(
              'No imported Cloudflare records in this interval.',
              'В этом периоде нет импортированных записей Cloudflare.',
            )}
          </p>
        ) : (
          <>
            <button type="button" data-report-entry="edge:all" onClick={() => open(period, 'edge:all')}>
              {t('View Cloudflare records', 'Открыть записи Cloudflare')} <ArrowRight size={15} />
            </button>
            <div className="svc-groups">
              {group('action', edge.by_action)}
              {group('edge_source', edge.by_source)}
            </div>
          </>
        )}
      </div>
    </details>
  )
}
