# Threat model

Status: development preview, reviewed 2026-12-18. This model covers the Lite server, Team case state, browser client, local file import/follow, Rust endpoint spool, optional local inference, provider routing core, and release artifacts in this source tree. It does not certify a public network deployment.

## Security objectives

1. Evidence from one workspace is never disclosed to another workspace or an unauthorized actor.
2. Accepted evidence, deduplication state, source checkpoint, and live position do not silently disagree.
3. A client cannot select a workspace, source identity, or provider route outside server-owned policy.
4. Local-only or restricted data never leaves its permitted privacy boundary, including through fallback.
5. Untrusted logs, rules, model output, archive members, and configuration remain data; none becomes shell, SQL, arbitrary network, or plugin execution.
6. Destructive or external state changes require an exact, current, single-use operator decision.
7. Release evidence is attributable to an exact source revision and candidate; missing evidence cannot be presented as PASS.

## Assets

- Raw and normalized telemetry, evidence identifiers, file checkpoints, cases, notes, labels, rule revisions, and regression bundles.
- Workspace membership, bearer tokens, Team grants, audit history, retention approvals, and backup material.
- Endpoint device state, sequence, bounded spool, file hashes, and process identities.
- Provider profiles, credential references, route policy, privacy classification, budgets, model/catalog metadata, and run history.
- Source code, dependencies, build inputs, candidate archives, checksums, gate evidence, and signing material if added later.

## Actors and assumptions

- A local operator controls the OS account in Lite. OS administrators and database owners are inside the host trust boundary and can alter local state.
- Team users are authenticated by an explicit local policy and PostgreSQL grants. The database owner remains trusted and can alter audit data.
- A collector runs only on an owned, authorized host. Its current spool is local evidence, not cryptographic device authentication.
- Logs, imported archives, model responses, connector metadata, and browser input may be malicious.
- The network, reverse proxies, remote model services, package mirrors, and downloaded artifacts are untrusted until explicitly authenticated and verified.

## Trust boundaries and flows

```text
owned host process/files
        |
        | low-privilege observation; private bounded spool
        v
Rust endpoint ----> local file reader/import transaction ----> SQLite evidence
                                                               |       |
                                                scoped query --+       +-- persisted live cursor
                                                               |                 |
                                                               v                 v
                                                         browser/API <------ authenticated SSE
                                                               |
                                           reviewed case/rule/test/export

Team browser/API ---- local access policy ---- PostgreSQL grants/case state
        |                                          |
        +------------- workspace checks -----------+

case-scoped request ---- privacy/capability/budget policy ---- selected provider route
                                                              (explicit configuration)
```

The browser-to-server boundary is loopback-only by default. The optional [Fleet receiver](endpoint-install.md) accepts enrolled devices over mutual TLS. Operators manage network access and the trust material separately.

## Threats, controls, and residual risk

| Threat | Current controls | Residual risk / required proof |
| --- | --- | --- |
| Cross-workspace disclosure | Explicit `X-Workspace`, scoped store queries, role checks, Team grant reconciliation, workspace in every live subscription, reauthorization before polls and queued events | Candidate-wide search, graph, export, cache, background work, and revocation-under-stream proof remains G06 |
| Forged or replayed endpoint evidence | Strict schema-1 decoder, server-owned workspace/source, canonical device/sequence ID, conflict instead of overwrite, private 0700/0600 state, bounded complete-record spool | Local file aliases cannot establish ownership. Fleet uses single-use grants, mutual TLS, rotation and revocation. Operators must reconcile revocations after restore. |
| Silent loss or checkpoint drift | Bounded reader, line limits, explicit prefix/reset errors, transactional SQLite event/checkpoint commit, acknowledgement only after import commit | File generation policy, disk-full and power-loss matrix, two concurrent importers, and sequence-gap health remain incomplete |
| Live replay gap or row reuse | Ordered workspace row position plus SHA-256 of stored evidence, catch-up before polling, bounded queues, stale-cursor 409, no token in URL | Cursor is database-snapshot-specific; expiry/retention and high-rate slow-reader behavior need measurement |
| Access revoked after subscription | Authorization before subscription, each poll, and each queued event; browser clears live workspace state on denial | Independent Team revocation while producing events and browser cache/drawer audit remains a gate |
| Malicious log or rule content becomes code | JSON/YAML decoding, strict fields, bounded query objects, escaped React rendering, no arbitrary shell/SQL/model tools | Native parser workers lack a complete OS sandbox; unknown artifacts require an isolated host |
| Provider privacy bypass or hidden fallback | Boundary is authoritative over route kind; data-class, exact provider/region, capability, explicit alternative, availability, and atomic budget gates; local-only denies private-network and cloud routes | See the [provider matrix](AI_MATRIX.md) for the scope of local and synthetic checks. A remote provider may forward data under its own policy. |
| Budget race or billable retry | Fixed-point cost, overflow rejection, mutex-protected reservations, commit/release, no automatic inference in catalog | Unknown cost can be allowed explicitly; provider usage reconciliation and billable partial-generation policy remain incomplete |
| Prompt injection or unsupported AI claim | Existing AI path is optional, case-scoped, deterministic, citation checked, and has no arbitrary tool execution | General analyst planner, conflicting-evidence evaluation, streaming JSON validation, and provider isolation are not complete |
| Archive traversal or evidence substitution | Portable bundles reject unsafe paths and inconsistent manifests; release register rejects unsafe/symlink/missing evidence paths; source package allowlist excludes runtime data and Git history | Checksums are not signatures; exact candidate contents and nested archive scan must be rehearsed after every change |
| Credential disclosure | Secrets are ignored, bearer tokens stay out of URLs, Team launch files use restricted modes, source package uses reviewed extensions/fixtures | No OS key-store integration for provider secrets; SECURITY reporting channel requires owner confirmation |
| Audit tampering | Successful mutations and selected reads are journaled; Team grant/retention changes are transactional; reconciliation is read-only | OS/database owners can alter records; independently held verification material is not implemented |
| Denial of service | Request/body/file/row/line limits, bounded SSE buffers, finite reconnect/health refresh, catalog and gate file size limits | The [Team load trials](team-load.md) cover bounded workloads on one host. Sustained load across a distributed fleet remains unverified. |

## High-impact failure policy

Data loss, wrong-workspace visibility, non-consensual egress, credential disclosure, unauthorized action, or broken recovery is a release blocker. The affected gate remains FAIL or BLOCKED until the original failure and the fix are reproduced independently. A passing unrelated test does not override it.

## Verification map

- Ingestion and live delivery: G04–G06.
- Investigation and portable regression: G07–G08.
- Recovery and Team authorization: G09 and G20.
- AI optionality, catalog, and routing: G10–G11 and G18–G19/G22.
- Browser, performance, and release hygiene: G12–G15.
- Connector, package, playbook, infrastructure, and extension scopes: G16–G17 and G21/G23–G25.

Run `make release-check` to reject unresolved or malformed release evidence. See [known limitations](KNOWN_LIMITATIONS.md), [security guidance](../SECURITY.md), and [the release checklist](release.md).
