import type { Incident } from './types'
import type { APIProjection } from './api-observations'
import { validCase } from './case-page.ts'
import { serviceEventID } from '../serviceLink.ts'

export const questions = ['lineage', 'contrast', 'gap', 'next'] as const
const categories = [
  'records',
  'paired_denials',
  'successful_sign_ins',
  'successful_orders',
  'server_errors',
  'deployments',
  'unlinked',
  'trigger',
] as const
const limits = [
  'cause',
  'intent',
  'impact',
  'partial',
  'changed',
  'example',
  'deployment_cause',
] as const
export type Question = (typeof questions)[number]
export type Category = (typeof categories)[number]
export type Limitation = (typeof limits)[number]
export type Fact = { kind: Category; count: number; event_ids: string[] }
type Focus = 'evidence' | 'alternative' | 'limits'
type Usage = {
  model: string
  input_tokens: number
  output_tokens: number
  elapsed_ms: number
  cost: null
}
export type Selection = { focus: Focus; usage: Usage; question: Question }
export type Analysis = {
  workspace: string
  service: string
  case_id: string
  version: number
  snapshot: string
  provider: 'built-in' | 'ollama-local'
  model?: string
  rule: string
  status: string
  training: boolean
  facts: Fact[]
  api?: APIProjection
  unknowns: Limitation[]
  next: string
  focus?: Focus
  question?: Question
  usage?: Usage
}

export function isAlternative(key: Category) {
  return key === 'successful_sign_ins' || key === 'successful_orders' || key === 'deployments'
}

// A checked summary references only evidence already granted by the case.
// Unknown vocabulary leaves the normal investigation controls available.
export function validAnalysis(
  data: Analysis | undefined,
  workspace: string,
  issue: Incident,
): data is Analysis {
  if (
    !data ||
    !validCase(issue, workspace, issue.service) ||
    data.workspace !== workspace ||
    data.service !== issue.service ||
    data.case_id !== issue.id ||
    data.version !== issue.case.version ||
    !Number.isSafeInteger(data.version) ||
    data.version < 1 ||
    data.status !== issue.status ||
    data.rule !== issue.rule ||
    data.training !== !!issue.example ||
    (data.next !== issue.rule && data.next !== 'review_history') ||
    typeof data.snapshot !== 'string' ||
    !/^[0-9a-f]{64}$/.test(data.snapshot) ||
    data.provider !== 'built-in' ||
    data.focus !== undefined ||
    data.question !== undefined ||
    data.usage !== undefined ||
    (data.model !== undefined && typeof data.model !== 'string') ||
    !Array.isArray(data.facts) ||
    !Array.isArray(data.unknowns) ||
    !data.unknowns.every((key) => limits.includes(key))
  )
    return false
  const known = new Set(issue.case.event_ids || [])
  if (!known.size || known.size !== issue.case.event_ids?.length || !issue.case.alerts?.length)
    return false
  const seen = new Set<Category>()
  for (const fact of data.facts) {
    if (
      !fact ||
      !categories.includes(fact.kind) ||
      seen.has(fact.kind) ||
      !Number.isSafeInteger(fact.count) ||
      fact.count < 1
    )
      return false
    seen.add(fact.kind)
    const ids = fact.event_ids
    if (
      !Array.isArray(ids) ||
      !ids.length ||
      ids.length > 256 ||
      new Set(ids).size !== ids.length ||
      !ids.every((id) => typeof id === 'string' && serviceEventID.test(id) && known.has(id))
    )
      return false
    if (fact.count > ids.length) return false
    if (fact.kind === 'records' && (fact.count !== known.size || ids.length !== known.size)) return false
    if (
      fact.kind === 'trigger' &&
      (fact.count !== 1 || ids.length !== 1 || ids[0] !== issue.case.alerts[0].event_id)
    )
      return false
    if (fact.kind === 'paired_denials' && fact.count * 2 !== ids.length) return false
  }
  return seen.has('records') && seen.has('trigger')
}

function sameFacts(a: Fact[], b: Fact[]) {
  return (
    Array.isArray(b) &&
    a.length === b.length &&
    a.every((fact, index) => {
      const other = b[index]
      return (
        other?.kind === fact.kind &&
        other.count === fact.count &&
        Array.isArray(other.event_ids) &&
        other.event_ids.length === fact.event_ids.length &&
        fact.event_ids.every((id, i) => other.event_ids[i] === id)
      )
    })
  )
}

export function selectionRequest(data: Analysis, question: Question, permitted: boolean) {
  if (!permitted || !data.model?.trim() || data.provider !== 'built-in' || !questions.includes(question))
    return
  return { snapshot: data.snapshot, version: data.version, question }
}

function expectedFocus(data: Analysis, question: Question): Focus {
  if (question === 'gap' || question === 'next') return 'limits'
  if (question === 'contrast' && data.facts.some((f) => isAlternative(f.kind))) return 'alternative'
  return 'evidence'
}

// A different case or snapshot makes the entire review stale. A rejected
// focus on the same snapshot leaves the checked built-in facts available.
export function sameReview(data: Analysis, answer?: Analysis) {
  return (
    !!answer &&
    answer.workspace === data.workspace &&
    answer.service === data.service &&
    answer.case_id === data.case_id &&
    answer.version === data.version &&
    answer.snapshot === data.snapshot &&
    answer.training === data.training &&
    answer.rule === data.rule &&
    answer.status === data.status
  )
}

// Only an index into existing content is useful here. Never render model
// output as prose and never allow the result to create a new evidence link.
export function checkedSelection(
  data: Analysis,
  question: Question,
  answer: Analysis,
): Selection | undefined {
  const usage = answer?.usage
  if (
    !data.model ||
    !usage ||
    usage.model !== data.model ||
    usage.cost !== null ||
    ![usage.input_tokens, usage.output_tokens, usage.elapsed_ms].every(
      (v) => Number.isSafeInteger(v) && v >= 0,
    ) ||
    answer.provider !== 'ollama-local' ||
    (answer.model !== undefined && answer.model !== data.model) ||
    !sameReview(data, answer) ||
    answer.question !== question ||
    answer.next !== data.next ||
    !Array.isArray(answer.unknowns) ||
    answer.unknowns.length !== data.unknowns.length ||
    data.unknowns.some((key, i) => answer.unknowns[i] !== key) ||
    !sameFacts(data.facts, answer.facts)
  )
    return
  const focus = expectedFocus(data, question)
  if (answer.focus !== focus) return
  return { focus, usage, question }
}
