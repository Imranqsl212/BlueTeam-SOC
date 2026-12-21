import { useId, type ReactNode } from 'react'
import {
  DEFAULT_TARGETS,
  artifactIssues,
  assessReachability,
  canRequestEnrollment,
  canVerifyConnection,
  draftIssues,
  findTarget,
  formatExactBytes,
  normalizeStages,
  statusTone,
  type ArtifactIssue,
  type ArtifactState,
  type CollectionProfile,
  type ConnectionVerification,
  type DraftIssue,
  type Enrollment,
  type EnrollmentState,
  type FleetArch,
  type FleetDraft,
  type FleetLocale,
  type FleetOS,
  type FleetStage,
  type FleetStageID,
  type FleetStageState,
  type FleetTarget,
  type GrantState,
  type LocalArtifact,
  type LocalStoragePlan,
  type Receiver,
  type ReceiverMode,
  type SignatureState,
  type TargetState,
  type TLSState,
  type VerificationState,
  type WorkspaceOption,
} from './model'
import { messagesFor, type FleetMessageOverrides, type FleetMessages } from './messages'
import './fleet.css'

export * from './model'
export * from './messages'

export const TRANSPARENT_PROFILE_ID = 'transparent-local-v1'

export type FleetWorkbenchProps = {
  locale?: FleetLocale
  messageOverrides?: FleetMessageOverrides
  draft: FleetDraft
  workspaces: readonly WorkspaceOption[]
  profiles?: readonly CollectionProfile[]
  targets?: readonly FleetTarget[]
  receiver?: Receiver
  localStorage?: LocalStoragePlan
  artifact?: LocalArtifact
  enrollment?: Enrollment
  verification?: ConnectionVerification
  stages?: readonly FleetStage[]
  busyAction?: 'prepare' | 'enroll' | 'verify' | null
  onDraftChange?: (draft: FleetDraft) => void
  onPrepareArtifact?: (draft: FleetDraft) => void
  onRequestEnrollment?: () => void
  onVerifyConnection?: () => void
}

const emptyReceiver: Receiver = { state: 'unavailable', tls: 'unavailable' }
const emptyArtifact: LocalArtifact = { state: 'not_prepared', signature: 'unavailable' }
const emptyEnrollment: Enrollment = { grant: 'unavailable', state: 'not_enrolled' }
const emptyVerification: ConnectionVerification = { state: 'unavailable' }

function StateBadge({ label, state }: { label: string; state: Parameters<typeof statusTone>[0] }) {
  return (
    <span className="fleet-state" data-tone={statusTone(state)}>
      {label}
    </span>
  )
}

function Panel({
  title,
  intro,
  children,
  className = '',
}: {
  title: string
  intro?: string
  children: ReactNode
  className?: string
}) {
  return (
    <section className={'fleet-panel ' + className}>
      <header className="fleet-panel-heading">
        <h2>{title}</h2>
        {intro && <p>{intro}</p>}
      </header>
      {children}
    </section>
  )
}

function targetLabel(state: TargetState, m: FleetMessages): string {
  switch (state) {
    case 'verified_local':
      return m.targetVerifiedLocal
    case 'implemented_unverified':
      return m.targetImplementedUnverified
    case 'fixture_only':
      return m.targetFixtureOnly
    default:
      return m.targetUnavailable
  }
}

function artifactLabel(state: ArtifactState, m: FleetMessages): string {
  switch (state) {
    case 'preparing':
      return m.artifactPreparing
    case 'ready':
      return m.artifactReady
    case 'stale':
      return m.artifactStale
    case 'failed':
      return m.artifactFailed
    default:
      return m.artifactNotPrepared
  }
}

function signatureLabel(state: SignatureState, m: FleetMessages): string {
  switch (state) {
    case 'unsigned':
      return m.signatureUnsigned
    case 'verified':
      return m.signatureVerified
    case 'invalid':
      return m.signatureInvalid
    default:
      return m.signatureUnavailable
  }
}

function grantLabel(state: GrantState, m: FleetMessages): string {
  switch (state) {
    case 'pending':
      return m.grantPending
    case 'available':
      return m.grantAvailable
    case 'revoked':
      return m.grantRevoked
    default:
      return m.grantUnavailable
  }
}

function enrollmentLabel(state: EnrollmentState, m: FleetMessages): string {
  switch (state) {
    case 'pending':
      return m.enrollmentPending
    case 'enrolled':
      return m.enrollmentEnrolled
    case 'failed':
      return m.enrollmentFailed
    case 'revoked':
      return m.enrollmentRevoked
    default:
      return m.enrollmentNotEnrolled
  }
}

function tlsLabel(state: TLSState, m: FleetMessages): string {
  switch (state) {
    case 'required':
      return m.tlsRequired
    case 'verified':
      return m.tlsVerified
    case 'error':
      return m.tlsError
    default:
      return m.tlsUnavailable
  }
}

function verificationLabel(state: VerificationState, m: FleetMessages): string {
  switch (state) {
    case 'not_run':
      return m.verificationNotRun
    case 'running':
      return m.verificationRunning
    case 'verified':
      return m.verificationVerified
    case 'failed':
      return m.verificationFailed
    default:
      return m.verificationUnavailable
  }
}

function stageLabel(id: FleetStageID, m: FleetMessages): string {
  switch (id) {
    case 'receiver':
      return m.stageReceiver
    case 'enrollment':
      return m.stageEnrollment
    case 'heartbeat':
      return m.stageHeartbeat
    case 'first_event':
      return m.stageFirstEvent
    case 'rule':
      return m.stageRule
    case 'ui_delivery':
      return m.stageUIDelivery
  }
}

function stageStateLabel(state: FleetStageState, m: FleetMessages): string {
  switch (state) {
    case 'complete':
      return m.statusComplete
    case 'waiting':
      return m.statusWaiting
    case 'blocked':
      return m.statusBlocked
    default:
      return m.statusUnavailable
  }
}

function correctionLabel(
  correction: FleetStageID | 'stage_evidence' | 'first_event_evidence',
  m: FleetMessages,
): string {
  switch (correction) {
    case 'receiver':
      return m.correctionReceiver
    case 'enrollment':
      return m.correctionEnrollment
    case 'heartbeat':
      return m.correctionHeartbeat
    case 'first_event':
      return m.correctionFirstEvent
    case 'first_event_evidence':
      return m.correctionFirstEventEvidence
    case 'stage_evidence':
      return m.correctionStageEvidence
    case 'rule':
      return m.correctionRule
    case 'ui_delivery':
      return m.correctionUIDelivery
  }
}

function draftIssueLabel(issue: DraftIssue, m: FleetMessages): string {
  const labels: Record<DraftIssue, string> = {
    workspace_missing: m.issueWorkspaceMissing,
    label_missing: m.issueLabelMissing,
    label_invalid: m.issueLabelInvalid,
    profile_missing: m.issueProfileMissing,
    target_missing: m.issueTargetMissing,
    target_unavailable: m.issueTargetUnavailable,
    target_fixture_only: m.issueTargetFixtureOnly,
    receiver_missing: m.issueReceiverMissing,
    receiver_invalid: m.issueReceiverInvalid,
    receiver_blocked: m.issueReceiverBlocked,
  }
  return labels[issue]
}

function artifactIssueLabel(issue: ArtifactIssue, m: FleetMessages): string {
  const labels: Record<ArtifactIssue, string> = {
    artifact_not_ready: m.issueArtifactNotReady,
    artifact_path_missing: m.issueArtifactPathMissing,
    artifact_digest_invalid: m.issueArtifactDigestInvalid,
    artifact_signature_unverified: m.issueArtifactSignatureUnverified,
  }
  return labels[issue]
}

function reachabilityLabel(
  code: ReturnType<typeof assessReachability>['code'],
  m: FleetMessages,
): string {
  switch (code) {
    case 'receiver_missing':
      return m.reachabilityReceiverMissing
    case 'receiver_invalid':
      return m.reachabilityReceiverInvalid
    case 'same_machine_loopback':
      return m.reachabilitySameMachineLoopback
    case 'same_machine_requires_loopback':
      return m.reachabilitySameMachineRequiresLoopback
    case 'loopback_not_remote':
      return m.reachabilityLoopbackNotRemote
    case 'tls_required':
      return m.reachabilityTLSRequired
    case 'reachable_shape':
      return m.reachabilityReady
  }
}

function osLabel(os: FleetOS, m: FleetMessages): string {
  return os === 'macos' ? m.osMacos : os === 'linux' ? m.osLinux : m.osWindows
}

function archLabel(arch: FleetArch, m: FleetMessages): string {
  return arch === 'arm64' ? m.archArm64 : m.archX8664
}

export function FleetWorkbench({
  locale = 'en',
  messageOverrides,
  draft,
  workspaces,
  profiles: suppliedProfiles,
  targets = DEFAULT_TARGETS,
  receiver = emptyReceiver,
  localStorage = {},
  artifact = emptyArtifact,
  enrollment = emptyEnrollment,
  verification = emptyVerification,
  stages = [],
  busyAction = null,
  onDraftChange,
  onPrepareArtifact,
  onRequestEnrollment,
  onVerifyConnection,
}: FleetWorkbenchProps) {
  const m = messagesFor(locale, messageOverrides)
  const profiles: readonly CollectionProfile[] = suppliedProfiles ?? [
    { id: TRANSPARENT_PROFILE_ID, label: m.profileName, summary: m.profileSummary },
  ]
  const receiverName = useId()
  const labelHintID = useId()
  const prepareIssuesID = useId()
  const titleID = useId()
  const target = findTarget(draft, targets)
  const reachability = assessReachability(draft.receiverMode, receiver.url)
  const preparationIssues = draftIssues(draft, workspaces, profiles, targets, receiver.url)
  const enrollmentIssues = artifactIssues(artifact)
  const ladder = normalizeStages(stages)
  const spoolCap = formatExactBytes(localStorage.spoolCapBytes, locale)
  const canPrepare = preparationIssues.length === 0 && busyAction !== 'prepare'
  const canEnroll = canRequestEnrollment(artifact, enrollment) && busyAction !== 'enroll'
  const canVerify = canVerifyConnection(draft, receiver, enrollment) && busyAction !== 'verify'
  const update = (patch: Partial<FleetDraft>) => onDraftChange?.({ ...draft, ...patch })

  return (
    <article className="fleet" lang={locale} aria-labelledby={titleID}>
      <header className="fleet-heading">
        <div>
          <h1 id={titleID}>{m.title}</h1>
          <p>{m.intro}</p>
        </div>
        {target && <StateBadge state={target.state} label={targetLabel(target.state, m)} />}
      </header>

      <div className="fleet-layout">
        <div className="fleet-main-column">
          <Panel title={m.definitionTitle} intro={m.definitionIntro}>
            <div className="fleet-fields">
              <label>
                <span>{m.workspace}</span>
                <select
                  value={draft.workspaceID}
                  disabled={!onDraftChange}
                  onChange={(event) => update({ workspaceID: event.currentTarget.value })}
                >
                  <option value="">{m.chooseWorkspace}</option>
                  {workspaces.map((workspace) => (
                    <option key={workspace.id} value={workspace.id}>
                      {workspace.label}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                <span>{m.serverLabel}</span>
                <input
                  value={draft.label}
                  readOnly={!onDraftChange}
                  aria-describedby={labelHintID}
                  aria-invalid={draft.label.length > 0 && preparationIssues.includes('label_invalid')}
                  onChange={(event) => update({ label: event.currentTarget.value })}
                />
                <small id={labelHintID}>{m.serverLabelHint}</small>
              </label>
              <label>
                <span>{m.operatingSystem}</span>
                <select
                  value={draft.os}
                  disabled={!onDraftChange}
                  onChange={(event) => update({ os: event.currentTarget.value as FleetOS })}
                >
                  {(['macos', 'linux', 'windows'] as const).map((os) => (
                    <option key={os} value={os}>
                      {osLabel(os, m)}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                <span>{m.architecture}</span>
                <select
                  value={draft.arch}
                  disabled={!onDraftChange}
                  onChange={(event) => update({ arch: event.currentTarget.value as FleetArch })}
                >
                  {(['arm64', 'x86_64'] as const).map((arch) => (
                    <option key={arch} value={arch}>
                      {archLabel(arch, m)}
                    </option>
                  ))}
                </select>
              </label>
              <label className="fleet-field-wide">
                <span>{m.collectionProfile}</span>
                <select
                  value={draft.profileID}
                  disabled={!onDraftChange}
                  onChange={(event) => update({ profileID: event.currentTarget.value })}
                >
                  {profiles.map((profile) => (
                    <option key={profile.id} value={profile.id}>
                      {profile.label}
                    </option>
                  ))}
                </select>
                <small>
                  {profiles.find((profile) => profile.id === draft.profileID)?.summary ?? m.unavailable}
                </small>
              </label>
            </div>
            <dl className="fleet-inline-facts">
              <div>
                <dt>{m.targetStatus}</dt>
                <dd>
                  {target ? (
                    <StateBadge state={target.state} label={targetLabel(target.state, m)} />
                  ) : (
                    m.unavailable
                  )}
                </dd>
              </div>
              {target?.detail && (
                <div>
                  <dt>{m.targetStatus}</dt>
                  <dd>{target.detail}</dd>
                </div>
              )}
            </dl>
          </Panel>

          <Panel title={m.reachabilityTitle} intro={m.reachabilityIntro}>
            <fieldset className="fleet-receiver-modes">
              <legend>{m.receiverMode}</legend>
              {(
                [
                  ['same_machine', m.sameMachine, m.sameMachineDetail],
                  ['private_team', m.privateTeam, m.privateTeamDetail],
                  ['always_on_tls', m.alwaysOnTLS, m.alwaysOnTLSDetail],
                ] as const
              ).map(([mode, label, detail]) => (
                <label key={mode}>
                  <input
                    type="radio"
                    name={receiverName}
                    value={mode}
                    checked={draft.receiverMode === mode}
                    disabled={!onDraftChange}
                    onChange={() => update({ receiverMode: mode as ReceiverMode })}
                  />
                  <span>
                    <strong>{label}</strong>
                    <small>{detail}</small>
                  </span>
                </label>
              ))}
            </fieldset>
            <dl className="fleet-inline-facts">
              <div>
                <dt>{m.receiverURL}</dt>
                <dd>{receiver.url ? <code>{receiver.url}</code> : m.unavailable}</dd>
              </div>
              <div>
                <dt>{m.tlsState}</dt>
                <dd>
                  <StateBadge state={receiver.tls} label={tlsLabel(receiver.tls, m)} />
                </dd>
              </div>
            </dl>
            <p
              className="fleet-callout"
              data-tone={reachability.tone}
              role={reachability.tone === 'blocked' ? 'alert' : 'status'}
            >
              {reachabilityLabel(reachability.code, m)}
            </p>
            {receiver.detail && <p className="fleet-detail">{receiver.detail}</p>}
          </Panel>

          <Panel title={m.contractTitle} intro={m.contractIntro}>
            <div className="fleet-contract">
              <section>
                <h3>{m.dataTitle}</h3>
                <ul>
                  <li>{m.dataIdentity}</li>
                  <li>{m.dataHealth}</li>
                  <li>{m.dataProcesses}</li>
                  <li>{m.dataFiles}</li>
                </ul>
                <p className="fleet-limit">{m.dataExcluded}</p>
              </section>
              <section>
                <h3>{m.privilegeTitle}</h3>
                <ul>
                  <li>{m.privilegeAccount}</li>
                  <li>{m.privilegeVisibility}</li>
                  <li>{m.privilegeFiles}</li>
                  <li>{m.privilegePersistence}</li>
                </ul>
              </section>
              <section>
                <h3>{m.storageTitle}</h3>
                <dl>
                  <div>
                    <dt>{m.statePath}</dt>
                    <dd>
                      {localStorage.statePath ? <code>{localStorage.statePath}</code> : m.unavailable}
                    </dd>
                  </div>
                  <div>
                    <dt>{m.spoolCap}</dt>
                    <dd>{spoolCap ?? m.unavailable}</dd>
                  </div>
                  <div>
                    <dt>{m.localRetention}</dt>
                    <dd>{localStorage.retention ?? m.defaultRetention}</dd>
                  </div>
                </dl>
                <p>{m.storagePermissions}</p>
                <p>{m.storageEviction}</p>
              </section>
            </div>
          </Panel>

          <Panel title={m.lifecycleTitle} className="fleet-lifecycle">
            <dl>
              <div>
                <dt>{m.restartTitle}</dt>
                <dd>{m.restartText}</dd>
              </div>
              <div>
                <dt>{m.bufferTitle}</dt>
                <dd>{m.bufferText}</dd>
              </div>
              <div>
                <dt>{m.revokeTitle}</dt>
                <dd>{m.revokeText}</dd>
              </div>
              <div>
                <dt>{m.uninstallTitle}</dt>
                <dd>{m.uninstallText}</dd>
              </div>
            </dl>
          </Panel>
        </div>

        <aside className="fleet-side-column" aria-label={m.ladderTitle}>
          <Panel title={m.artifactTitle} intro={m.artifactIntro}>
            <dl className="fleet-facts">
              <div>
                <dt>{m.artifactState}</dt>
                <dd>
                  <StateBadge state={artifact.state} label={artifactLabel(artifact.state, m)} />
                </dd>
              </div>
              <div>
                <dt>{m.artifactPath}</dt>
                <dd>{artifact.path ? <code>{artifact.path}</code> : m.unavailable}</dd>
              </div>
              <div>
                <dt>{m.artifactDigest}</dt>
                <dd>{artifact.sha256 ? <code>{artifact.sha256}</code> : m.unavailable}</dd>
              </div>
              <div>
                <dt>{m.artifactSignature}</dt>
                <dd>
                  <StateBadge state={artifact.signature} label={signatureLabel(artifact.signature, m)} />
                </dd>
              </div>
              <div>
                <dt>{m.artifactPublication}</dt>
                <dd>{m.artifactNotPublished}</dd>
              </div>
            </dl>
            {artifact.signatureDetail && <p className="fleet-detail">{artifact.signatureDetail}</p>}
            {artifact.state === 'failed' && (
              <p className="fleet-callout" data-tone="blocked" role="alert">
                {artifact.error || m.artifactErrorFallback}
              </p>
            )}
            {onPrepareArtifact && artifact.state !== 'preparing' && artifact.state !== 'ready' && (
              <div className="fleet-action">
                <button
                  type="button"
                  className="primary"
                  disabled={!canPrepare}
                  aria-describedby={!canPrepare ? prepareIssuesID : undefined}
                  onClick={() => onPrepareArtifact(draft)}
                >
                  {m.prepareArtifact}
                </button>
                {!!preparationIssues.length && (
                  <ul id={prepareIssuesID} className="fleet-corrections">
                    {preparationIssues.map((issue) => (
                      <li key={issue}>{draftIssueLabel(issue, m)}</li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </Panel>

          <Panel title={m.enrollmentTitle} intro={m.enrollmentIntro}>
            <dl className="fleet-facts">
              <div>
                <dt>{m.backendGrant}</dt>
                <dd>
                  <StateBadge state={enrollment.grant} label={grantLabel(enrollment.grant, m)} />
                </dd>
              </div>
              <div>
                <dt>{m.enrollmentState}</dt>
                <dd>
                  <StateBadge state={enrollment.state} label={enrollmentLabel(enrollment.state, m)} />
                </dd>
              </div>
              {enrollment.endpointID && (
                <div>
                  <dt>{m.endpointID}</dt>
                  <dd>
                    <code>{enrollment.endpointID}</code>
                  </dd>
                </div>
              )}
            </dl>
            {enrollment.grant === 'unavailable' && (
              <p className="fleet-callout" data-tone="unavailable" role="status">
                {m.enrollmentUnavailable}
              </p>
            )}
            {enrollment.detail && <p className="fleet-detail">{enrollment.detail}</p>}
            {onRequestEnrollment && canEnroll && (
              <button type="button" className="primary" onClick={onRequestEnrollment}>
                {m.enrollServer}
              </button>
            )}
            {enrollment.grant === 'available' &&
              !canEnroll &&
              enrollment.state !== 'enrolled' &&
              enrollmentIssues.length > 0 && (
                <ul className="fleet-corrections">
                  {enrollmentIssues.map((issue) => (
                    <li key={issue}>{artifactIssueLabel(issue, m)}</li>
                  ))}
                </ul>
              )}
          </Panel>

          <Panel title={m.verificationTitle} intro={m.verificationIntro}>
            <dl className="fleet-facts">
              <div>
                <dt>{m.verificationState}</dt>
                <dd>
                  <StateBadge
                    state={verification.state}
                    label={verificationLabel(verification.state, m)}
                  />
                </dd>
              </div>
              {verification.observedAt && (
                <div>
                  <dt>{m.verificationObservedAt}</dt>
                  <dd>
                    <time dateTime={verification.observedAt}>{verification.observedAt}</time>
                  </dd>
                </div>
              )}
            </dl>
            {verification.detail && <p className="fleet-detail">{verification.detail}</p>}
            {onVerifyConnection && canVerify && (
              <button type="button" onClick={onVerifyConnection}>
                {m.verifyConnection}
              </button>
            )}
            <p className="fleet-boundary">{m.genuineEventBoundary}</p>
          </Panel>

          <Panel title={m.ladderTitle} intro={m.ladderIntro} className="fleet-ladder-panel">
            <ol className="fleet-ladder">
              {ladder.map((stage, index) => (
                <li key={stage.id} data-tone={statusTone(stage.state)}>
                  <span className="fleet-step-number" aria-hidden="true">
                    {index + 1}
                  </span>
                  <div>
                    <div className="fleet-step-heading">
                      <h3>{stageLabel(stage.id, m)}</h3>
                      <StateBadge state={stage.state} label={stageStateLabel(stage.state, m)} />
                    </div>
                    {stage.detail && <p>{stage.detail}</p>}
                    {(stage.evidence || stage.observedAt) && (
                      <dl>
                        {stage.evidence && (
                          <div>
                            <dt>{m.evidence}</dt>
                            <dd>
                              <code>{stage.evidence}</code>
                            </dd>
                          </div>
                        )}
                        {stage.observedAt && (
                          <div>
                            <dt>{m.observedAt}</dt>
                            <dd>
                              <time dateTime={stage.observedAt}>{stage.observedAt}</time>
                            </dd>
                          </div>
                        )}
                      </dl>
                    )}
                    {stage.state !== 'complete' && (
                      <p className="fleet-correction">{correctionLabel(stage.correction, m)}</p>
                    )}
                  </div>
                </li>
              ))}
            </ol>
          </Panel>
        </aside>
      </div>
    </article>
  )
}

export default FleetWorkbench
