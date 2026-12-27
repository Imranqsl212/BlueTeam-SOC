# Team Services operator guide

[Русский](team-services-operations.ru.md) · [On-call quickstart](team-services.md) · [Device kit](service-input-agent.md) · [Fleet mapping](service-input-fleet.md)

## Pick the installation boundary

Use the candidate source tree on a single trusted host. Keep all services,
database clients and copiers under one unprivileged OS identity. The private
directory relies on that identity and mode 0700. Local PostgreSQL trusts its
private Unix socket and has no TCP listener. Both inboxes rely on exclusive
use of the local machine and their assigned loopback ports. They do not send
email or use a hosted chat. Anyone with OS access to the installation can
read the startup policy, initial tokens, registry and evidence.

The default root is `.data/team-services`. To use a different one, set
`BLUE_TEAM_SERVICES_ROOT` to a new, short absolute path under a private parent.
Keep that setting in **every** terminal, including maintenance and stop commands.

| Setting | Default | Meaning |
| --- | --- | --- |
| `TEAM_PORT` | `8126` | Loopback console. Use `0` for an automatically assigned port. |
| `BLUE_TEAM_SERVICES_FLEET` | `127.0.0.1:9544` | IPv4 receiver and certificate host for the indexed device registry. |
| `BLUE_TEAM_SERVICES_INBOXES` | `18545,18546` | Two distinct loopback ports in Shop, Orders order. |
| `BLUE_TEAM_SERVICES_APPROVAL` | Unset | Absolute path to an independent access checkpoint for a restored set's first start only. |

For an authorized remote node select a stable private IPv4 address owned by
the server in the Fleet setting before setup. Only loopback and RFC 1918
addresses are accepted. Keep the receiver on an existing private network.
Do not expose the console, assign a public device interface or put credentials
in command arguments. Repeat the identical Fleet endpoint and inbox ports on
every start. The launcher has no implicit enrollment or default device worker.

Always use the same checkout for `make team-services` and
`make team-services-stop`. If a child dies, check the terminal for the first
error. Keep the entire stopped set together. Do not delete a lock or a
`postmaster.pid` to force startup. After an interrupted operation verify that
all paired processes and copy operations have stopped before considering
removal of an abandoned, empty `.team-services-busy` directory. A partially
initialized installation needs recovery or a fresh empty root. Do not mix
components from separate attempts.

## Optional local case selection

The ordinary launcher works without a model. To offer one optional selection
in `svc-ops`, stop Team Services first. Use a trusted, already installed
Ollama and `qwen2.5-coder:1.5b`. On a machine where you have permission to use
that model, run this foreground command in a separate terminal.

```sh
BLUE_FLEET_LAB=1 make local-model
```

This uses the project supervisor's isolated evaluation mode. It checks the
manifest and copies only the specified model to disposable storage. It does
not download weights or reuse a listener on port 18434. Allow disk space for
the copy. Keep the model process private to this exercise. In the original
shell, with the same root and ports, start the optional profile.

```sh
make team-services-model
```

As an analyst, open a Shop incident, expand **Case summary and evidence links**
and check the cited records. Select a question. Only **Ask local model** sends
the fixed question key and numbered finding categories to the local process.
**Cancel model request** stops waiting. Check any highlighted section against
the evidence. A model cannot write a claim, assign a case or change traffic.
There is no model selection for viewers, staging or the Fleet workspace. The
general AI tools stay disabled. A selection can fail. Continue with the
built-in facts and unknowns. A changed case requires a fresh review.

To rehearse the same steps on an independent, temporary installation while
the local supervisor is running, use the following command. It checks four
selections via the API, one in a browser and a model-free restart.

```sh
make verify-team-services-model
```

Stop the pair and the project-owned model from this checkout. The supervisor
removes the evaluation copy. Return to `make team-services` for ordinary use.

```sh
make team-services-stop
BLUE_FLEET_LAB=1 make model-stop
```

## Bring two nodes into Shop

1. Start the [private pair](team-services.md) with the chosen settings.
   Sign into `fleet-main` with an active administrator. In **Fleet → Add server**
   select Linux and the CPU of each approved system. Use separate Minimal
   grants, directories and device aliases `site-a` and `site-b`. Follow the
   [node instructions](service-input-agent.md) through enrollment and
   verification. Keep the two workers stopped. Check the exact device IDs.
   An authorized Custom export follows the [separate selection](service-input-fleet.md).
   Standard and Advanced do not project into service readers.
2. Stop the pair. Append these two **example** entries to the existing
   `inputs` array in `service-inputs.json`. Keep the three original file readers,
   workspaces and receivers. Use both verified device IDs in place of the
   synthetic values and an active administrator with both memberships.
   Keep the file mode 0600 in the private root.

```json
[
  {"workspace":"svc-ops","service":"shop","environment":"production","source":"node-a","format":"linux","resource":"site-a","fleet":{"workspace":"fleet-main","admin":"admin","device_id":"00112233445566778899aabbccddeeff"}},
  {"workspace":"svc-ops","service":"shop","environment":"production","source":"node-b","format":"linux","resource":"site-b","fleet":{"workspace":"fleet-main","admin":"admin","device_id":"ffeeddccbbaa99887766554433221100"}}
]
```

3. Start the same Team pair. As a service admin in `svc-ops` choose
   **Add Infrastructure → Linux server → Configured live reader**. Register
   each alias under Shop. After an interrupted setup check which source
   already exists. Only new receipts after registration are eligible.
4. Approve and start each worker separately. Compare a fresh
   `endpoint_health` under each exact Fleet device with a fresh `heartbeat`
   under that service source and alias. The two stores use different IDs.
   A Minimal heartbeat establishes recent node contact. It cannot tell you
   whether a customer can place an order.
5. In an isolated trial pause only B. A should continue while B becomes overdue.
   Resume, review and explicitly start B. Both the observation and receipt
   must be current within the 30-second heartbeat window. A stale backlog
   alone will not restore visibility.

The owner of a single VPS should keep the original Lite installation and
its tested backup intact. Finish authorized pending deliveries to the original
receiver, pause and inspect each queue before retiring the old readers.
Leave an unconfirmed or no-longer-authorized queue paused. Create fresh
grants, exports and device state for Team. Do not copy a Lite spool into Team.
Record the cutover time. Existing Lite history remains in the old installation.

## Transfer responsibility

Initial memberships seed only once. Policy changes do not grant database
access. Use **Data → Team administration → Access** as a different authorized
administrator in each affected workspace. Keep the second administrator
available. A new token for an unchanged actor and unchanged grants does not
transfer responsibility. Expiry alone is insufficient for a background
reader that uses the named actor's stored memberships.

For a planned handoff pause both senders after confirming all authorized
deliveries and final cursors. Revoke the departing actor's grants in
`fleet-main` and `svc-ops`. Record a non-sensitive reason and check both audit
journals. A transfer holding both grant locks may finish. The next attempt on
the unchanged binding reports `fleet_access_denied`. Reinstating the same actor
and binding can resume at the saved cursor.

To change the actor, retire the previous readers, stop the processes, update
the [startup policy](access.md) on every instance and use new source IDs such
as `node-a-2` and `node-b-2` with the successor in `fleet.admin`. Reusing an ID
under a changed binding produces `fleet_source_changed`. A missing policy actor
can prevent startup. Retired IDs still count toward the 32 registrations per
service. Recheck both memberships on the primary, register new readers and
verify two fresh deliveries. Receipts between the previous cursor and the
new registrations remain in Fleet only. Document that gap. Revoke device
enrollment independently when retiring a machine.

## Copy and recover the stopped set

The general [Team snapshot utility](team-recovery.md) refuses a live journal.
This procedure is limited to the dedicated Team Services layout and trusted
compatible PostgreSQL binaries on the same platform. It copies PostgreSQL
data files, SQLite, Fleet identities and registry, policies, credentials,
exports and both inboxes. Keep device-side keys and queues separately
protected. The backup is private, unencrypted and unsigned. Keep it offline.
The manifest detects accidental changes when its checksum is held separately.

1. Stop all writers, external exporters and device sends. Run
   `make team-services-stop`. Verify that no operator, database or maintenance
   process is using the set. Prepare a separate private parent `$vault` and a
   private recovery parent `$trial` and a separate trusted directory `$trusted`
   with room for complete copies and at least
   512 MiB to spare. Use new absolute destinations. In a fresh shell with the
   original settings, capture the current approval from the **authoritative
   stopped original** after reviewing its grants, policy and device revocations.

```sh
test -n "$vault" && test -n "$trusted" &&
umask 077 &&
set -C &&
make -s team-services-checkpoint > "$trusted/current.approval" &&
test "$(wc -c < "$trusted/current.approval")" -eq 65 &&
node ops/team/services-copy.mjs backup "$vault/point-01"
```

2. Retain the printed `manifest_sha256` independently. Keep the access
   checkpoint separate from the backup. Refresh that
   reference whenever grants, policy or receiver state change. If its
   freshness is uncertain, keep the target offline. Do not derive approval
   from the copy being reviewed.
3. Use a clean private target, exactly the recorded checksum, the same
   receiver settings and a compatible PostgreSQL release. Keep the original
   stopped. Require a successful restore and `review_required`. Restore starts
   no services. An incomplete output is unusable. Keep the markers intact.
   Choose an isolated host for a rehearsal. Do not route devices to two copies.

```sh
test -n "$vault" && test -n "$trial" && test -n "$trusted" &&
node ops/team/services-copy.mjs restore "$vault/point-01" "$trial/recovered" "$manifest_sha256" &&
export BLUE_TEAM_SERVICES_ROOT="$trial/recovered" &&
BLUE_TEAM_SERVICES_APPROVAL="$trusted/current.approval" make team-services
```

4. Check the reported version, grants, device revocations, case notes,
   evidence, channel acknowledgements and queues before resuming work.
   File identity changes on a copy. For each changed export inspect its content
   and alias. Only then select **Infrastructure → Review rotation → Confirm
   and read from start**. Existing event IDs are checked for duplicates.
   If notifications were enabled, verify each reader's visibility incident
   and recovery separately from earlier cases. Compare the next fresh receipt.
5. Stop the recovered pair using the recovered root. Future starts omit the
   approval setting. Failed review leaves the copy locked. Do not reuse the
   old database or registry with the new projection. Keep only one active primary.

`make verify-team-services` runs the isolated launcher, browser, changed-file,
grant and restore exercises. The focused Go test `TestServiceFleetTeamHandoff`
uses two synthetic senders over local mutual TLS with a temporary PostgreSQL
database in `make verify-team`. Separate Linux kit tests exercise the real
agent and collector. A live remote company deployment and power-loss recovery
need a separate approved trial.
