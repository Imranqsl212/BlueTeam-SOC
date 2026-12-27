import { useRussian } from '../language'
import { translate } from './model'
import type { Format } from './types'

const defaults = {
  nginx: 'edge · edge-vps → inputs/nginx.jsonl',
  app: 'backend · app-vps → inputs/app.jsonl',
  linux: 'node · linux-vps → inputs/linux.jsonl',
}

export function ReaderGuide({ format }: { format: Format }) {
  const ru = useRussian()
  const t = translate(ru)
  const single = format === 'nginx' || format === 'app' || format === 'linux'
  return (
    <details className="svc-connection-guide">
      <summary>{t('Prepare a live reader', 'Как подготовить поток')}</summary>
      <div className="svc-stack">
        <p>
          {t(
            'Ask the operator to match the workspace, service ID, environment and resource alias to the approved source in the server’s private -service-inputs file. Configured readers appear here before registration. Never paste credentials or private file paths into this page.',
            'Согласуйте с администратором рабочее пространство, ID сервиса, среду и псевдоним узла. Он задаёт их в закрытом файле сервера для -service-inputs. Здесь появятся настроенные источники. Не вводите учётные данные и локальные пути.',
          )}
        </p>
        <p>
          {t(
            'For file readers, prepare one private append-only file per source. Write one sanitized JSON object per line, including the final newline. Exclude request bodies, credentials and personal data before writing.',
            'Для каждого файлового источника подготовьте отдельный закрытый файл. Добавляйте по одному очищенному объекту JSON с переводом строки в конце. Исключайте тела запросов, секреты и личные данные до записи.',
          )}
        </p>
        {single && (
          <>
            <h3>{t('One Linux VPS', 'Один Linux VPS')}</h3>
            <p>
              {t(
                'For a verified Lite VPS kit, open the included',
                'В проверенном комплекте Lite для VPS откройте файл',
              )}{' '}
              <code>{ru ? 'README.ru.md' : 'README.md'}</code>.{' '}
              {t(
                'Use the private panel on loopback. The default profile uses the following mapping under its private data directory.',
                'Оставьте панель на локальном адресе сервера. В стандартном профиле используется следующая привязка в закрытом каталоге данных.',
              )}
            </p>
            <code>svc-site · site · production</code>
            <code>{defaults[format]}</code>
            <p>
              {t(
                'Review the source before approving startup. Select the same mapping here, confirm collection, then check the first receipt and both timestamps in Infrastructure.',
                'Проверьте источник до согласования запуска. Выберите тот же источник в мастере, подтвердите сбор и сверьте поступление первой записи и обе отметки времени в «Инфраструктуре».',
              )}
            </p>
          </>
        )}
        {format === 'linux' && (
          <>
            <h3>{t('Linux agent and Fleet', 'Linux-агент и Fleet')}</h3>
            <p>
              {t(
                'Use the separate verified node kit. Enroll the device in Fleet with its real architecture and an approved profile. Check the connection, leave the agent stopped and ask the operator to bind the enrollment to this service.',
                'Понадобится отдельный проверенный комплект для узла. Зарегистрируйте устройство в Fleet с его реальной архитектурой и согласованным профилем. Проверьте связь, оставьте агент остановленным и попросите администратора привязать устройство к сервису.',
              )}
            </p>
            <p>
              {t(
                'For a new single-VPS profile only, the documented',
                'Только для нового профиля одного VPS параметр',
              )}{' '}
              <code>--local-agent</code>{' '}
              {t(
                'option gives the operator a local receiver in',
                'из инструкции добавляет локальный приёмник в',
              )}{' '}
              <code>fleet-site</code>.{' '}
              {t(
                'Follow the kit’s binding instructions with the panel stopped. Review and approve the updated profile before restarting.',
                'Выполните привязку по инструкции комплекта при остановленной панели. До повторного запуска проверьте и подтвердите новый профиль.',
              )}
            </p>
            <p>
              {t(
                'Register the configured Fleet reader here first. Start collection only after separate approval. For Minimal, check',
                'Сначала зарегистрируйте в мастере подготовленный источник Fleet. Запускайте сбор только после отдельного согласования. Для профиля Minimal сверьте',
              )}{' '}
              <code>endpoint_health</code> {t('in Fleet and', 'в Fleet и')} <code>heartbeat</code>{' '}
              {t('in the service.', 'в сервисе.')}
            </p>
          </>
        )}
      </div>
    </details>
  )
}

export function VPSDiagnosis() {
  const t = translate(useRussian())
  return (
    <details className="svc-connection-guide">
      <summary>{t('Using the Lite VPS kit?', 'Как проверить комплект Lite для VPS')}</summary>
      <div className="svc-stack">
        <p>
          {t(
            'In the verified kit directory on the VPS, set $site to the existing private profile directory. Check the process, disk reserve and input files locally.',
            'В каталоге проверенного комплекта на VPS укажите в $site закрытый каталог действующего профиля. Проверьте процесс, резерв диска и файлы источников на сервере.',
          )}
        </p>
        <pre tabIndex={0}>./bluesoc-vps diagnose "$site"</pre>
        <p>
          {t(
            'Refresh the service here and confirm the reader status and latest receipt separately. Keep the diagnostic output private.',
            'Обновите сервис в панели и отдельно сверьте состояние источника и время последнего приёма. Храните вывод диагностики в закрытом месте.',
          )}
        </p>
      </div>
    </details>
  )
}

export function LabGuide() {
  const t = translate(useRussian())
  return (
    <details className="svc-connection-guide">
      <summary>
        {t('How to verify a gateway in the private lab', 'Как проверить шлюз на частном стенде')}
      </summary>
      <div className="svc-stack">
        <p>
          {t(
            'Developers can use a separate source checkout prepared for the private lab. Start it locally and open the loopback address printed by the launcher. It uses synthetic services and its own Nginx.',
            'Для проверки разработчику нужна отдельная копия исходного кода с подготовленным частным стендом. Запустите его локально и откройте указанный адрес обратной петли. Стенд использует вымышленные сервисы и собственный Nginx.',
          )}
        </p>
        <pre tabIndex={0}>make protection-lab</pre>
        <p>
          {t(
            'Register Shop and the second site. Check observation, review the test incident and verify a temporary login limit and rollback. Stop the disposable lab from that same checkout when finished.',
            'Подключите магазин и второй сайт. Проверьте режим наблюдения, изучите учебное дело, проверьте временное ограничение входа и отмените его. По завершении остановите временный стенд из той же копии проекта.',
          )}
        </p>
        <pre tabIndex={0}>make protection-lab-stop</pre>
        <p>
          {t(
            'Deployment on your own gateway is unavailable. Future use requires an owner-approved gateway adapter with an isolated route, version checks, explicit approval, automatic expiry and proven rollback. Keep the operator’s gateway configuration unchanged.',
            'Применение на рабочем сайте недоступно. Для него нужен согласованный с владельцем адаптер шлюза с отдельным маршрутом, контролем версий, явным подтверждением, автоматическим истечением срока и проверенной отменой. Сохраните действующую конфигурацию администратора без изменений.',
          )}
        </p>
      </div>
    </details>
  )
}
