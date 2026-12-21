# Security and data handling

## Reporting a concern

**Keep security reports private.** Do not post sensitive details in issues, pull requests, discussions, comments or attachments.

1. Open [Imranqsl212/BlueTeam-SOC](https://github.com/Imranqsl212/BlueTeam-SOC) on GitHub. Under **Security**, use **Report a vulnerability** if the repository offers it. Check that the report is private before sending it.
2. If that option is missing, use an independently verified private contact for the operator or maintainer. If you have none, keep the details offline until the owner confirms a channel.

This preview has no confirmed monitored mailbox, response deadline or supported security-update window.

Prepare a minimal synthetic reproduction, version or commit, affected component, OS and architecture, expected boundary and observed result. Describe the impact without sending working credentials, customer records, host identifiers, private URLs, databases, grant files or screenshots of evidence. If a real credential was exposed, notify its operator privately and arrange revocation or replacement.

## Local access and workspace boundaries

- **Lite.** Use a trusted OS account. The default local API trusts callers that can reach the loopback service. Keep the console on loopback and avoid shared hosts, port forwarding and reverse proxies. The optional [access policy](docs/access.md) checks bearer credentials, roles and workspaces under `/api/`. Static UI assets and the health check remain local and ungated. The browser holds the bearer token in memory. Lock or reload the tab to clear it.
- **Credential lifetime.** An access entry may set `expires_at` with an explicit time zone. Without an expiry, the credential remains valid until access changes. Replace the digest in the private startup policy and restart every instance to rotate it. Do not put bearer tokens in query strings or command arguments.
- **Team.** A matching startup policy and PostgreSQL membership are required. Revoking workspace membership does not erase previously viewed or exported data. The disposable [Team lab](docs/team.md) uses a private Unix socket with local trust. Processes running under the same OS account can access the lab credentials. Treat that account as privileged.
- **Local files.** CLI commands and direct database access use OS permissions. API roles do not protect files against their owners. Viewers can read original evidence within their authorized workspaces. Keep different trust domains separate. Treat imported data, notes, rules and files as untrusted. Optional native parsers have resource limits but lack a complete OS sandbox. Never open an unknown database in a working installation.

## Device enrollment and collection

The optional Fleet receiver has its own TLS listener. Use an authorized private interface, verify the advertised name and certificate trust, and keep the console private. Compare the installer hash with an independently trusted value. These local archives are unsigned. A checksum shipped alongside an archive does not identify its publisher.

A one-use grant carries a secret and the receiver trust anchor. Transfer it privately with the [setup instructions](docs/endpoint-install.md). Device authentication uses mutual TLS after enrollment. Protect the grant, device key, server registry, certificate authority and local queue. A connection check contacts the receiver. Verification by an enrolled agent can also deliver queued records. A dry run explains the local selection without starting collection.

Review what the [selected profile](docs/PLATFORMS.md) discloses. Process names, file paths and digests, network peers and log-derived fields may be sensitive. A single PID selection leaves independent system metrics and any explicitly selected network source outside that limit. A confirmed local pause blocks collection and delivery. Revoke the identity in Fleet to block future delivery. Revocation cannot remove existing copies and can strand pending records.

## Models and actions

Model use is optional. The built-in investigation works without a provider. Case analysis can send bounded case-derived labels to an explicitly configured local service. A local proxy can forward requests elsewhere. Verify the service and its own retention settings. The supported optional CLI adapter uses a pinned executable. Treat that executable and its service as trusted dependencies.

External catalog queries and synthetic evaluations require explicit approval by an administrator or the unscoped local operator. An approved request can reach a remote provider and incur charges. In-process budget counters reset at restart. Keep provider credentials in private server-side files and review the [AI connection limits](docs/ai-integrations.md). A model response grants no authority to run actions. Response proposals and approvals remain local simulations.

## Retention and recovery

Lite stores original records, normalized fields, decisions, notes, tests, searches, training results and simulation history. Team also keeps shared state in PostgreSQL. The application and backup tools do not encrypt these files. Protect staging directories and backups. Keep the stopped Fleet registry and its corresponding evidence together. Test [Lite recovery](docs/restore.md) or [Team recovery](docs/team-recovery.md) on a fresh copy first.

Audit records cover writes and selected sensitive operations. They can contain identities, timestamps and reasons. Database owners can alter them. A [workspace purge](docs/retention.md) leaves backups, downloads, audit records, other copies and possible storage remnants. Team history has [separate retention limits](docs/team-retention.md).

A private handoff contains names, notes and timeline details. A private hunt contains exact queries. A [sanitized regression bundle](internal/bundle/README.md) can still reveal timestamps, labels, rules and executable names. Review every field before sharing any artifact.
