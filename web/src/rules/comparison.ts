import type { Preview, Test } from '../api'

export type Comparison =
  | { status: 'loading' | 'edited' }
  | { status: 'invalid'; error: string }
  | { status: 'ready'; result: Preview; unchanged: boolean }

export async function compare(run: () => Promise<Preview>): Promise<Comparison> {
  try {
    const result = await run()
    if (result.base.snapshot !== result.candidate.snapshot) {
      return { status: 'invalid', error: 'The snapshots differ. Run the preview again.' }
    }
    const unchanged = !result.removed.length && !result.added.length
    return { status: 'ready', result, unchanged }
  } catch (error) {
    return { status: 'invalid', error: error instanceof Error ? error.message : 'Preview unavailable.' }
  }
}

export function unmatched(result: Preview) {
  return Object.keys(result.candidate.traces).filter(
    (id) => result.candidate.traces[id].match === false && result.base.traces[id]?.match === false,
  )
}

export function unlabeledMatches(matches: string[], test: Pick<Test, 'positive' | 'negative'>) {
  const labeled = new Set([...test.positive, ...test.negative])
  return matches.filter((id) => !labeled.has(id))
}

// A toggle removes a suggested label or adds a reviewed negative from this preview.
export function expectations(result: Preview, toggled: Set<string>) {
  const include = (id: string) => !toggled.has(id)
  return {
    positive: [...result.retained, ...result.added].filter(include),
    negative: [...result.removed.filter(include), ...unmatched(result).filter((id) => toggled.has(id))],
    snapshot: result.candidate.snapshot,
  }
}
