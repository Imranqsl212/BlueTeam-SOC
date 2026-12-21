# Changelog

All notable changes are recorded here. Blue SOC follows [the version policy](VERSIONING.md). Dates and release identifiers are added only when an owner approves a release.

## Unreleased

See the [0.2.0 preview notes](docs/RELEASE_NOTES.md) for the upgrade path and platform limits.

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
