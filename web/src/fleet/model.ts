export const FLEET_STAGE_IDS = [
  'receiver',
  'enrollment',
  'heartbeat',
  'first_event',
  'rule',
  'ui_delivery',
] as const

export type FleetStageID = (typeof FLEET_STAGE_IDS)[number]
export type FleetLocale = 'en' | 'ru'
export type FleetOS = 'macos' | 'linux' | 'windows'
export type FleetArch = 'arm64' | 'x86_64'
export type ReceiverMode = 'same_machine' | 'private_team' | 'always_on_tls'
export type TargetState = 'verified_local' | 'implemented_unverified' | 'fixture_only' | 'unavailable'
export type ArtifactState = 'not_prepared' | 'preparing' | 'ready' | 'stale' | 'failed'
export type SignatureState = 'unavailable' | 'unsigned' | 'verified' | 'invalid'
export type GrantState = 'unavailable' | 'pending' | 'available' | 'revoked'
export type EnrollmentState = 'not_enrolled' | 'pending' | 'enrolled' | 'failed' | 'revoked'
export type ReceiverState = 'unavailable' | 'configured' | 'reachable' | 'error'
export type TLSState = 'unavailable' | 'required' | 'verified' | 'error'
export type VerificationState = 'not_run' | 'running' | 'verified' | 'failed' | 'unavailable'
export type FleetStageState = 'complete' | 'waiting' | 'blocked' | 'unavailable'

export type WorkspaceOption = {
  id: string
  label: string
}

export type FleetTarget = {
  os: FleetOS
  arch: FleetArch
  state: TargetState
  detail?: string | null
}

export type CollectionProfile = {
  id: string
  label: string
  summary: string
}

export type FleetDraft = {
  workspaceID: string
  label: string
  os: FleetOS
  arch: FleetArch
  profileID: string
  receiverMode: ReceiverMode
}

export type LocalStoragePlan = {
  statePath?: string | null
  spoolCapBytes?: number | null
  retention?: string | null
}

export type LocalArtifact = {
  state: ArtifactState
  path?: string | null
  sha256?: string | null
  signature: SignatureState
  signatureDetail?: string | null
  error?: string | null
}

export type Enrollment = {
  grant: GrantState
  state: EnrollmentState
  endpointID?: string | null
  detail?: string | null
}

export type Receiver = {
  url?: string | null
  state: ReceiverState
  tls: TLSState
  detail?: string | null
}

export type ConnectionVerification = {
  state: VerificationState
  observedAt?: string | null
  detail?: string | null
}

export type FleetStage = {
  id: FleetStageID
  state: FleetStageState
  detail?: string | null
  evidence?: string | null
  observedAt?: string | null
}

export type ReachabilityCode =
  | 'receiver_missing'
  | 'receiver_invalid'
  | 'same_machine_loopback'
  | 'same_machine_requires_loopback'
  | 'loopback_not_remote'
  | 'tls_required'
  | 'reachable_shape'

export type ReachabilityAssessment = {
  tone: 'ready' | 'warning' | 'blocked' | 'unavailable'
  code: ReachabilityCode
  host?: string
}

export type DraftIssue =
  | 'workspace_missing'
  | 'label_missing'
  | 'label_invalid'
  | 'profile_missing'
  | 'target_missing'
  | 'target_unavailable'
  | 'target_fixture_only'
  | 'receiver_missing'
  | 'receiver_invalid'
  | 'receiver_blocked'

export type ArtifactIssue =
  | 'artifact_not_ready'
  | 'artifact_path_missing'
  | 'artifact_digest_invalid'
  | 'artifact_signature_unverified'

export type FleetStageView = FleetStage & {
  correction: FleetStageID | 'stage_evidence' | 'first_event_evidence'
}

export const DEFAULT_TARGETS: readonly FleetTarget[] = [
  { os: 'macos', arch: 'arm64', state: 'verified_local' },
  { os: 'macos', arch: 'x86_64', state: 'implemented_unverified' },
  { os: 'linux', arch: 'arm64', state: 'implemented_unverified' },
  { os: 'linux', arch: 'x86_64', state: 'implemented_unverified' },
  { os: 'windows', arch: 'arm64', state: 'implemented_unverified' },
  { os: 'windows', arch: 'x86_64', state: 'implemented_unverified' },
]

export function isValidServerLabel(value: string): boolean {
  return value.length > 0 && value.length <= 63 && /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(value)
}

export function isLoopbackHost(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, '')
  if (host === 'localhost' || host === '::1') return true
  const octets = host.split('.')
  return (
    octets.length === 4 &&
    octets[0] === '127' &&
    octets.every((octet) => /^[0-9]{1,3}$/.test(octet) && Number(octet) <= 255)
  )
}

export function assessReachability(
  mode: ReceiverMode,
  receiverURL: string | null | undefined,
): ReachabilityAssessment {
  const value = receiverURL?.trim()
  if (!value) return { tone: 'unavailable', code: 'receiver_missing' }
  let url: URL
  try {
    url = new URL(value)
  } catch {
    return { tone: 'blocked', code: 'receiver_invalid' }
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    return { tone: 'blocked', code: 'receiver_invalid' }
  }
  const loopback = isLoopbackHost(url.hostname)
  if (mode === 'same_machine') {
    return loopback
      ? { tone: 'warning', code: 'same_machine_loopback', host: url.hostname }
      : { tone: 'blocked', code: 'same_machine_requires_loopback', host: url.hostname }
  }
  if (loopback) return { tone: 'blocked', code: 'loopback_not_remote', host: url.hostname }
  if (url.protocol !== 'https:') return { tone: 'blocked', code: 'tls_required', host: url.hostname }
  return { tone: 'ready', code: 'reachable_shape', host: url.hostname }
}

export function findTarget(draft: FleetDraft, targets: readonly FleetTarget[]): FleetTarget | undefined {
  return targets.find((target) => target.os === draft.os && target.arch === draft.arch)
}

export function draftIssues(
  draft: FleetDraft,
  workspaces: readonly WorkspaceOption[],
  profiles: readonly CollectionProfile[],
  targets: readonly FleetTarget[],
  receiverURL: string | null | undefined,
): DraftIssue[] {
  const issues: DraftIssue[] = []
  if (!draft.workspaceID || !workspaces.some((workspace) => workspace.id === draft.workspaceID)) {
    issues.push('workspace_missing')
  }
  if (!draft.label) issues.push('label_missing')
  else if (!isValidServerLabel(draft.label)) issues.push('label_invalid')
  if (!draft.profileID || !profiles.some((profile) => profile.id === draft.profileID)) {
    issues.push('profile_missing')
  }
  const target = findTarget(draft, targets)
  if (!target) issues.push('target_missing')
  else if (target.state === 'unavailable') issues.push('target_unavailable')
  else if (target.state === 'fixture_only') issues.push('target_fixture_only')
  const reachability = assessReachability(draft.receiverMode, receiverURL)
  if (reachability.code === 'receiver_missing') issues.push('receiver_missing')
  else if (reachability.code === 'receiver_invalid') issues.push('receiver_invalid')
  else if (reachability.tone === 'blocked') issues.push('receiver_blocked')
  return issues
}

export function artifactIssues(artifact: LocalArtifact): ArtifactIssue[] {
  const issues: ArtifactIssue[] = []
  if (artifact.state !== 'ready') issues.push('artifact_not_ready')
  if (!artifact.path?.trim()) issues.push('artifact_path_missing')
  if (!/^[a-f0-9]{64}$/i.test(artifact.sha256?.trim() ?? '')) {
    issues.push('artifact_digest_invalid')
  }
  if (artifact.signature !== 'verified') issues.push('artifact_signature_unverified')
  return issues
}

export function canRequestEnrollment(artifact: LocalArtifact, enrollment: Enrollment): boolean {
  return (
    enrollment.grant === 'available' &&
    (enrollment.state === 'not_enrolled' || enrollment.state === 'failed') &&
    artifactIssues(artifact).length === 0
  )
}

export function canVerifyConnection(
  draft: FleetDraft,
  receiver: Receiver,
  enrollment: Enrollment,
): boolean {
  const reachability = assessReachability(draft.receiverMode, receiver.url)
  return (
    enrollment.grant === 'available' &&
    enrollment.state === 'enrolled' &&
    (receiver.state === 'configured' || receiver.state === 'reachable') &&
    receiver.tls !== 'error' &&
    reachability.tone !== 'blocked' &&
    reachability.tone !== 'unavailable'
  )
}

export function normalizeStages(stages: readonly FleetStage[]): FleetStageView[] {
  const provided = new Map(stages.map((stage) => [stage.id, stage]))
  return FLEET_STAGE_IDS.map((id) => {
    const stage = provided.get(id) ?? { id, state: 'unavailable' as const }
    if (stage.state === 'complete' && !stage.evidence?.trim()) {
      return {
        ...stage,
        state: 'blocked',
        correction: id === 'first_event' ? 'first_event_evidence' : 'stage_evidence',
      }
    }
    return { ...stage, correction: id }
  })
}

export function statusTone(
  state:
    | TargetState
    | ArtifactState
    | SignatureState
    | GrantState
    | EnrollmentState
    | ReceiverState
    | TLSState
    | VerificationState
    | FleetStageState,
): 'good' | 'warn' | 'bad' | 'neutral' {
  switch (state) {
    case 'verified_local':
    case 'ready':
    case 'verified':
    case 'available':
    case 'enrolled':
    case 'reachable':
    case 'complete':
      return 'good'
    case 'implemented_unverified':
    case 'preparing':
    case 'stale':
    case 'pending':
    case 'configured':
    case 'required':
    case 'running':
    case 'waiting':
    case 'unsigned':
      return 'warn'
    case 'fixture_only':
    case 'failed':
    case 'invalid':
    case 'revoked':
    case 'error':
    case 'blocked':
      return 'bad'
    default:
      return 'neutral'
  }
}

export function formatExactBytes(value: number | null | undefined, locale: FleetLocale): string | null {
  if (!Number.isSafeInteger(value) || Number(value) < 0) return null
  const number = new Intl.NumberFormat(locale === 'ru' ? 'ru-RU' : 'en-US').format(Number(value))
  return locale === 'ru' ? number + ' байт' : number + ' bytes'
}
