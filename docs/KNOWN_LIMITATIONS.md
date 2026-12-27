# Known limitations

This document describes the current source tree. Consult the [dated verification record](STATUS.md) for the exact revision, test conditions and gaps. The [release gate register](release-gates.json) tracks separate distribution requirements.

## Release status

- The current tree is a development preview. Required release gates are unresolved until they are rerun against an exact candidate archive.
- The [Lite preview](lite-preview.md) has a detached signature over the checksum list. The executables lack publisher code signing and Apple notarization. Verify the one-time public key against a trusted repository copy.
- The [native checks](PLATFORMS.md) include hosted runs. The build workflows have read-only repository access. They do not publish a release.
- The paired Team Fleet exercise uses two network-isolated Linux guests, two server processes, a temporary PostgreSQL instance and two analyst browser sessions on one host. The published server ran on native x64 and ARM64 Ubuntu with two isolated Debian guests per host. Both agents came from the matching source archive. Two physical endpoints and wide-area delivery remain untested.

## Services in the RC3 source preview

The [one-site guide](one-site.md) and [Team exercise](team-services.md)
require local builds or the [matching private kits](private-install.md).
The local kits are unsigned. RC2 keeps its original
feature set. Open the [console guide](service-console.md) for the boundaries
of each integration.

- The operator selects readers on the host. A domain name cannot grant log
  access. A loopback readiness check tests only the configured local
  application. A powered-off VPS needs an independent observer.
- A unique, trusted gateway ID plus matching method, route and time can
  join two records. [Ambiguous observations](service-input.md) can
  undercount traffic. Neither request counts nor cases identify people.
  An adjacent deployment and an API slowdown do not establish causality.
- A service workspace accepts up to 100,000 normalized records or 128 MiB
  and reserves at least 512 MiB of free disk. Database files, journals,
  indexes, source exports and backups need additional space. Live readers
  pause at capacity. Lite offers reviewed, opt-in expiry based on receipt
  time. Protected references remain. Expired record fingerprints have a
  separate 500,000-entry ceiling. Team does not expire this evidence.
  The [full-workspace checks](service-capacity.md) measure actual database
  size, request lookup and reports on a disposable copy.
- A [file comparison](service-integrity.md) needs an existing Linux
  Custom Fleet observation after registration. The approved service sees
  a label, comparison result and observation metadata. Fleet retains the
  original file record. Silent intervals give no evidence of current file
  contents. Clock outliers remain in history. Upgrade the local receiver
  before enabling this rule.
- The [local Inbox](service-inbox.md) can accept a notice without a browser.
  Acceptance and human acknowledgement are separate. Delivery requires the
  server and recipient. External messaging and cloud policy adapters have
  local contract tests only. Docker and CloudTrail support reviewed exports.
  [Cloudflare decisions](service-input-cloudflare.md) require a minimized
  file for one service. One request can have several recorded decisions.
  A replay on another source counts again. Missing decisions and final
  delivery to the origin cannot be inferred from this file.
- The [lab gateway](service-gateway.md) controls one prepared route on one
  synthetic site. Production gateways, global rate limits, volumetric
  protection and automatic blocking are outside this trial. Local expiry
  depends on a running executor and a healthy gateway. Sleep, an unavailable
  executor or a conflicting admin change can delay restoration. Verify the
  actual version and the rollback probes before declaring recovery.
- The Team Services launcher uses one trusted host. Keep a [stopped copy of
  the whole set](team-services-operations.md) and an independent current
  access checkpoint. There is no automatic failover.

## Endpoint and fleet

- The Rust endpoint is low-privilege, opt-in telemetry. It is not an EDR agent. It has no remote command execution, credential collection, content capture, or self-propagation.
- Without a receiver, Fleet is a preparation screen. Lite enables a TLS receiver only with `-fleet-listen`. Use `-fleet-host` for an address reachable from the authorized device. A single-use grant establishes the device identity. The agent delivers events over mutual TLS and supports certificate rotation. Revocation stops future delivery. It leaves previously accepted evidence intact.
- An operator must transfer the grant privately and run the agent on the authorized machine. The console does not install agents, execute upgrades or uninstall devices. Version targets are advisory. Delivery retries use a bounded local queue. Sampling may pause when it fills. If a registry change succeeds before a local audit write fails, refresh the device and reconcile the audit before retrying. A revocation stays effective.
- A local file import trusts the alias supplied in the exported record. It supplies no proof of device ownership. The `endpoint-live.mjs` browser test follows a synthetic endpoint spool with no host collector or enrollment.
- Process collection is polling-based. Short-lived processes can be missed. macOS visibility is permission-limited, command arguments are intentionally excluded, and sleep or shutdown interrupts continuous observation.
- The endpoint decoder rejects unsupported schema fields rather than guessing. It validates each canonical sequence but does not yet diagnose gaps or enforce cross-record sequence monotonicity.

## Ingestion and live delivery

- File follow is for bounded, local, append-only exports. Rotation or a changed committed prefix stops for review; automatic recovery policy selection is not implemented.
- The SQLite event row and file checkpoint commit together. The live cursor is workspace-scoped and binds storage position to stored evidence, but it is not a portable identifier across restored databases.
- Server-Sent Events use authenticated headers, bounded queues, resume, and explicit stale-cursor recovery. Tests cover revocation with queued SSE events and buffered GET/POST evidence; expired-cursor retention policy, slow-reader scale, browser-cache revocation across every view, and multi-process power-loss tests remain release gates.
- OTLP logs, authenticated webhook ingestion, private relay transport, and live vendor connectors are not implemented. Wazuh, CloudTrail, Suricata, Sysmon, Zeek, and related readers are fixture-tested unless dated live evidence says otherwise.

## Detection and investigation

- Sigma support is an explicit subset documented in [the detection matrix](../internal/detect/MATRIX.md). Unsupported constructs are errors; this is not full Sigma conformance.
- RC2 recalculates the affected novelty alerts and review score when a late process record changes the order. The [paired Fleet exercise](PLATFORMS.md) covers a bounded sequence. Review the underlying events when deciding which activity was first. Case history can retain a decision on a withdrawn alert.
- The eight-event case, replay, comparison, and portable regression workflow are implemented, but candidate-wide renamed-device, shuffled-arrival and recovery checks must be rerun after changes. The current archive rehearsal result belongs in dated release evidence rather than this general limitation list.
- Search is deliberately bounded. Results expose scope and truncation, but scheduled hunts, large distributed indexes, and ClickHouse or JetStream are not included.

## AI and providers

- AI is optional. The existing deterministic case workflow and optional local Ollama selector work without cloud accounts.
- Model discovery, connection tests and inference depend on the privately configured route, installed services and operator approvals. Network and CLI adapters have separate capabilities. Catalog entries, local protocol fixtures and an available CLI executable cannot establish that a paid provider returned a valid result.
- No Top 100 live ranking is claimed. Synthetic 150-entry tests are not evidence of current OpenRouter ranking semantics.
- Provider costs depend on upstream billing. Local budget counters reset on restart. Model selection and role routing do not guarantee service availability. Keep external routes disabled for isolated exercises.

## Team, privacy, and operations

- Team uses a fixed SQLite evidence snapshot by default. The opt-in `serve -profile team -team-fleet` preview runs on one trusted host with one receiver, an indexed registry and a SQLite projection of the PostgreSQL event journal. Only one live workspace and one writer are supported per projection. A second UI process shares that projection without opening another receiver. Replication across hosts and automatic failover remain unsupported.
- Preserve PostgreSQL, the projection and the matching receiver directory together. A restored copy may lack subsequent revocations. Reconcile them with network access closed before reconnecting devices.
- Team roles, audit and retention do not secure a public web deployment. Keep the UI on loopback. The device TLS receiver serves a separate purpose. OIDC/SSO and database-owner independence are outside this preview.
- SQLite and local process permissions remain part of the Lite trust boundary. A privileged host or database owner can alter local state.
- Older v1 cases may have lost event kind, device scope or ordering at a time tie. If rejected, export again from the original workspace using a [v2 writer](../internal/bundle/README.md). A matching rule alone cannot recover lost context.
- Evidence exports require operator review. Redaction reduces disclosure risk but does not make a bundle anonymous or signed.
- English is the default interface. Russian localization is partial.

## Performance and assurance

- The [Team measurements](team-load.md) separate phased enrollment, sustained TLS delivery, stream receipt and rendering in two browsers. A full enrollment series can stop before all devices register. Successful short runs do not establish a continuous service level. The synthetic file ingestion benchmark measures a different path. No million-event recovery or distributed capacity claim is made.
- Local unit, race, browser, and packaging checks are bounded evidence. They do not establish universal compatibility, perfect detection, or absence of defects.
- A release requires an independent installation from the exact archive and zero unresolved critical or high-impact defects in included paths. That decision has not been made for this preview.
