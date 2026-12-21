// Commands can appear or disappear while the dialog is open. Never run a
// different command just because it moved into the old selection's slot.
export function paletteSelection(
  items: [string, string][],
  selected: string | null,
  move?: 'ArrowUp' | 'ArrowDown',
) {
  if (!items.length) return
  let index = selected === null ? 0 : items.findIndex(([key]) => key === selected)
  if (move) {
    const down = move === 'ArrowDown'
    if (index < 0) index = down ? 0 : items.length - 1
    else index = (index + (down ? 1 : -1) + items.length) % items.length
  }
  if (index >= 0) return { index, key: items[index][0] }
}
