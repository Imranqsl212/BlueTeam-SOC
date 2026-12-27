import { useRussian } from '../language'
import { translate } from './model'
import type { ExportFormat } from './exports'

function ExecutablePaths() {
  const t = translate(useRussian())
  return (
    <dl className="svc-values">
      <div>
        <dt>{t('Portable kit', 'Переносимый комплект')}</dt>
        <dd>
          <code>./bin/bluesoc</code>
        </dd>
      </div>
      <div>
        <dt>{t('Installed Lite', 'Установленный Lite')}</dt>
        <dd>
          <code>./app/bin/bluesoc</code>
        </dd>
      </div>
      <div>
        <dt>{t('Linux VPS kit', 'Комплект Linux VPS')}</dt>
        <dd>
          <code>./bluesoc-lite</code>
        </dd>
      </div>
      <div>
        <dt>{t('Windows kit or installed Lite', 'Комплект Windows или установленный Lite')}</dt>
        <dd>
          <code>.\bluesoc.exe</code>
          {' · '}
          <code>.\app\bluesoc.exe</code>
        </dd>
      </div>
    </dl>
  )
}

export function PrepareExport({ format }: { format: ExportFormat }) {
  const ru = useRussian()
  const t = translate(ru)
  const cloud = format === 'cloudtrail'
  const edge = format === 'cloudflare'
  const input = edge ? 'firewall.jsonl.gz' : cloud ? 'audit.json.gz' : 'containers.jsonl'
  const guide = edge ? 'docs/service-input-cloudflare' : 'docs/service-input-exports'
  const review = `bluesoc prepare-export -format ${format} -file "$PWD/${input}"`
  return (
    <details className="svc-prepare">
      <summary>{t('Prepare a file locally', 'Подготовить файл локально')}</summary>
      <div className="svc-stack">
        <p>
          {edge
            ? t(
                'Prepare a single authorized Cloudflare zone export for one service in a private folder. The local command needs no account, network connection or API keys.',
                'Подготовьте разрешённую выгрузку одной зоны Cloudflare для одного сервиса в закрытом каталоге. Для локальной команды не нужны аккаунт, сеть и ключи API.',
              )
            : t(
                'Optional terminal steps for one approved snapshot. Run in a private folder on the source machine. No service connection or import is made.',
                'Необязательные шаги в терминале для одной разрешённой выгрузки. Выполняйте в закрытой папке на исходном компьютере. Команда не подключается к сервису и не импортирует записи.',
              )}
        </p>
        <p>
          {t(
            'On Linux and macOS use a folder you own with mode 0700 and a regular file with mode 0600. Replace bluesoc with the path to your verified executable.',
            'В Linux и macOS используйте свою папку с правами 0700 и обычный файл с правами 0600. Вместо bluesoc укажите путь к проверенной программе.',
          )}
        </p>
        <ExecutablePaths />
        <p>
          {t(
            'From another folder use the absolute path. Commands below are for a POSIX shell. Windows requires a protected user-only DACL for the directory and file. See the repository guide.',
            'Из другой папки используйте абсолютный путь. Примеры ниже для оболочки POSIX. В Windows файл и каталог требуют защищённого DACL с доступом только текущему пользователю. См. руководство в репозитории.',
          )}{' '}
          <code>{guide + (ru ? '.ru.md' : '.md')}</code>
        </p>
        <p>
          {t(
            'Use 1–500 records up to 64 KiB each. The input file limit is 4 MiB. Replace the example input name. The first pass only prints a summary.',
            'Выберите 1–500 записей до 64 КиБ каждая и до 4 МиБ на файл. Замените имя входного файла в примере. Первый запуск только печатает сводку.',
          )}
        </p>
        {edge && (
          <p>
            {t(
              'Use firewall_events in JSONL or one gzip member up to 8 MiB expanded. Keep services separate even when they share a zone. Use RFC3339 timestamps with nanoseconds.',
              'Подходит firewall_events в JSONL или один поток gzip до 8 МиБ после распаковки. Разделите сервисы даже в общей зоне. Используйте время RFC3339 с наносекундами.',
            )}
          </p>
        )}
        {cloud && (
          <p>
            {t(
              'CloudTrail accepts JSON or JSONL, optionally a single gzip member up to 8 MiB expanded. Principal IDs and resource ARNs are removed by default. The single-resource rule needs a retained resource reference. Decide before the first import. Only with separate approval, add -refs and the private allowlist path to both commands.',
              'Для CloudTrail подходят JSON или JSONL, в том числе один поток gzip до 8 МиБ после распаковки. По умолчанию ID субъектов и ARN ресурсов удаляются. Правилу по отдельному ресурсу нужна ссылка на него. Решите до первого импорта. Только с отдельным разрешением добавьте -refs с путём к одобренному списку в обе команды.',
            )}
          </p>
        )}
        <pre tabIndex={0}>{review}</pre>
        <p>
          {t(
            'Check the summary. Replace REVIEW_SHA256 with the printed review_sha256 and use a new output name. Repeat the review after any change.',
            'Сверьте сводку. Замените REVIEW_SHA256 выведенным значением review_sha256 и выберите новое имя выходного файла. После изменений повторите проверку.',
          )}
        </p>
        <pre tabIndex={0}>{review + ' -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256'}</pre>
        <small>
          {t(
            'Review the new private JSONL before selecting it below. IDs can remain. Output must fit within 1 MiB.',
            'Проверьте готовый закрытый JSONL до выбора в интерфейсе. В нём могут остаться ID. Размер результата до 1 МиБ.',
          )}
        </small>
      </div>
    </details>
  )
}

export function PairGuide() {
  const ru = useRussian()
  const t = translate(ru)
  return (
    <details className="svc-pair">
      <summary>
        {t('Check Nginx and app files locally', 'Сверить файлы Nginx и приложения локально')}
      </summary>
      <div className="svc-stack">
        <p>
          {t(
            'Optional if you have both files. You can register either source on its own. This terminal command compares samples offline without uploading data or changing settings.',
            'Необязательно. Каждый источник можно зарегистрировать отдельно. Если у вас есть оба файла, команда в терминале сравнит их локально без загрузки данных и изменения настроек.',
          )}
        </p>
        <p>
          {t(
            'Use two approved, complete UTF-8 JSONL copies for one service, environment and period. Each file can contain 1–500 lines of up to 64 KiB, with a final newline and a 1 MiB total limit.',
            'Возьмите две разрешённые копии JSONL в UTF-8 для одного сервиса, среды и периода. В каждом файле до 1 МиБ должно быть 1–500 строк не более 64 КиБ каждая с переводом строки в конце.',
          )}
        </p>
        <p>
          {t(
            'Example from the installed Lite directory on Linux or macOS. Replace the absolute file paths and repeat -route for each approved template. Keep raw records, URLs and secrets out of arguments.',
            'Пример для каталога установленного Lite в Linux или macOS. Укажите свои абсолютные пути и повторите -route для каждого разрешённого шаблона. Не указывайте в аргументах сами записи, полные адреса и секреты.',
          )}
        </p>
        <pre tabIndex={0}>
          {
            './app/bin/bluesoc check-pair -nginx "$HOME/blue-pair-sample/nginx.jsonl" -app "$HOME/blue-pair-sample/app.jsonl" -route /api/orders'
          }
        </pre>
        <small>
          {t(
            'Use the verified program for your kit. On Unix use a private directory (0700) and regular files (0600). Windows requires protected local files and a directory accessible only to your account.',
            'Выберите проверенную программу из своего комплекта. В Unix используйте закрытый каталог (0700) и обычные файлы (0600). В Windows защитите локальные файлы и каталог, оставив доступ только своей учётной записи.',
          )}
        </small>
        <ExecutablePaths />
        <p>
          {t(
            'Start with next_check.guidance. This command ignores request IDs by default. Before trusting IDs, verify that the gateway replaces incoming IDs and the app records only the IDs it forwards.',
            'Сначала прочтите next_check.guidance. По умолчанию команда не учитывает ID запросов. До включения доверия проверьте, что шлюз заменяет входящие ID, а приложение записывает только переданные им ID.',
          )}
        </p>
        <small>
          {t('Synthetic example in the repository', 'Учебный пример в репозитории')}{' '}
          <code>{ru ? 'docs/service-input-pair.ru.md' : 'docs/service-input-pair.md'}</code>
        </small>
      </div>
    </details>
  )
}
