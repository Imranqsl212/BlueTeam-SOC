# Blue SOC 0.2.0 source

[Build and run](../README.md#run-the-demo) · [100-user check](team-hundred.md) · [Первые шаги](../README.ru.md) · [Verification record](STATUS.md)

This revision reduces memory allocation when a dashboard is waiting for new events. A weekly model directory containing moving aliases can refresh without losing selectable entries. The [Team exercise](team-hundred.md) covers concurrent edits, restart and visibility across two application processes. The exercise uses synthetic clients on one machine. Test your own access path and capacity before rolling out to a team.

The Services API, storage changes, access boundaries and recovery instructions below still apply. This source update introduces no additional schema change. Keep the current programs and a tested paired backup before upgrading. The original RC2 installers remain pinned to their own version.

## Blue SOC 0.2.0-rc.3

**Source preview · 27 December 2026** · [Build and run](../README.md#run-the-demo) · [Русский](../README.ru.md) · [Changelog](../CHANGELOG.md)

## From a failed request to a tested rule

1. Follow a request across a gateway and an application in [Services](daily-service.md). Inspect both records, compare the error rate with the previous minute and check the timing of a deployment.
2. Open a case and check how a proposed filter changes its [matching events](rule-impact.md). A missing required event or incomplete coverage can block activation. Team service filters need a separate reviewer.
3. Save a regression and run [offline checks](rules-ci.md) in CI. The included synthetic examples work without a model or a running database.
4. Track delivery in [Blue Inbox](one-site.md). A receipt confirms local storage. A person acknowledges the incident separately.

## Compatibility and recovery

- **Distribution.** Build from source on macOS or Linux. See [platform results](PLATFORMS.md) and the [verification record](STATUS.md) for the scope of prior trials. Installers and signed checksum lists for Lite RC2 still cover RC2 only. Private offline kits are outside this release.
- **Storage.** Service workspaces add SQLite tables and indexes. Team can upgrade PostgreSQL schema v1 to v2 on startup. [Back up and restore a paired copy](team-recovery.md) before upgrading. Roll back with the old programs and the corresponding pre-upgrade stores. Keep the newer data separately for review. See [Lite recovery](restore.md) and [upgrades](upgrades.md).
- **API and access.** The [Services API](service-api.md) adds grouped registration, reader management, investigations and notification receipts. Team checks workspace permissions and separates filter approval from drafting. Keep Lite on loopback on a trusted host. Only the isolated [gateway lab](protection-lab.md) changes traffic.
- **Limits.** The rule engine covers a [subset of Sigma](../internal/detect/MATRIX.md). A local Inbox cannot report a complete outage of its own host. Review [known limitations](KNOWN_LIMITATIONS.md) before a pilot. Formal acceptance is still open.

## Earlier release — Blue SOC Lite 0.2.0-rc.2

**For local evaluation on a trusted host.** The [Lite pre-release](lite-preview.md) has five packages and a signed checksum list. RC2 adds [Windows x64 with PowerShell](../README.md#windows-x64) and [Intel Mac](../README.md#macos-and-linux) alongside Apple Silicon and Linux on x64 and ARM64 with glibc 2.28 or later. Native application signing and formal acceptance remain open. Use a clean directory and the [English](../README.md) or [Russian](../README.ru.md) walkthrough. Start with the eight-event case. No model, agent or network account is needed.

## Follow a decision back to the evidence

The sample has three export alerts. The parent clause keeps only `e06`. Inspect an excluded event, save the required and excluded IDs, then change the parent in a temporary draft. An incorrect draft reports the missed event without replacing the saved rule or changing the incident. Watch the [31-second recording](screenshots/case.mp4).

Event search supports device, source, rule and time constraints. The analyst checks process identity when linking late exits and retired parents. Model findings link to available evidence. Treat a recommendation as a hypothesis. Response actions stay in simulation.

## Preserve the original case

Portable v2 keeps process exits and deterministic ordering at equal timestamps. Open unambiguous v1 cases directly. If the reader rejects a v1 case, use the original workspace and export it again with the current writer. Keep the original data until the reopened case and its test agree. Earlier readers need updating for v2.

For an append-only Lite source, review the [rule switch](connector.md#switch-the-rule-for-future-batches) before applying it. It affects future batches and preserves the existing case history. A draft in Tests changes neither the active rule nor the import checkpoint.

## Connect a test machine

Enable the receiver explicitly. Issue a single-use grant, verify the operating system, architecture and profile, then compare the returned device ID. A second grant for an unspent alias replaces the first. The agent buffers unsent records and supports a persistent pause. A full queue can interrupt observation. Certificate revocation prevents future delivery and leaves accepted evidence in place.

The [first connection guide](fleet-quickstart.md) explains how to reuse your data directory and receiver settings. The Lite downloads include a receiver. Build the separate endpoint package from the matching source on a build machine. Review the [installer guide](endpoint-install.md) and [platform results](PLATFORMS.md). A heartbeat confirms contact. For a profile that includes processes, look for a process observation to confirm visibility. RC2 corrects the alert and risk score when a late observation displaces a novelty alert. Earlier case decisions and notes remain available.

## Choose storage and models

Lite uses local SQLite. Team adds PostgreSQL, roles and paired recovery. Its default evidence snapshot and opt-in Fleet workspace have different storage contracts. Review [Team](team.md) and [load methodology](team-load.md) before benchmarking. The Fleet profile supports one trusted host with a single writer. It has no automatic failover.

The [provider matrix](AI_MATRIX.md) distinguishes real local Ollama answers from protocol fixtures and discovery. Personal settings can opt out of model use. Prices depend on catalog metadata. Missing rates mean unknown cost. External services need separate operator authorization.

## Upgrade on a restored copy

Stop writers before copying data. Keep the original executable and the complete pre-upgrade state together. For Team, preserve PostgreSQL, SQLite and the receiver registry from the same stop. Test the [restore procedure](team-recovery.md) on a disposable copy before switching versions. Never open a migrated database with an earlier binary as a rollback. Reconcile revocations before reconnecting devices.

**Rolling back the Fleet registry.** Stop every receiver that shares the registry. Earlier versions could export while a receiver was still serving requests. A current receiver holds a shared OS lock for its lifetime; on shutdown, it drains HTTP handlers before releasing that lock. `fleet-export` needs exclusive access and a new destination. If the registry is busy, wait for all receivers and exports to stop. Leave the lock file in place. The legacy-format export contains receiver state only. Keep the paired Team backup.

An audit or disk error after changing a device can leave a registry change in effect. Recheck Fleet and storage before repeating the action. For a failed grant, issue an explicit replacement only after checking the active device.

## Checks before distribution

Read the [dated results](STATUS.md), [known limits](KNOWN_LIMITATIONS.md), [security policy](../SECURITY.md) and [license notices](../NOTICE). Native installer, long-running performance, independent installation, distribution rights, signing and hosted CI each need their own evidence. An archive checksum verifies bytes against a trusted reference. It cannot establish who built them.

RC2 is a public pre-release for synthetic exercises. Production distribution still requires independent acceptance, publisher signatures, a final attribution review and owner confirmation of the private reporting channel.
