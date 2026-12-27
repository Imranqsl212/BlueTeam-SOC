import { useRussian } from '../language'
import { httpFormat, translate } from './model'
import type { ServiceInput, SourceInput } from './types'

type Props = {
  workspace: string
  service: ServiceInput
  sources: SourceInput[]
  lab: boolean
}

// Domain, resource and source aliases can repeat. Make the exact
// destination explicit before the operator approves these HTTP records.
export function HTTPBinding({ workspace, service, sources, lab }: Props) {
  const ru = useRussian()
  const t = translate(ru)
  const http = sources.filter((s) => httpFormat(s.format))
  if (!http.length) return null
  return (
    <section className="svc-notice" aria-label={t('HTTP record destination', 'Получатель записей HTTP')}>
      <h3>
        {t('Store HTTP records in', 'Куда поступят записи HTTP')} ·{' '}
        <code>
          {workspace} / {service.id || '…'} / {service.environment || '…'}
        </code>
      </h3>
      <p>
        {t('Source → resource', 'Источник → узел')} ·{' '}
        {http.map((s, i) => (
          <span key={i}>
            {i > 0 && ' · '}
            <code>
              {s.id || '…'} → {s.resource || '…'}
            </code>
          </span>
        ))}
      </p>
      {!lab && (
        <>
          <p>
            {t(
              'Use a separate file for each virtual host and source. Never import a shared proxy log. The domain and IP address do not determine the service.',
              'У каждого сайта и источника должен быть отдельный файл. Не загружайте общий журнал прокси. Домен и IP-адрес не определяют сервис.',
            )}
          </p>
          <details>
            <summary>
              {t('Several sites behind one proxy?', 'Несколько сайтов за одним прокси?')}
            </summary>
            <p>
              {t(
                'Give each site its own service ID. Ask the operator to configure a separate export for each Nginx virtual host and each application. The same machine can appear under both services.',
                'Используйте отдельный ID сервиса для каждого сайта. Попросите администратора разделить выгрузки по виртуальным хостам Nginx и приложениям. Один узел может обслуживать оба сервиса.',
              )}
            </p>
            <p>
              {t(
                'The default Lite VPS profile covers one site. A second live site needs its own approved readers in',
                'Стандартный профиль Lite для VPS рассчитан на один сайт. Для второго нужны отдельные разрешённые потоки в',
              )}{' '}
              <code>-service-inputs</code>.{' '}
              {t('See the repository guide', 'См. инструкцию в репозитории')}{' '}
              <code>{ru ? 'docs/service-input.ru.md' : 'docs/service-input.md'}</code>.
            </p>
          </details>
        </>
      )}
    </section>
  )
}
