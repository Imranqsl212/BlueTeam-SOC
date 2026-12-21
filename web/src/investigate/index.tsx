import { useMemo, useState, type CSSProperties, type PointerEvent, type RefObject, useRef } from 'react'
import { AlarmClock, ArrowRight, GitCompareArrows, Monitor, SearchCheck, UserRound } from 'lucide-react'
import type { InvestigationProps } from '../api'
import { Queue, Timeline } from './Events'
import { useRussian } from '../language'
import { humanizeStatus } from '../operations/model'
import { findingText, label, visibleView } from './presentation'
import { Evidence } from './Evidence'
import { CaseNotes } from './CaseNotes'
import { permissions } from './permissions'
import './investigate.css'

const limits = { left: [17, 25], right: [24, 32] }
function Resize({
  side,
  width,
  resize,
  container,
}: {
  side: 'left' | 'right'
  width: number
  resize: (n: number) => void
  container: RefObject<HTMLDivElement | null>
}) {
  const ru = useRussian()
  const [min, max] = limits[side]
  const sign = side === 'left' ? 1 : -1
  const constrain = (n: number) => resize(Math.min(max, Math.max(min, n)))
  function drag(e: PointerEvent<HTMLDivElement>) {
    const box = container.current?.getBoundingClientRect()
    if (!box || !e.currentTarget.hasPointerCapture(e.pointerId)) return
    const px = side === 'left' ? e.clientX - box.left : box.right - e.clientX
    constrain((px / box.width) * 100)
  }
  return (
    <div
      className={'inv-resize ' + side}
      role="separator"
      aria-orientation="vertical"
      aria-label={
        side === 'left'
          ? ru
            ? 'Изменить ширину очереди'
            : 'Resize incident queue'
          : ru
            ? 'Изменить ширину панели доказательств'
            : 'Resize evidence drawer'
      }
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={Math.round(width)}
      tabIndex={0}
      onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
      onPointerMove={drag}
      onKeyDown={(e) => {
        if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
          e.preventDefault()
          constrain(width + (e.key === 'ArrowLeft' ? -1 : 1) * sign)
        }
      }}
    />
  )
}

const tabs = ['Timeline', 'Process tree', 'Findings', 'Notes'] as const
const ruTabs = {
  Timeline: 'Хронология',
  'Process tree': 'Дерево процессов',
  Findings: 'Выводы',
  Notes: 'Заметки',
}
function Workspace(p: InvestigationProps) {
  const ru = useRussian()
  const { view, current, state, compare, graph, replay, select, selected, rewound } = p
  const { canEdit } = permissions(state.role)
  const claim = useMemo(() => findingText(view, ru), [view, ru])
  const [tab, setTab] = useState<(typeof tabs)[number]>('Timeline')
  const [left, setLeft] = useState(20)
  const [right, setRight] = useState(27)
  const root = useRef<HTMLDivElement>(null)
  const firstMatch = view.events.find((e) => e.id === view.alerts[0]?.event_id)
  const event = view.events.find((e) => e.id === selected)
  const title = firstMatch
    ? label(firstMatch, ru)
    : rewound
      ? ru
        ? 'Воспроизведение'
        : 'Case replay'
      : state.title || (ru ? 'Расследование события' : 'Event investigation')
  return (
    <div
      className="inv-shell"
      ref={root}
      style={{ '--inv-left': left + '%', '--inv-right': right + '%' } as CSSProperties}
    >
      <Queue {...p} />
      <Resize side="left" width={left} resize={setLeft} container={root} />
      <section className="inv-center" aria-label={ru ? 'Расследование' : 'Investigation'}>
        <div className="inv-heading">
          <div className="inv-summary">
            <div className="inv-id">
              <code title={current.id}>{current.id.slice(0, 12)}</code>
              {!rewound && <span>{humanizeStatus(current.disposition, ru)}</span>}
            </div>
            <h1 title={title}>{title}</h1>
            <div className="inv-meta">
              <span>
                <Monitor size={14} aria-hidden />
                {current.host}
              </span>
              <span>
                <UserRound size={14} aria-hidden />
                {current.user || (ru ? 'Пользователь неизвестен' : 'Unknown user')}
              </span>
              <span>
                <AlarmClock size={14} aria-hidden />
                {current.start.slice(0, 10)}
              </span>
            </div>
          </div>
          <button
            type="button"
            className="primary"
            onClick={compare}
            disabled={rewound || !canEdit}
            title={
              !canEdit
                ? ru
                  ? 'Сравнивать правила могут аналитики и администраторы'
                  : 'Comparing rules requires analyst or admin access'
                : rewound
                  ? ru
                    ? 'Для сравнения правил вернитесь к полному делу'
                    : 'Return to the complete case to compare rules'
                  : ru
                    ? 'Сравнить результаты и сохранить регрессионный тест'
                    : 'Compare detections and save a regression test'
            }
          >
            <GitCompareArrows size={16} aria-hidden /> {ru ? 'Сравнить правила' : 'Compare rules'}
          </button>
        </div>
        <div className="inv-tabs" role="group" aria-label={ru ? 'Разделы инцидента' : 'Case sections'}>
          {tabs.map((name) => (
            <button type="button" key={name} aria-pressed={tab === name} onClick={() => setTab(name)}>
              {ru ? ruTabs[name] : name}
            </button>
          ))}
        </div>
        <div className="inv-replay">{replay}</div>
        <div className="inv-content">
          {tab === 'Timeline' && <Timeline {...p} />}
          {tab === 'Process tree' && graph}
          {tab === 'Findings' && (
            <section
              aria-label={ru ? 'Выводы по событиям' : 'Evidence findings'}
              className="inv-findings"
            >
              <h3>
                <SearchCheck size={16} aria-hidden />{' '}
                {ru ? 'По видимым событиям' : 'Derived from visible events'}
              </h3>
              {!view.findings.length && (
                <p className="inv-empty">
                  {ru
                    ? 'За этот период связи не найдены.'
                    : 'No relationships to report in this interval.'}
                </p>
              )}
              {view.findings.map((f, i) => (
                <article key={i}>
                  <p>{claim(f)}</p>
                  <div>
                    {f.event_ids.map((id) => (
                      <button
                        type="button"
                        key={id}
                        onClick={() => select(id)}
                        aria-pressed={selected === id}
                      >
                        <code>{id}</code>
                        <ArrowRight size={13} aria-hidden />
                      </button>
                    ))}
                  </div>
                </article>
              ))}
            </section>
          )}
          <div hidden={tab !== 'Notes'}>
            <CaseNotes
              rewound={rewound}
              current={current}
              refresh={p.refresh}
              update={p.update}
              readOnly={!canEdit}
              team={state.profile === 'team' && tab === 'Notes'}
            />
          </div>
        </div>
      </section>
      <Resize side="right" width={right} resize={setRight} container={root} />
      <Evidence event={event} {...p} />
    </div>
  )
}

export function Investigation(p: InvestigationProps) {
  const ru = useRussian()
  const { workspace, actor, role } = p.state
  const view = useMemo(() => visibleView(p.view, workspace), [p.view, workspace])
  if (
    p.current.workspace !== workspace ||
    p.state.cases.some((c) => c.workspace !== workspace) ||
    view.events.length !== p.view.events.length
  )
    return (
      <p role="alert" className="inv-empty">
        {ru
          ? 'Не удалось подтвердить данные инцидента. Откройте его заново.'
          : 'Could not confirm the incident data. Reopen the incident.'}
      </p>
    )
  return <Workspace key={JSON.stringify([workspace, actor, role, p.current.id])} {...p} view={view} />
}
