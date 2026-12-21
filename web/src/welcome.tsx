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
        <button onClick={() => (receiver ? enter(receiver) : choose(panel === 'fleet' ? '' : 'fleet'))}>
          <Server size={19} />
          {t('Connect a server', 'Подключить сервер')}
          <ArrowRight size={16} />
        </button>
        {!receiver && panel === 'fleet' && (
          <section>
            <h2>{t('Enable the receiver', 'Включить приёмник')}</h2>
            <p>
              {t(
                'Stop Lite with Ctrl+C. Restart with the same home, the private IP of this machine and a DNS name that resolves to it on the server. Replace the example values.',
                'Остановите Lite сочетанием Ctrl+C. Укажите тот же каталог, частный IP этой машины и DNS-имя, доступное с сервера. Замените значения в примере.',
              )}
            </p>
            <code>
              ./bluesoc start -home ./private -fleet-listen 192.168.1.10:9443 -fleet-host soc.internal
              -fleet-workspace fleet-office
            </code>
            <p>
              {t(
                'Only the TLS receiver needs to be reachable. The console stays on loopback. Confirm private routing, firewall access and synchronized clocks. Reopen this page and choose Connect a server.',
                'С сервера нужен доступ только к приёмнику TLS. Консоль останется на локальном адресе. Проверьте маршрут, доступ через межсетевой экран и синхронизацию времени. Снова откройте эту страницу и выберите «Подключить сервер».',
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
                'In a terminal next to the executable, replace the example path with a trusted Lite backup. The command refuses to overwrite a database.',
                'В терминале рядом с программой замените путь в примере на путь к доверенной копии Lite. Существующая база не будет перезаписана.',
              )}
            </p>
            <code>./bluesoc start -home ./restored -restore ./backup.db</code>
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
