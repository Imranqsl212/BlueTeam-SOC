import { useEffect, useId, useRef, useState } from 'react'
import { Command, CornerDownLeft } from 'lucide-react'
import { paletteSelection } from './palette-selection'

export function Palette({
  items,
  run,
  ru,
}: {
  items: [string, string][]
  run: (key: string) => void
  ru: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const resultId = useId()
  const [q, filter] = useState(''),
    [selected, select] = useState<string | null>(null)
  const results = items.filter(([k, n]) => (n + ' ' + k).toLowerCase().includes(q.trim().toLowerCase()))
  const active = paletteSelection(results, selected)
  function toggle() {
    const d = dialog.current
    if (!d) return
    if (d.open) d.close()
    else {
      filter('')
      select(null)
      d.showModal()
      search.current?.focus()
    }
  }
  useEffect(() => {
    const keys = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || e.altKey || e.shiftKey) return
      if ((e.ctrlKey || e.metaKey) && (e.key.toLowerCase() === 'k' || e.code === 'KeyK')) {
        e.preventDefault()
        if (!e.repeat) toggle()
      }
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  }, [])
  function choose(k: string) {
    dialog.current?.close()
    run(k)
  }
  return (
    <>
      <button
        className="ghost"
        onClick={toggle}
        aria-label={ru ? 'Команды' : 'Command palette'}
        aria-keyshortcuts="Control+K Meta+K"
        title="⌘ K / Ctrl K"
      >
        <Command size={16} />
      </button>
      <dialog
        className="ai-palette"
        aria-label={ru ? 'Команды' : 'Command palette'}
        ref={dialog}
        onClick={(e) => {
          if (e.target === dialog.current) dialog.current.close()
        }}
      >
        <div
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing || !results.length) return
            if (e.key === 'Enter' && e.target === search.current) {
              e.preventDefault()
              if (active) choose(active.key)
            }
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault()
              const next = paletteSelection(results, selected, e.key)
              if (!next) return
              select(next.key)
              search.current?.focus()
              const button = dialog.current?.querySelectorAll('button')[next.index]
              button?.scrollIntoView({ block: 'nearest' })
            }
          }}
        >
          <input
            ref={search}
            value={q}
            onChange={(e) => {
              filter(e.target.value)
              select(null)
            }}
            placeholder={ru ? 'Найти раздел или команду' : 'Find a section or action'}
            aria-label={ru ? 'Поиск команды' : 'Find command'}
            aria-keyshortcuts="ArrowUp ArrowDown Enter Escape"
            aria-describedby={active ? `${resultId}-${active.index}` : undefined}
          />
          {results.map(([k, n], i) => (
            <button
              key={k}
              id={`${resultId}-${i}`}
              data-selected={active?.key === k}
              onFocus={() => select(k)}
              onClick={() => choose(k)}
            >
              {n}
              {active?.key === k && <CornerDownLeft size={15} />}
            </button>
          ))}
          {!results.length && <p role="status">{ru ? 'Совпадений нет' : 'No matching commands'}</p>}
        </div>
      </dialog>
    </>
  )
}
