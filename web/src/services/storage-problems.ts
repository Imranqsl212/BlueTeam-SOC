import type { Text } from './model'
import type { Source } from './types'

type Check = Pick<Source, 'reason' | 'mode' | 'status'>

export function storageProblem(source: Check, t: Text) {
  if (source.status === 'revoked' || source.status === 'paused') return
  switch (source.reason) {
    case 'storage_limit':
      return t(
        'Capacity check failed. Check the workspace record and byte limits and the server disk reserve. Freeing disk space alone cannot lower the retained counts.',
        'Не удалось подтвердить запас места. Проверьте лимиты записей и объёма в рабочем пространстве и резерв диска сервера. Освобождение места на диске не уменьшает объём сохранённых записей.',
      )
    case 'storage_unavailable':
      return t(
        'Storage is unavailable. Ask the operator to check database access and storage health.',
        'Хранилище недоступно. Попросите администратора проверить доступ к базе данных и состояние хранилища.',
      )
  }
}

export function preserveSource(mode: Source['mode'], t: Text) {
  return mode === 'live'
    ? t(
        'Keep the original files and retained evidence. The live reader retries automatically when storage recovers and the limits permit.',
        'Сохраните исходные файлы и доказательства. После восстановления хранилища и при достаточном запасе места источник автоматически повторит чтение.',
      )
    : t(
        'Keep the reviewed file. Imports require a new confirmation. Check the accepted records before trying again.',
        'Сохраните проверенный файл. Для повторного импорта нужно новое подтверждение. Сначала сверьте уже принятые записи.',
      )
}
