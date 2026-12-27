# Optional local API access policy

Lite serves IPv4 loopback. Keep the database, backups, policy and browser profile under a trusted OS account. The optional gate applies to HTTP requests under `/api/`. Static UI assets and `/health` remain available locally. The CLI and direct database access use OS file permissions. The management UI has no remote listener, TLS termination or identity provider. The optional [Fleet receiver](endpoint-install.md) has a separate TLS listener and device identities.

For [Team](team.md) this policy is mandatory. The Team launcher generates four local demo credentials in its owner-only directory. Every actor, including an admin, needs explicit workspaces and a matching PostgreSQL grant. Revocations are preserved on restart. Only a Team admin may [manage another account’s grant, view the new journals or confirm history cleanup](team.md#administer-a-workspace). The bound identity and workspace are checked again in the PostgreSQL transaction. The creation and append operations described below apply to Lite only. All roles may read Team decision history. Only analysts and admins may edit cases. The optional local model is available to the same roles as built-in case questions.

## Enable the gate

Prepare a private policy using existing, independently provisioned random 32-byte tokens. A token is represented by exactly 64 hexadecimal characters. Store **only the SHA-256 digest of the UTF-8 token text** in the policy. Hash all 64 characters exactly as presented, preserving case and omitting any newline or Bearer prefix. Keep plaintext out of tracked files, screenshots, command arguments, URLs and logs.

The UTF-8 JSON file contains a nonempty array of at most 1,024 accounts with at most 65,536 workspace assignments in total. Each object requires four fields and accepts an optional expiry. The entire file must fit within 1 MiB. Duplicate IDs, duplicate token digests, unknown fields and duplicate JSON keys are rejected.

| Field | Value |
| --- | --- |
| `id` | Unique actor ID. The name `local` is reserved for ungated access. |
| `role` | Exactly `viewer`, `analyst`, `approver` or `admin`. |
| `token_sha256` | The digest as 64 hexadecimal characters. |
| `workspaces` | Array of 1–256 distinct, case-sensitive workspace IDs. Only an admin may use `["*"]` as the entire list. |

An optional fifth field, `expires_at`, is an RFC 3339 timestamp with a UTC marker or numeric offset. For example, `2027-02-15T08:00:00Z` ends access at that instant. The server rechecks the deadline during active requests and terminates streams. Entries without this field remain valid until their policy is replaced or access is revoked. The generated demo credentials have no automatic expiry. Stop the service and replace them after the exercise.

Actor and workspace IDs start with an ASCII letter or digit and permit letters, digits, dots, underscores and hyphens up to 128 characters. The demo ID is `demo-third-export`. Admins with explicit lists can manage existing workspaces on their lists. Creating a workspace requires an admin with the wildcard list.

Use a regular file owned by the account running Lite with permissions `0400` or `0600`. Keep it outside the checkout in a private directory. Start the server explicitly with that file, replacing the path as needed.

```sh
bin/bluesoc serve -db .data/lite.db -access "$HOME/.config/blue-soc/access.json"
```

Open the printed loopback address, enter a permitted workspace ID and token, then select **Unlock**. The tab holds the token in memory. Select **Lock** or reload to clear it. To revoke access, remove that account or replace its digest and restart the server with the updated policy. The policy is loaded once at startup. Omitting `-access`, including via the ordinary `make demo` command, enables the original local mode with unrestricted API access. Avoid serving the same database simultaneously through an ungated instance.

## Permissions

Every protected request needs one `Authorization` header using the Bearer scheme and one `X-Workspace` header naming an allowed workspace. Cookies grant no permissions. The server still checks the local host, origin and JSON media type for changes. Missing or invalid authentication returns 401. Disallowed scope or operation returns 403.

| Role | Permitted actions in scope |
| --- | --- |
| Viewer | Read state, health, coverage, event search, original event detail, replay, the search library and Academy exercises. These reads include private telemetry and case notes. |
| Analyst | Viewer reads, case edits, saved searches and bookmarks, previews, regression creation and reruns, Academy responses, scoped questions, simulation inspection, preparation and cancellation. |
| Approver | Viewer reads, scoped questions and simulation inspection, approval, rejection, cancellation and simulation. The approver cannot prepare the proposal or modify case decisions. |
| Admin with explicit workspace IDs | Manage permitted workspaces and investigation modes, append to local imports, preview revisions, inspect and export case bundles, and download private handoff reports. |
| Admin with `["*"]` | All supported operations, including creation of new workspaces. |

### Rule impact and receipt checks

Only the current account can confirm one of its previously sent event frames. A workspace reader can inspect the record's delivery trace and report a browser read. Neither action modifies a case, approves an action or acknowledges an alert.

Viewers cannot read comparison archives. Analysts, approvers and administrators can inspect them in authorized workspaces. An analyst can check a draft. A Lite operator or administrator can check and, when eligible, confirm their own passing revision. A scoped Lite administrator can enable an observation filter for an existing service without creating a workspace. Copies and continuing Lite file switches require creation permission. A Team service filter needs an analyst and a distinct approved reviewer. A Team administrator can inspect results and cannot substitute for either role. See [rule impact](API.md#rule-impact).

### Workspace creation

`GET /api/v1/state` reports `can_create`. Under the access policy the server checks the following operations against the decoded request. A denied creation returns 403 and leaves the workspace count unchanged.

| Endpoint | Requires wildcard admin | Allowed to a scoped admin |
| --- | --- | --- |
| `POST /api/v1/imports` | New import with `append` omitted or false | `append: true` for an existing permitted local import |
| `POST /api/v1/revisions` | `activate: true` to copy a workspace with a new rule or grouping interval | Preview without activation |
| `POST /api/v1/rule-impact/{id}/activate` | Replay as a new Lite copy or switch a continuing Lite file | Enable a passing filter on a permitted existing Lite service |
| `POST /api/v1/bundles/open` | Any reopen into a fresh workspace | Use `POST /api/v1/bundles/inspect` to inspect, or `POST /api/v1/bundles/preview` to export a permitted saved test |

Roles apply to the API even if a restricted control remains visible. Simulations stay local. The audit table attributes committed changes and selected event and case reads to the actor. Access denials and other reads are outside that audit trail. The policy does not provide per-user data separation inside a shared workspace.

## Verification

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./internal/access
```

Seven local tests exercised private-file validation, ambiguous configuration, invalid credentials, workspace scope, route permissions, simulation operations and committed audit attribution. Integration tests used temporary databases and in-process handlers with synthetic records. They verified creation routes, a scoped append retry, an allowed export and the creation flag. No external service or live credential was used.
