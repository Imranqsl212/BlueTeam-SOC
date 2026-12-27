# Changelog

All notable changes are recorded here. Blue SOC follows [the version policy](VERSIONING.md). Dates and release identifiers are added only when an owner approves a release.

## 0.2.0 · Source changes since RC3

- Idle event streams no longer reserve an entire 100-event page on every poll. Alert matching keeps only entries for the requested page.
- Catalog refresh accepts a weekly text directory containing moving provider aliases. Only eligible exact IDs remain selectable.
- Run the [100-user Team check](docs/team-hundred.md) against a local disposable installation. Verify concurrent edits, isolation, shared decisions, stream delivery and restart. The ten-minute profile enforces the same deadlines.
- Verify installation on native runners and review [candidate-bound evidence](docs/release.md) before release. The published RC2 installers remain separate.

## 0.2.0-rc.3 · 2026-12-27

See the [0.2.0 preview notes](docs/RELEASE_NOTES.md) for the upgrade path and platform limits.

### Detection tests and rule impact

- Compare a draft against a case, a saved test or a bounded interval of retained history. Review required misses, unexpected matches and gaps in coverage before making a decision.
- Run synthetic suites offline with `bluesoc rules test`. [The CLI guide](docs/rules-ci.md) documents exit codes, JSON results and portable test compatibility.
- Review a Team service filter with a second person and keep the recorded decision alongside the comparison.

### Services and local delivery

This work follows Lite RC2. The public installer pins, RC2 artifacts and
training demo remain unchanged. RC3 is distributed as source.

- Blue Inbox now waits up to 500 ms for a busy journal during HTTP delivery.
  Listing receipts while a notification arrives can finish within the same
  attempt. Long contention still returns 503 for the normal sender retry.
- The offline package checks now verify the Zig and MinGW-w64 notices and
  the source review pins the six synthetic Services input files.
- Install the [private Lite kit](docs/private-install.md) from a verified
  local archive on macOS, Linux or Windows x64. The package checks are
  separate from evidence of native installation on each platform.
- Open **Services → Add Infrastructure** to bind a website, API, local
  application check, Linux source or reviewed Docker, CloudTrail or
  [Cloudflare](docs/service-input-cloudflare.md) export. Count firewall
  decisions separately from requests. Inspect normalized records and link
  a request across two trusted readers.
- Register a reviewed service and its readers in one transaction. A
  rejected group leaves no partial service or initial reader checkpoints.
  Keep revoked source IDs separate from the current reader list.
- Compare one [approved Linux file](docs/service-integrity.md) using
  existing Fleet Custom observations. An unavailable file and a digest
  difference have separate explanations. A later match updates the case
  without closing it for the analyst. Upgrade the local Inbox first.
- Trace a case to its evidence, assign it, adjust detection thresholds with
  a preview and preserve the decision in the existing case history.
  Compare API errors and latency with the preceding minute. Check the
  latest nearby deployment separately. Investigate without a model or
  enable a narrowly scoped local selector.
- Send notices to a local Inbox, track retry and recovery, and distinguish
  acceptance from a person's acknowledgement. Export a reviewed service,
  incident or on-call report.
- Run a [single VPS](docs/one-site.md) or [Team Services](docs/team-services.md)
  trial with private access. Keep the Linux agent and collector together,
  review consent and verify receipt after restart.
- Apply one reviewed, temporary Nginx limit in an [isolated two-site
  exercise](docs/protection-lab.md). Team separates proposal and approval.
  Inspect gateway decisions, check both sites and verify rollback or expiry.
  There is no live cloud policy writer.
- Use the [service API](docs/service-api.md) and its separate OpenAPI file.
  New workspaces add SQLite tables and indexes. Preserve the matching
  PostgreSQL journal in Team. Rehearse [restore and rollback on a
  copy](docs/upgrades.md). Check [platform scope](docs/PLATFORMS.md)
  and [operational limits](docs/KNOWN_LIMITATIONS.md) before installation.

## Earlier previews through 0.2.0-rc.2

### Analyst and operator workflows

- Follow the [31-second case](docs/gallery.md) from parent process evidence through a deliberately broken draft and a passing test.
- Preserve process exits and tied event order in portable bundles v2. Export ambiguous v1 cases again from the original workspace.
- Switch a continuing Lite file to a previewed rule for future batches while preserving older evidence and its rule history.

- Run a temporary detection edit against a saved test, inspect missing and unexpected IDs and restore the saved text without activating a new rule.
- Search events by device, rule, source and bounded time. Reject stale process relationships when the event order, device identity or parent has changed.
- Connect a device with time-limited grants, an expected device ID, mutual TLS, a bounded sender queue, version targets and explicit revocation. Distinguish committed registry changes from incomplete audit records.
- Save personal model routing choices, opt out of inference and review cost estimates where rates are available. Check answers against cited event IDs.
- Verify an offline Team checkpoint across PostgreSQL, SQLite and the corresponding receiver registry. Run bounded registration, authenticated delivery and stream checks separately.

### Added

- Workspace-scoped authenticated SSE with opaque evidence-bound resume cursors, bounded queues, catch-up, and explicit resynchronization.
- Evidence-backed Operations view for ingestion health, live delivery, source freshness, incidents, endpoints, and detection activity.
- Strict schema-1 reader for the low-privilege Rust endpoint spool and an original synthetic fixture.
- Rust endpoint state, bounded complete-record spool, process lifecycle polling, opt-in file integrity hashes, health, and clean foreground shutdown.
- Offline provider catalog and privacy/capability/provider/region/budget routing cores with independent concurrency and malformed-input tests.
- Machine-readable G01–G25 release register and a fail-closed checker for missing, stale, contradictory, or unsafe evidence.
- Public architecture, privacy, threat model, platform, AI, upgrade, troubleshooting, limitations, and roadmap documents.

### Changed

- Ingestion health reads one consistent SQLite snapshot and distinguishes unavailable source measurements from zero.
- Release source packaging includes reviewed Rust endpoint sources while excluding build targets and runtime state.

### Security

- Live cursors bind a row position to the digest of stored evidence to detect position reuse after restore or rebuild.
- Browser live delivery clears workspace state after access denial and never places bearer tokens in URLs.
- Team reauthorizes each queued live envelope and each completed JSON result at the disclosure boundary, dropping buffered GET and POST evidence after a grant is revoked.
- Local-only routing treats the declared privacy boundary as authoritative, regardless of a route's display kind.

### Known limitations

- Device enrollment, authenticated remote transport, TLS receiver, provider execution, full Russian localization, current cross-platform rehearsal, and required release gates remain incomplete. See [known limitations](docs/KNOWN_LIMITATIONS.md).
