import test from 'node:test'
import assert from 'node:assert/strict'
import { paletteSelection } from './palette-selection.ts'

const commands = [
  ['Overview', 'Overview'],
  ['Search', 'Поиск угроз'],
  ['Rules', 'Detection Studio'],
]

test('palette arrows move from the focused command and wrap at either end', () => {
  assert.deepEqual(paletteSelection(commands, null), { key: 'Overview', index: 0 })
  assert.equal(paletteSelection(commands, 'Search', 'ArrowDown').key, 'Rules')
  assert.equal(paletteSelection(commands, 'Search', 'ArrowUp').key, 'Overview')
  assert.equal(paletteSelection(commands, 'Rules', 'ArrowDown').key, 'Overview')
  assert.equal(paletteSelection(commands, null, 'ArrowUp').key, 'Rules')
  assert.equal(paletteSelection([commands[1]], null, 'ArrowDown').key, 'Search')
})

test('Enter follows the command identity, never a stale slot after a permission change', () => {
  const selected = paletteSelection(commands, 'Search', 'ArrowDown').key
  const moved = [commands[2], commands[0], commands[1]]
  assert.deepEqual(paletteSelection(moved, selected), { key: 'Rules', index: 0 })
  for (const reduced of [commands.slice(0, 2), [...commands.slice(0, 2), ['Theme', 'Сменить тему']]]) {
    assert.equal(paletteSelection(reduced, selected), undefined)
    assert.equal(paletteSelection(reduced, selected, 'ArrowDown').key, 'Overview')
    assert.equal(paletteSelection(reduced, selected, 'ArrowUp').key, reduced.at(-1)[0])
  }
  for (const move of [undefined, 'ArrowDown', 'ArrowUp']) {
    assert.equal(paletteSelection([], selected, move), undefined)
  }
})
