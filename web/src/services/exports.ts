import type { Format } from './types'
import { edgeActions, preparedDecision } from './edge.ts'

export type ExportFormat = 'docker' | 'cloudtrail' | 'cloudflare'
export function exportFormat(format: Format): format is ExportFormat {
  return format === 'docker' || format === 'cloudtrail' || format === 'cloudflare'
}

type Row = Record<string, unknown>
const container = /^[a-f0-9]{64}$/
const actions = ['create', 'start', 'restart', 'stop', 'die', 'destroy']
const identities = [
  'Root',
  'IAMUser',
  'AssumedRole',
  'Role',
  'FederatedUser',
  'Directory',
  'AWSAccount',
  'AWSService',
  'Unknown',
  'IdentityCenterUser',
  'SAMLUser',
  'WebIdentityUser',
]
export const region = /^[a-z]{2}(?:-[a-z0-9]{1,16}){1,3}-[0-9]{1,2}$/
export const cloudAction = /^[A-Z][A-Za-z0-9]{0,127}$/
export const exportActions = [...new Set(['log', ...actions, ...edgeActions])]

function object(value: unknown): value is Row {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function only(value: Row, allowed: string[]) {
  return Object.keys(value).every((key) => allowed.includes(key))
}

const matches = (value: unknown, pattern: RegExp) => typeof value === 'string' && pattern.test(value)
const inList = (value: unknown, values: string[]) => typeof value === 'string' && values.includes(value)

// Reject repeated member names at any supported depth, including escaped aliases.
// Count JSON members before and after parsing. All accepted exports have at most
// three object levels. Escaped log text is just one string in the outer record.
function memberCount(text: string) {
  let members = 0
  for (const token of text.matchAll(/"(?:[^"\\]|\\.)*"\s*(:)?/g)) {
    if (token[1]) members++
  }
  return members
}

export function dockerNanos(line: string) {
  const raw = line.match(/(?:^|[,{])\s*"timeNano"\s*:\s*([1-9]\d{0,18})\s*(?=[,}])/)
  if (!raw) return
  const ns = BigInt(raw[1])
  return ns <= 9223372036854775807n ? ns : undefined
}

function docker(row: Row, line: string, validTime: (value: unknown) => boolean) {
  const fields = Object.keys(row).length
  if ('log' in row || 'stream' in row) {
    // The manual uploader accepts only a reviewed level marker. Arbitrary
    // container messages must never be uploaded for server-side cleaning.
    return (
      only(row, ['time', 'stream', 'log', 'container_id']) &&
      memberCount(line) === fields &&
      validTime(row.time) &&
      inList(row.stream, ['stdout', 'stderr']) &&
      (!('container_id' in row) || matches(row.container_id, container)) &&
      matches(row.log, /^\s*\{\s*"level"\s*:\s*"(?:debug|info|warn|error|fatal)"\s*\}\s*$/)
    )
  }
  if (
    !only(row, ['Type', 'Action', 'Actor', 'time', 'timeNano']) ||
    row.Type !== 'container' ||
    !inList(row.Action, actions) ||
    !object(row.Actor) ||
    !only(row.Actor, ['ID', 'Attributes']) ||
    !matches(row.Actor.ID, container)
  )
    return false
  let count = fields + Object.keys(row.Actor).length
  if ('Attributes' in row.Actor) {
    const extra = row.Actor.Attributes
    if (
      row.Action !== 'die' ||
      !object(extra) ||
      !only(extra, ['exitCode']) ||
      !matches(extra.exitCode, /^\d{1,3}$/) ||
      Number(extra.exitCode) > 255
    )
      return false
    count++
  }
  if (count !== memberCount(line)) return false
  // The nanosecond field exceeds Number.MAX_SAFE_INTEGER. Validate its original
  // decimal token and send the unchanged line, including all sub-ms digits.
  const ns = dockerNanos(line)
  if (ns === undefined) return false
  if (!('time' in row)) return true
  const seconds = line.match(/(?:^|[,{])\s*"time"\s*:\s*(0|[1-9]\d{0,9})\s*(?=[,}])/)
  return !!seconds && BigInt(seconds[1]) === ns / 1000000000n
}

function cloud(row: Row, line: string, validTime: (value: unknown) => boolean) {
  if (
    !only(row, [
      'eventVersion',
      'eventID',
      'eventTime',
      'eventCategory',
      'managementEvent',
      'eventName',
      'eventSource',
      'awsRegion',
      'userIdentity',
      'readOnly',
      'resources',
      'errorCode',
    ]) ||
    !matches(row.eventVersion, /^1\.(?:0[7-9]|[1-9]\d)$/) ||
    !matches(row.eventID, /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/i) ||
    row.eventID === '00000000-0000-0000-0000-000000000000' ||
    !validTime(row.eventTime) ||
    row.eventCategory !== 'Management' ||
    ('managementEvent' in row && row.managementEvent !== true) ||
    !matches(row.eventName, cloudAction) ||
    !matches(row.eventSource, /^[a-z0-9][a-z0-9-]{0,62}\.amazonaws\.com(?:\.cn)?$/) ||
    !matches(row.awsRegion, region) ||
    ('readOnly' in row && typeof row.readOnly !== 'boolean') ||
    ('errorCode' in row && !matches(row.errorCode, /^[A-Za-z][A-Za-z0-9_.-]{0,95}$/))
  )
    return false
  const identity = row.userIdentity
  if (
    !object(identity) ||
    !only(identity, ['type', 'principalId']) ||
    !inList(identity.type, identities)
  )
    return false
  if (
    'principalId' in identity &&
    !(identity.type === 'IAMUser' && matches(identity.principalId, /^AIDA[A-Z0-9]{12,64}$/)) &&
    !(
      inList(identity.type, ['Role', 'AssumedRole']) &&
      matches(identity.principalId, /^AROA[A-Z0-9]{12,64}$/)
    )
  )
    return false
  let count = Object.keys(row).length + Object.keys(identity).length
  if ('resources' in row) {
    const resources = row.resources
    if (
      !Array.isArray(resources) ||
      resources.length !== 1 ||
      !object(resources[0]) ||
      !only(resources[0], ['ARN']) ||
      !matches(
        resources[0].ARN,
        /^arn:aws(?:-cn|-us-gov)?:[a-z0-9-]+:[a-z0-9-]*:(?:[0-9]{12})?:[A-Za-z0-9:._/-]{1,512}$/,
      )
    )
      return false
    count++
  }
  return memberCount(line) === count
}

export function compatibleExport(
  format: ExportFormat,
  row: Row,
  line: string,
  validTime: (value: unknown) => boolean,
) {
  if (format === 'cloudflare') return memberCount(line) === 6 && preparedDecision(row, line)
  return format === 'docker' ? docker(row, line, validTime) : cloud(row, line, validTime)
}

export function exampleExport(format: ExportFormat, ts: string) {
  if (format === 'cloudflare')
    return JSON.stringify({
      action: 'block',
      edge_source: 'waf',
      id: 'c'.repeat(64),
      kind: 'edge_decision',
      match_index: 0,
      ts,
    })
  if (format === 'docker') {
    const ns = BigInt(Date.parse(ts)) * 1000000n
    return (
      '{"Type":"container","Action":"start","Actor":{"ID":"' +
      '00112233445566778899aabbccddeeff'.repeat(2) +
      '"},"timeNano":' +
      String(ns) +
      '}'
    )
  }
  return JSON.stringify({
    eventVersion: '1.10',
    eventID: '07f46df8-e647-47fe-b001-000000000001',
    eventTime: ts,
    eventCategory: 'Management',
    eventSource: 'iam.amazonaws.com',
    eventName: 'UpdateRole',
    awsRegion: 'us-east-1',
    userIdentity: { type: 'AssumedRole' },
    readOnly: false,
  })
}
