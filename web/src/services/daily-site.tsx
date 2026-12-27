import { useRussian } from '../language'
import { translate } from './model'

// Commands are fixed documentation for the packaged profile. Never include
// operator-entered names, tokens, file paths or approvals in shell text.
export function SiteGuide() {
  const t = translate(useRussian())
  return (
    <details className="svc-daily-guide">
      <summary>
        {t('I have one website · Ubuntu 24.04 x64', 'У меня один сайт · Ubuntu 24.04 x64')}
      </summary>
      <ol>
        <li>
          <strong>
            {t('Prepare a new private installation', 'Подготовьте новую частную установку')}
          </strong>
          <p>
            {t(
              'Already running the one-site profile? Skip to step 3. Otherwise verify and unpack the console and Blue Inbox kits. From the console directory, as an ordinary user with systemd user services, run each step separately. Stop on error.',
              'Профиль одного сайта уже работает? Перейдите к шагу 3. Иначе проверьте и распакуйте комплекты консоли и Blue Inbox. Выполняйте команды по одной из каталога консоли под обычной учётной записью с пользовательскими службами systemd. При ошибке остановитесь.',
            )}
          </p>
          <pre>
            {
              'umask 077 &&\nsha256sum -c SHA256SUMS &&\n(cd "$HOME/verified-inbox" && sha256sum -c SHA256SUMS) &&\nsh one-site.sh install "$HOME/verified-inbox" &&\nsh one-site.sh review'
            }
          </pre>
          <p>
            {t(
              'Use the same absolute inbox directory for both steps. Installation starts no collection. Save the owner token in a password manager. Keep it out of commands and URLs.',
              'Укажите один и тот же полный путь к каталогу приёмника на обоих шагах. Установка не запускает сбор. Перенесите токен владельца в менеджер паролей. Не вводите его в команду или URL.',
            )}
          </p>
          <code>$HOME/blue-soc-site/site/owner.token</code>
        </li>
        <li>
          <strong>
            {t('Approve only the reviewed scope', 'Подтвердите только проверенный состав')}
          </strong>
          <p>
            {t(
              'Check the files and ports. Replace REVIEWED_DIGEST with the approval value printed by review. To cancel, leave the services disabled or remove the installation with the command below.',
              'Сверьте файлы и порты. Замените REVIEWED_DIGEST значением approval из вывода review. Для отмены оставьте службы выключенными или удалите установку командой ниже.',
            )}
          </p>
          <pre>
            {
              'sh one-site.sh enable REVIEWED_DIGEST\nsh one-site.sh status\nsystemctl --user is-active blue-soc-site.service blue-soc-site-inbox.service'
            }
          </pre>
          <p>
            {t(
              'Check for two active services and panel=ready. Keep the panel on 127.0.0.1:8123 and the local inbox on 127.0.0.1:19120. For startup without login, confirm linger=yes and verify after reboot.',
              'Убедитесь, что обе службы активны и panel=ready. Оставьте панель на 127.0.0.1:8123, а локальный приёмник на 127.0.0.1:19120. Для запуска без входа в систему проверьте linger=yes и повторите проверку после перезагрузки.',
            )}
          </p>
        </li>
        <li>
          <strong>{t('Select only authorized readers', 'Выберите только разрешённые источники')}</strong>
          <p>
            {t(
              'Open svc-site and select the configured live reader for site in production. Choose edge for Nginx or backend for the application. Review the route templates and each additional source before consenting.',
              'Откройте svc-site и выберите настроенный поток сервиса site в среде production. Для Nginx укажите edge, для приложения — backend. До подтверждения сверьте шаблоны маршрутов и каждый дополнительный источник.',
            )}
          </p>
          <pre>
            {
              'edge · edge-vps\n$HOME/blue-soc-site/site/inputs/nginx.jsonl\nbackend · app-vps\n$HOME/blue-soc-site/site/inputs/app.jsonl'
            }
          </pre>
          <p>
            {t(
              'Only private, per-site JSONL exports in the accepted format work here. Use regular files owned by this account (0600) in a private directory (0700). A shared access log can contain other sites or credentials. If no suitable export exists, cancel and arrange a redacted export first. Leave Nginx and system log permissions unchanged.',
              'Нужны отдельные выгрузки JSONL этого сайта в поддерживаемом формате. Используйте обычные файлы владельца (0600) в закрытом каталоге (0700). Общий журнал может содержать данные других сайтов и секреты. Если подходящей выгрузки нет, отмените подключение и подготовьте обезличенную выгрузку. Не меняйте Nginx и права системных журналов.',
            )}
          </p>
        </li>
        <li>
          <strong>
            {t(
              'Verify a site request and then a notification',
              'Сверьте запрос сайта, затем уведомление',
            )}
          </strong>
          <p>
            {t(
              'In Infrastructure open Check sources and notification delivery. Compare a fresh ordinary site request with its source, route, time and HTTP status. Check each reader separately. A heartbeat or a training event is insufficient.',
              'В разделе «Инфраструктура» откройте «Проверить источники и доставку уведомлений». Сверьте источник, маршрут, время и код ответа свежего обычного запроса сайта. Проверьте каждый поток отдельно. Сигнала агента или учебного примера недостаточно.',
            )}
          </p>
          <pre>sh one-site.sh test-inbox</pre>
          <p>
            {t(
              'This checks the receiver alone. In Notifications review the duty channel. With permission, use Send test notification once. Replace DELIVERY_ID with its full ID from the panel and check the local receipt before enabling a route.',
              'Эта команда проверяет только приёмник. В разделе «Уведомления» сверьте канал duty. При наличии прав нажмите один раз «Отправить тестовое уведомление». Замените DELIVERY_ID полным ID из панели и сверьте местную квитанцию до включения маршрута.',
            )}
          </p>
          <pre>
            {
              'root="$HOME/blue-soc-site" &&\nbin="$root/release-$(cat "$root/current")" &&\n"$bin/blue-inbox" receipt -dir "$root/receipts" -id DELIVERY_ID'
            }
          </pre>
        </li>
        <li>
          <strong>{t('Pause, resume or remove', 'Пауза, возобновление или удаление')}</strong>
          <p>
            {t(
              'Choose one command. Removal keeps data and credentials.',
              'Выберите одну команду. Удаление сохраняет данные и учётные сведения.',
            )}
          </p>
          <pre>sh one-site.sh pause</pre>
          <pre>sh one-site.sh resume</pre>
          <pre>sh one-site.sh remove</pre>
        </li>
      </ol>
    </details>
  )
}
