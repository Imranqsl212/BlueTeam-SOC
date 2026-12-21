import { useEffect, useMemo, useState } from 'react'
import {
  BellRing,
  CornerDownLeft,
  FilePlus2,
  Globe2,
  Pause,
  Play,
  SkipForward,
  StepBack,
  StepForward,
  Workflow,
} from 'lucide-react'
import type { ReplayProps } from '../api'
import { useRussian } from '../language'
import { clockPattern, parseClock, position, timestamps, snapshotRows, visibleSnapshot } from './model'
import './replay.css'

export function Replay({ events, until, seek }: ReplayProps) {
  const ru = useRussian()
  const times = useMemo(() => timestamps(events), [events])
  if (!times.length)
    return (
      <p className="rp-empty">
        {ru ? 'Нет событий с отметками времени.' : 'No event timestamps available.'}
      </p>
    )
  return <Controls times={times} until={until} seek={seek} />
}

function Controls({
  times,
  until,
  seek,
}: {
  times: string[]
  until: string
  seek: ReplayProps['seek']
}) {
  const ru = useRussian()
  const { first, now, before, after, span, offset, atOffset, cutoff } = position(times, until)
  const [playing, setPlaying] = useState(false)
  const clock = now.slice(11, -1)
  const day = now.slice(0, 10)
  const [draftClock, setDraft] = useState<string>()
  const [draftDate, setDate] = useState<string>()
  const draft = draftClock ?? clock
  const date = draftDate ?? day
  const firstDay = first.slice(0, 10)
  const lastDay = times.at(-1)!.slice(0, 10)
  const multiDay = firstDay !== lastDay
  // A seek can cross midnight by just one nanosecond. Derive both fields
  // from the same snapshot unless the analyst is currently editing them.
  function resetDraft() {
    setDraft(undefined)
    setDate(undefined)
  }
  // Schedule one step only after the parent has committed the prior snapshot.
  const next = after && cutoff(after)
  useEffect(() => {
    if (!playing || next === undefined) return
    const timer = setTimeout(() => {
      if (!next) setPlaying(false)
      seek(next)
    }, 1100)
    return () => clearTimeout(timer)
  }, [playing, next, seek])

  function go(time: string) {
    setPlaying(false)
    resetDraft()
    seek(cutoff(time))
  }

  return (
    <div
      className="rp-controls"
      role="group"
      aria-label={ru ? 'Воспроизведение по времени события' : 'Event-time replay'}
    >
      <div className="rp-transport">
        <button
          type="button"
          className="ghost"
          title={ru ? 'К предыдущей отметке времени' : 'Previous event time'}
          aria-label={ru ? 'На шаг назад' : 'Step back'}
          disabled={!before}
          onClick={() => before && go(before)}
        >
          <StepBack size={16} aria-hidden />
        </button>
        <button
          type="button"
          className="rp-play"
          disabled={times.length < 2}
          title={
            playing
              ? ru
                ? 'Приостановить'
                : 'Pause replay'
              : ru
                ? 'Показывать события по времени'
                : 'Play one event time per step'
          }
          aria-label={
            playing ? (ru ? 'Приостановить' : 'Pause replay') : ru ? 'Воспроизвести' : 'Play replay'
          }
          onClick={() => {
            resetDraft()
            if (!playing && !after) seek(first)
            setPlaying(!playing)
          }}
        >
          {playing ? <Pause size={15} aria-hidden /> : <Play size={15} aria-hidden />}
        </button>
        <button
          type="button"
          className="ghost"
          title={ru ? 'К следующей отметке времени' : 'Next event time'}
          aria-label={ru ? 'На шаг вперёд' : 'Step forward'}
          disabled={!after}
          onClick={() => after && go(after)}
        >
          <StepForward size={16} aria-hidden />
        </button>
      </div>
      <input
        type="range"
        min={0}
        max={span}
        value={offset}
        aria-label={ru ? 'Время воспроизведения' : 'Replay event time'}
        aria-valuetext={(multiDay ? day + ' ' : '') + clock + ' UTC'}
        onChange={(e) => go(atOffset(e.currentTarget.valueAsNumber))}
      />
      <form
        className="rp-clock"
        onSubmit={(e) => {
          e.preventDefault()
          const target = parseClock(draft, date)
          if (target) go(target)
        }}
      >
        {multiDay && (
          <input
            type="date"
            required
            min={firstDay}
            max={lastDay}
            value={date}
            lang={ru ? 'ru' : 'en'}
            aria-label={ru ? 'Дата в UTC' : 'Seek to UTC date'}
            onFocus={() => setPlaying(false)}
            onChange={(e) => setDate(e.currentTarget.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') resetDraft()
            }}
          />
        )}
        <input
          type="text"
          aria-label={ru ? 'Перейти ко времени UTC' : 'Seek to UTC time'}
          autoComplete="off"
          maxLength={18}
          title={
            ru
              ? 'Введите время в формате ЧЧ:ММ:СС с необязательной долей секунды и нажмите Enter. События на границе включены.'
              : 'Event time, inclusive. Type HH:MM:SS with optional fractional seconds and press Enter.'
          }
          size={Math.max(8, draft.length)}
          required
          pattern={clockPattern}
          value={draft}
          onFocus={(e) => {
            setPlaying(false)
            e.currentTarget.select()
          }}
          onChange={(e) => setDraft(e.currentTarget.value)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') resetDraft()
          }}
        />
        {draft === clock && date === day ? (
          <span>UTC</span>
        ) : (
          <button
            type="submit"
            className="ghost"
            aria-label={ru ? 'Применить время UTC' : 'Apply UTC time'}
            title={ru ? 'Применить время UTC' : 'Apply UTC time'}
          >
            <CornerDownLeft size={14} aria-hidden />
          </button>
        )}
      </form>
      <button
        type="button"
        className="ghost rp-end"
        disabled={!until}
        onClick={() => go('')}
        title={ru ? 'Вернуться к полному делу' : 'Return to complete case'}
        aria-label={ru ? 'Вернуться в конец' : 'Return to end'}
      >
        <SkipForward size={15} aria-hidden /> {ru ? 'В конец' : 'End'}
      </button>
    </div>
  )
}

export function Graph({ view, selected, select }: ReplayProps) {
  const ru = useRussian()
  const snapshot = useMemo(() => visibleSnapshot(view), [view])
  const rows = useMemo(() => snapshotRows(snapshot), [snapshot])
  const events = new Map(snapshot.events.map((e) => [e.id, e]))
  const matches = new Set(snapshot.alerts.map((a) => a.event_id))
  if (!rows.length)
    return (
      <p className="rp-empty">
        {ru
          ? 'На этот момент нет записей о запуске процессов, файлах или DNS-запросах.'
          : 'No process or artifact records at this time.'}
      </p>
    )
  return (
    <section className="rp-graph" aria-label={ru ? 'Связи процессов' : 'Process relationships'}>
      <p>
        {ru
          ? 'Связи построены по идентификаторам экземпляров процессов для одного узла, источника и пользователя. Выберите строку, чтобы изучить событие.'
          : 'Links use process instance IDs on the same host, source and user. Select a row to inspect its evidence.'}
      </p>
      <ul>
        {rows.map(({ node, depth, parent, reason }) => {
          const e = events.get(node.event_id)!
          const process = node.kind === 'process_start'
          const Icon = process ? Workflow : node.kind === 'file_create' ? FilePlus2 : Globe2
          const kind = process
            ? ru
              ? 'Процесс'
              : 'Process'
            : node.kind === 'file_create'
              ? ru
                ? 'Файл создан'
                : 'File created'
              : ru
                ? 'DNS-запрос'
                : 'DNS query'
          const context = parent
            ? (process ? (ru ? 'Родитель ' : 'Parent ') : ru ? 'Связано с ' : 'Linked to ') +
              parent.event_id
            : !process
              ? ru
                ? 'Связанный процесс не найден'
                : 'No linked process'
              : e.parent
                ? ru
                  ? 'Родитель недоступен'
                  : 'Parent unavailable'
                : ''
          return (
            <li key={node.id} style={{ paddingInlineStart: `min(${Math.min(depth, 6) * 22}px, 24%)` }}>
              <button
                type="button"
                data-testid={'graph-' + e.id}
                aria-pressed={e.id === selected}
                onClick={() => select(e.id)}
                title={[node.label, ru ? context : reason].filter(Boolean).join(' · ')}
              >
                {parent && <span className="rp-branch" aria-hidden />}
                <Icon size={16} aria-hidden />
                <span className="rp-label">
                  <strong>{node.label}</strong>
                  <small>{[kind, e.proc, context].filter(Boolean).join(' · ')}</small>
                </span>
                {matches.has(e.id) && (
                  <BellRing className="rp-hit" size={14} aria-label={ru ? 'Совпадение' : 'Match'} />
                )}
                <time dateTime={e.ts} title={e.ts}>
                  {e.ts.slice(11, 19)}
                </time>
                <code title={e.id}>{e.id}</code>
              </button>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
