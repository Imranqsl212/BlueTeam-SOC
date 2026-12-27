import { useState } from 'react'
import { useRussian } from '../language'
import { example } from './import'
import { formatName, translate } from './model'
import type { Format } from './types'

// Keep the sample stable while the live view refreshes behind an open panel.
export function FormatExample({ format, route }: { format: Format; route: string }) {
  const [time] = useState(() => new Date().toISOString())
  const t = translate(useRussian())
  return (
    <div className="svc-stack">
      <strong>{formatName(format, t)}</strong>
      {format === 'docker' && (
        <>
          <p>
            {t(
              'Use an approved container export. Keep the full container ID and the exact integer timeNano. Omit image names, labels and arbitrary log messages. Blue SOC shows a container reference.',
              'Используйте разрешённую выгрузку контейнеров. Сохраните полный ID контейнера и целое число timeNano без округления. Исключите имена образов, метки и текст сообщений. В интерфейсе отображается ссылка на контейнер.',
            )}
          </p>
          <p>
            {t(
              'For a reviewed log export, keep only the level inside log. An optional container_id links the same container on this resource.',
              'Для очищенного журнала оставьте внутри log только уровень сообщения. Поле container_id позволяет связать записи одного контейнера на этом узле.',
            )}
          </p>
        </>
      )}
      {format === 'cloudflare' && (
        <p>
          {t(
            'Synthetic example of the six prepared fields. Keep the ID and match index created by prepare-export. Original Logpush rows, hostnames, client addresses and request fields stay off the panel.',
            'Учебный пример шести подготовленных полей. Сохраните ID и индекс совпадения из prepare-export. Исходные строки Logpush, имена хостов, адреса клиентов и данные запросов остаются вне панели.',
          )}
        </p>
      )}
      {format === 'cloudtrail' && (
        <p>
          {t(
            'Use one approved CloudTrail Management event per line, version 1.07 or later in 1.x. Omit names, session suffixes, addresses, credentials and request details. A reviewed principal ID or a single resource ARN can provide a reference. An audit event alone cannot prove success.',
            'В каждой строке — одно разрешённое событие CloudTrail Management версии 1.07 или выше в ветке 1.x. Исключите имена, суффиксы сессий, адреса, ключи и детали запросов. Проверенный ID субъекта или один ARN ресурса дают ссылку для сопоставления. Запись аудита не подтверждает успех операции.',
          )}
        </p>
      )}
      <pre tabIndex={0}>{example(format, route, time)}</pre>
      {format === 'docker' && (
        <pre tabIndex={0}>{JSON.stringify({ time, stream: 'stdout', log: '{"level":"info"}' })}</pre>
      )}
    </div>
  )
}
