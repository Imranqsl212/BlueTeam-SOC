# We run several services and share on-call duty

[Русский](team-services.ru.md) · [One VPS](one-site.md) · [Second node and restore](team-services-operations.md) · [Private gateway lab](protection-lab.md)

Use this **local candidate** for an isolated trial on one trusted Unix host.
The source launcher needs the [build tools](quickstart/README.md) and the
[Team PostgreSQL tools](team.md), including `pg_controldata`. Use a dedicated
unprivileged OS account. Anyone with access to that account can read every
role and both databases. The web UI stays on loopback. There is no shared
sign-in service or public management endpoint.

## 1. Start a new pair

From the candidate checkout, keep this shell open. The default private
root is `.data/team-services`. Choose a new, empty root. Never point it at
Lite, a previous Team deployment or a backup. For remote nodes choose a
private receiver **before** the first launch as described in the operator
guide. The default accepts only local devices.

```sh
umask 077 &&
make team-services
```

Open the printed loopback address, normally HTTP on `127.0.0.1:8126`. Use an
existing private tunnel with the same local port for a remote host. Open
`svc-ops` and unlock with the contents of
`.data/team-services/credentials/admin.token`. Keep tokens in private storage,
outside commands, URLs and messages. Use separate browser sessions.

| Workspace | Credentials under `credentials/` | Scope |
| --- | --- | --- |
| `svc-ops` | `admin.token`, `backup-admin.token` | Manage both production services and the other operator's grants. Both also have `fleet-main`. |
| `svc-ops` | `analyst.token`, `approver.token`, `viewer.token` | Investigate and edit cases, review as approver, or read evidence. |
| `svc-stage` | `stage-owner.token`, `stage-backup.token` | Administer a separate empty staging workspace. No production or device grants. |

The workspace is the read boundary. For unrelated customers use distinct
workspaces. The two production services here deliberately share one team.
No test records, collectors, AI or traffic changes start with the launcher.

## 2. Connect Shop and Orders

1. In **Services → Add Infrastructure** choose **Website · Nginx**,
   **Configured live reader**, then `shop · production · edge`. Choose
   **Review connection**. Name it **Shop**, add your team alias and enter
   `/api/orders` and `/api/login` on separate lines. Select the second
   application reader `api · store-api`. Enable correlation only if the
   trusted proxy replaces any incoming request ID with its own and the
   application receives that ID. Review permission and choose **Connect sources**.
2. Have an approved export process append [minimized JSONL](service-input.md)
   to `exports/shop-edge.jsonl` and `exports/shop-api.jsonl` under this root.
   Give the web server no access to the private directory. Use a normal
   permitted order read. Choose **Inspect record** to verify the source and
   time. With trusted IDs, one request appears once with two observations.
3. Repeat with **API · application**, `orders · production · api`, service
   **Orders**, route `/api/orders` and file `exports/orders-api.jsonl`.
   Check a fresh operation independently. A domain alone produces no records.
4. Under **Notifications** select **Medium and above** and **Send incident
   updates**. Choose **Preview route**. Inspect the matching rules and queue.
   **Save route**, then **Send test notification**. Compare the delivery ID
   with the local receiver. Only choose **Acknowledge** after a human checks
   the receipt. Repeat for Orders using `inbox-orders`.

```sh
bin/blue-inbox list -dir "$PWD/.data/team-services/inbox-shop" -all
```

On a new incident the analyst checks the matching evidence, chooses **Edit
case**, sets an owner and records the next step. **Show timeline** includes
decisions and delivery events. The viewer can read the saved note. Open
**Workspace handoff** for the current queue across both services. Keep
training counts separate when sharing the reviewed report. The
[optional local selector](team-services-operations.md#optional-local-case-selection)
can highlight one part of a case without receiving log entries. For a
rehearsal with temporary databases, synthetic records and a browser, run
`make verify-team-services`. It uses independent storage.

## 3. Stop and revoke

**Infrastructure → Pause reader** stops reading. **Resume** continues from
the saved position. **Revoke source → Confirm revocation** permanently retires
that ID and preserves evidence. Stop the upstream exporter separately. Revoke
a device in Fleet as well. A different administrator revokes a person's grant
in **Data → Team administration → Access** for each affected workspace.

From a second shell in the same checkout and with the same root, run

```sh
make team-services-stop
```

Closing the browser leaves the readers and local inboxes running. If the
supervisor loses the panel, database or an inbox, this deployment stops.
Preserve the export files and the complete stopped pair. Restart with the
original settings and verify the next receipt. Monitor host outages separately.

This profile does not modify traffic. In the [separate lab](protection-lab.md)
a permitted analyst proposes the change, then a different authorized approver
can apply it and choose **Roll back limit**. Check for restored observation,
a fresh successful login and a working second service.
