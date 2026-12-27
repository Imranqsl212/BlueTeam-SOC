# Privacy and cost control

Blue SOC has no activation service, advertising, mandatory analytics, seat limit, or monetization ingestion quota. The demo, cases, search, rules, replay, reporting templates, training, and regression tests work with AI disabled.

## Where data goes

- Lite stores evidence on the operator's machine. The default listener is `127.0.0.1` and the product makes no required cloud request after dependencies are installed.
- Team stores evidence in local SQLite and shared case/access state in operator-managed PostgreSQL. Team Fleet also records incoming evidence in the PostgreSQL journal. The supplied development profile disables PostgreSQL TCP.
- The opt-in endpoint collector writes records to a bounded private spool and has no network sender. Only the paired agent sends enrollment, verification, health and selected telemetry records to the enrolled Fleet receiver over mutual TLS. Collection starts only after an operator explicitly runs the collector; `check`, `enroll` and `verify` do not inventory processes.
- The selected profile can include device and health metadata, scoped process names and IDs, selected TCP endpoint metadata, exported log outcomes, selected package metadata, or selected file paths and hashes. Review the exact [profile and source description](endpoint-install.md) before starting. File content, packet payloads, process command lines and keystrokes are not sent.
- Pending local records have no time expiry. The queue is capped at the configured size; a full queue pauses sampling and can leave gaps. The next successful append removes acknowledged local rows. The device state also retains its identity, private key, receipt and queue settings; uninstalling the program does not remove that state.
- The authenticated receiver stores delivered events and original records until an operator removes the workspace data. Team history cleanup does not delete event evidence. No endpoint record is automatically routed to an AI provider.
- Optional local inference sends a bounded category-selection request to the exact local endpoint configured by the operator. A local proxy may itself call a cloud service; Blue SOC cannot infer that from a loopback address.
- [AI Connections](ai-integrations.md) can send requests to a configured external service. Catalog tests contact the service. Evaluation and streaming tests send synthetic prompts. Review the selected route, data scope, region, budget and upstream policy before allowing analysis. External calls may incur charges.

No imported file is automatically uploaded for enrichment. No browser session or subscription credential is scraped. Provider secrets must never be embedded in event data, URLs, exports, screenshots, or normal logs.

## Services data in the local candidate

- Review the [source fields](service-input.md) before connecting a reader.
  The service normalizer runs before SQLite or the Team service journal
  accepts a record. The original view in this workspace means the retained,
  minimized record. Source files, device queues and prior backups have
  their own lifetimes. Restrict access to each of them.
- Use stable route templates and gateway-generated request IDs. Keep tokens,
  cookies, bodies, query strings, customer names and account identifiers out
  of the export. Provide aliases for environments and infrastructure.
  A request ID, precise time, short label or selected process name can
  still correlate activity across systems.
- The [export preparer](service-input-exports.md) reads local files.
  Inspect the proposed scope and digest before creating a new file.
  The [pair check](service-input-pair.md) only measures whether observations
  can be joined. Neither command enrolls a source.
- A configured [local receiver](service-notify.md) gets a small case notice
  on loopback. Restrict the recipient, its queue and any downloaded [shift
  report](service-api.md#hand-over-a-shift) to the intended staff. Pausing
  an input or revoking a device stops future activity within its scope.
  It does not erase evidence, withdraw an accepted notice or end a lab limit.
- The optional [Team Services model](team-services-operations.md#optional-local-case-selection)
  selects a section of a locally built review. It receives fixed choices.
  Review the cited events and unknowns yourself. The model cannot change
  rules, issue commands, apply a limit or mark a case resolved.

## What is sensitive

Raw logs, normalized fields, host/user/process identifiers, notes, hunt queries, access reasons, backups, endpoint state, and model run history may contain personal or confidential information. File names and hashes can be sensitive even when file content is not collected. Command arguments are excluded from the endpoint default.

Sanitized regression bundles include only reviewed evidence and stable relationship-preserving substitutions. They can still reveal timestamps, executable names, rules, and labels. A checksum detects change; it is not anonymity or a trusted signature.

## Operator controls

- Keep each trust domain in a separate workspace and OS account where appropriate.
- Preview imports, field mappings, redaction, bundles, reports, and external actions before applying or sharing them.
- Use explicit local-only policy for private evidence. A failed local route must stop rather than fall back to cloud.
- Set a hard budget before any potentially paid inference. Unknown cost remains unknown.
- Back up before upgrades, test restore into fresh storage, and protect backup copies under the same retention policy.
- Purging active storage cannot erase prior downloads, backups, audit records, or filesystem remnants.

Software may be free while hardware, electricity, hosting, remote APIs, third-party feeds, signing, and network operations cost money. Blue SOC does not hide or sponsor those costs.

See [security guidance](../SECURITY.md), [retention](retention.md), [Team recovery](team-recovery.md), and [known limitations](KNOWN_LIMITATIONS.md).
