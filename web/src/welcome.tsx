import { useState } from 'react'
import {
  ArrowRight,
  DatabaseBackup,
  FileInput,
  FlaskConical,
  FolderPlus,
  Server,
  ShieldHalf,
} from 'lucide-react'
import { request, type State } from './api'
import './welcome.css'

type Props = {
  state: State
  ru: boolean
  language: () => void
  enter: (id: string) => void
  upload: () => void
}
export function Welcome({ state, ru, language, enter, upload }: Props) {
  const [panel, choose] = useState('')
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const t = (en: string, local: string) => (ru ? local : en)
  const spaces = state.workspaces.filter((id) => id !== 'demo-third-export')
  const receiver = state.fleet_workspace
  const fleetSpaces = spaces.filter((id) => id.startsWith('fleet-'))
  const receiverFlags = ' -port 0 -fleet-listen 192.168.1.10:9443 -fleet-host soc.internal'
  return (
    <section className="bs-start" aria-labelledby="welcome">
      <div className="bs-intro">
        <div>
          <ShieldHalf size={32} />
          <span>Blue SOC Lite</span>
        </div>
        <button onClick={language} lang={ru ? 'en' : 'ru'}>
          {ru ? 'English' : 'Русский'}
        </button>
      </div>
      <h1 id="welcome">{t('Choose where to begin', 'С чего начнём?')}</h1>
      <p>
        {t(
          'Your evidence stays in this installation. You can investigate without a model or a cloud account.',
          'Данные хранятся в этой установке. Для расследования не нужны модель или облачный аккаунт.',
        )}
      </p>
      {spaces.length > 0 && (
        <div className="bs-resume">
          <label>
            {t('Open a workspace', 'Открыть пространство')}
            <select
              aria-label={t('Open a workspace', 'Открыть пространство')}
              value=""
              onChange={(e) => enter(e.target.value)}
            >
              <option value="" disabled>
                {t('Choose…', 'Выберите…')}
              </option>
              {spaces.map((w) => (
                <option key={w}>{w}</option>
              ))}
            </select>
          </label>
        </div>
      )}
      <div className="bs-actions">
        <button onClick={() => enter('demo-third-export')}>
          <FlaskConical />
          <strong>{t('Try the sample', 'Открыть пример')}</strong>
          <span>
            {t(
              'Follow a rule match through a case, replay the timeline and compare two rules. All events are synthetic.',
              'Проследите за срабатыванием правила, восстановите ход событий и сравните две версии. Данные синтетические.',
            )}
          </span>
          <ArrowRight />
        </button>
        <button aria-expanded={panel === 'new'} onClick={() => choose(panel === 'new' ? '' : 'new')}>
          <FolderPlus />
          <strong>{t('Create my workspace', 'Создать пространство')}</strong>
          <span>
            {t(
              'Start with an empty log workspace. Its events and cases are separate from the sample.',
              'Начните с пустого пространства для журналов. Его события и дела отделены от примера.',
            )}
          </span>
          <ArrowRight />
        </button>
      </div>
      {panel === 'new' && (
        <form
          className="bs-setup"
          onSubmit={async (e) => {
            e.preventDefault()
            if (busy) return
            const name = String(new FormData(e.currentTarget).get('name'))
            wait(true)
            fail('')
            try {
              const result = await request<{ workspace: string }>('/workspaces', { name })
              enter(result.workspace)
            } catch (error) {
              fail(String(error))
            } finally {
              wait(false)
            }
          }}
        >
          <label>
            {t('Workspace ID', 'Идентификатор')} <span>local-</span>
            <input
              required
              name="name"
              autoFocus
              pattern="[a-z0-9][a-z0-9_\-]{0,47}"
              placeholder="north"
              maxLength={48}
            />
          </label>
          <button disabled={busy} className="primary">
            {t('Create workspace', 'Создать')}
          </button>
          <small>
            {t(
              'Use lowercase Latin letters, numbers, underscores or hyphens. Begin with a letter or number.',
              'Латинские строчные буквы, цифры, дефис или подчёркивание. Первый символ — буква или цифра.',
            )}
          </small>
          {error && <p role="alert">{error}</p>}
        </form>
      )}
      <div className="bs-more">
        <button
          aria-expanded={receiver ? undefined : panel === 'fleet'}
          onClick={() => (receiver ? enter(receiver) : choose(panel === 'fleet' ? '' : 'fleet'))}
        >
          <Server size={19} />
          {t('Connect a server', 'Подключить сервер')}
          <ArrowRight size={16} />
        </button>
        {!receiver && panel === 'fleet' && (
          <section>
            <h2>{t('Enable the receiver', 'Включить приёмник')}</h2>
            <p>
              {t(
                'The receiver is off. Stop Lite with Ctrl+C. To reconnect devices, repeat the original command. Keep the same -home and its receiver directory, -fleet-workspace, -fleet-host, -fleet-listen IP and port, and -fleet-indexed setting. If you used serve, keep the original -fleet-dir.',
                'Приёмник выключен. Остановите Lite сочетанием Ctrl+C. Для повторного подключения устройств используйте исходную команду. Сохраните -home и каталог receiver в нём, -fleet-workspace, -fleet-host, адрес и порт -fleet-listen и прежний режим -fleet-indexed. Для serve сохраните исходный -fleet-dir.',
              )}
            </p>
            {fleetSpaces.length ? (
              <p role="note">
                {t('Saved Fleet workspaces', 'Сохранённые пространства Fleet')} ·{' '}
                <strong>{fleetSpaces.join(', ')}</strong>.{' '}
                {t(
                  'Confirm the previous settings before restarting. Changing the workspace can hide devices and interrupt delivery.',
                  'Перед перезапуском сверьте прежние настройки. При смене пространства устройства могут исчезнуть из списка, а доставка записей прервётся.',
                )}
              </p>
            ) : (
              <>
                <p>
                  {t(
                    'First setup only. The default workspace is fleet-main. Keep your current -home. Replace the example IP with a private address on this machine and soc.internal with a name or IP reachable from your server.',
                    'Только для первого подключения. Пространство по умолчанию — fleet-main. Сохраните текущий -home. Укажите частный IP этой машины, а вместо soc.internal — имя или IP, доступные с вашего сервера.',
                  )}
                </p>
                <details>
                  <summary>
                    {t('macOS or Linux installer', 'Установка одной командой на macOS или Linux')}
                  </summary>
                  <code>
                    {'"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc/data"' +
                      receiverFlags}
                  </code>
                </details>
                <details>
                  <summary>
                    {t('Windows x64 installer · PowerShell', 'Установка на Windows x64 · PowerShell')}
                  </summary>
                  <code>
                    {String.raw`& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data"` +
                      receiverFlags}
                  </code>
                </details>
                <details>
                  <summary>
                    {t('Unpacked macOS or Linux archive', 'Распакованный архив для macOS или Linux')}
                  </summary>
                  <code>{'./bin/bluesoc start -home ./private' + receiverFlags}</code>
                </details>
              </>
            )}
            <p>
              {t(
                'Keep the console on loopback. Only the TLS receiver needs a private route from the server. Check the certificate name and clocks. Open the newly printed local URL and choose Connect a server.',
                'Оставьте консоль на локальном адресе. С сервера по частной сети нужен доступ только к приёмнику TLS. Проверьте имя в сертификате и часы. Откройте новый адрес из терминала и выберите «Подключить сервер».',
              )}
            </p>
          </section>
        )}
        <button onClick={upload}>
          <FileInput size={19} />
          {t('Import existing logs', 'Импортировать журналы')}
          <ArrowRight size={16} />
        </button>
        <button
          aria-expanded={panel === 'restore'}
          onClick={() => choose(panel === 'restore' ? '' : 'restore')}
        >
          <DatabaseBackup size={19} />
          {t('Restore a backup', 'Восстановить копию')}
          <ArrowRight size={16} />
        </button>
        {panel === 'restore' && (
          <section>
            <h2>{t('Restore into a new directory', 'Восстановление в новый каталог')}</h2>
            <p>
              {t(
                'Replace the backup path with your trusted Lite snapshot. Choose a new private -home outside the application folder so uninstalling the app keeps your restored data. Lite refuses to overwrite an existing database.',
                'Укажите путь к доверенной копии Lite. Для -home выберите новый закрытый каталог вне папки программы, чтобы данные сохранились после её удаления. Lite откажется перезаписать существующую базу.',
              )}
            </p>
            <details>
              <summary>
                {t('macOS or Linux installer', 'Установка одной командой на macOS или Linux')}
              </summary>
              <code>
                {
                  '"$HOME/.blue-soc/app/bin/bluesoc" start -home "$HOME/.blue-soc-restored" -restore "$HOME/backup.db"'
                }
              </code>
            </details>
            <details>
              <summary>
                {t('Windows x64 installer · PowerShell', 'Установка на Windows x64 · PowerShell')}
              </summary>
              <code>{String.raw`& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite-Restored" -restore "$env:LOCALAPPDATA\backup.db"`}</code>
            </details>
            <details>
              <summary>
                {t('Unpacked macOS or Linux archive', 'Распакованный архив для macOS или Linux')}
              </summary>
              <code>
                {'./bin/bluesoc start -home "$HOME/.blue-soc-restored" -restore "$HOME/backup.db"'}
              </code>
            </details>
            <p>
              {t(
                'To reopen the restored data, repeat the command with the same -home and omit -restore and its path. The usual launcher still opens your original data.',
                'Чтобы снова открыть восстановленные данные, повторите команду с тем же -home без параметра -restore и пути к копии. Обычный запуск откроет прежние данные.',
              )}
            </p>
            <p>
              {t(
                'Lite evidence only. Back up receiver state and certificates separately. Team requires a paired restore.',
                'Восстанавливаются только данные Lite. Состояние приёмника и сертификаты сохраняйте отдельно. Для Team требуется согласованная пара копий.',
              )}
            </p>
          </section>
        )}
      </div>
    </section>
  )
}
