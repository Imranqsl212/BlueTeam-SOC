# Run one site with Blue SOC Lite on a Linux VPS

[Русский](service-vps.ru.md)

Use this local, unsigned v0.2.0-rc.3 kit on an authorized, single-owner
Linux VPS. It includes Lite with the web client, a service manager and an
optional systemd user unit. The VPS needs GNU tar, gzip and coreutils.
No compiler, Docker, Node.js, root account or external service is required.
The UI listens on IPv4 loopback. Keep it private. The recommended session
uses your existing private administration channel with a local port forward
to the **same** port on `127.0.0.1`. Never expose that port publicly.

The standard profile offers three append-only JSONL readers. Register
only the sources you authorize. An optional local application check needs
a separate binding and confirmation.
For automatic health reports from this VPS, choose the optional local
Fleet profile **during initialization** and install the separate Linux
node kit. This manager never installs a collector, changes traffic or
enables remote login. For multiple machines use a separately managed
private Fleet receiver.

## Install and review

Keep the kit and the private data directory separate. Use an ordinary
account with its own local home and filesystem locking. Verify the archive
digest against a trusted copy supplied separately. Its adjacent checksum
detects corruption. It cannot authenticate the supplier.

Run these commands from the verified archive directory. Stop on any error.
On x64 replace `linux-arm64` with `linux-amd64`.
Use a new directory for a new installation.
Check free space for the extracted kit, a private temporary directory,
incoming exports, evidence and at least one backup. Service ingestion
preserves a 512 MiB free-space reserve in addition to writing room.

```sh
umask 077 &&
archive=blue-soc-vps-linux-arm64.tar.gz &&
sha256sum -c "$archive.sha256" &&
mkdir -m 700 "$HOME/bluesoc-vps" &&
tar -xzf "$archive" --strip-components=1 -C "$HOME/bluesoc-vps" &&
cd "$HOME/bluesoc-vps" &&
sha256sum -c SHA256SUMS &&
site="$HOME/bluesoc-data"
```

Choose **one** initialization below. The standard profile uses only files.

```sh
./bluesoc-vps init "$site" &&
./bluesoc-vps review "$site"
```

For the **local agent** on a new site, choose this initialization instead.

```sh
./bluesoc-vps init "$site" --local-agent 18443 &&
./bluesoc-vps review "$site"
```

`init` creates a private profile, its owner policy and three empty exports.
It starts nothing and does not create the database. Add `--port 8124` to
`init` to select another available port before setup. The default is 8123.
Keep the receiver port fixed and distinct from the panel and any optional
inbox. The standard profile never opens this second port.

Transfer the new 64-character secret in `owner.token` inside the private
data directory directly to your secret manager. Use the value without a
trailing newline. Keep it out of shell commands, URLs, chat and screenshots.
After successfully unlocking the workspace and confirming the saved copy,
remove only the transfer file `owner.token`. Keep the separate `access.json`
policy, which stores the SHA-256 digest of the token text. Removing the
transfer file does not revoke access.

Review the displayed scope and exact files. Approving a start authorizes
local storage and independent background processing for already registered
live sources. Replace `REVIEWED_DIGEST` below with the non-secret approval
digest printed by `review`, only if you agree.

```sh
approval=REVIEWED_DIGEST &&
./bluesoc-vps start "$site" --approve "$approval" &&
./bluesoc-vps status "$site"
```

Append `/#services?workspace=svc-site` to the reported loopback origin.
Check **Workspace ID** and unlock **svc-site** with the owner token. Static assets and process health are accessible locally.
The API requires the owner credential. The ordinary profile grants access
only to this workspace. Choosing a local agent additionally grants this
owner administrative access to **fleet-site**. The private data directory
contains the full SQLite database.
Protect it, the source exports and all backups as confidential data.

## Connect the first source

If you plan to connect **both Nginx and the application**, first compare
two approved, finished samples offline. Use private files in a separate
directory, outside `inputs`. For practice, save the first two example
lines below separately as `nginx.jsonl` and `app.jsonl`, each with a final
newline. Set `sample` to their private directory. Review up to 500 lines
and 1 MiB per file. Repeat `-route` for each approved template.

```sh
sample="$HOME/blue-pair-sample" &&
./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders
```

Read `next_check.guidance`. By default the example IDs are ignored.
Only for the synthetic pair or after verifying that the gateway replaces
client IDs and is the application's sole ingress, repeat with trust on.

```sh
./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders -trust-gateway
```

The example should show one `paired_requests` match. The review neither
enables a live source nor changes trust settings.

Open **Add Infrastructure**. Create service **site** in **production** with
your display name and reviewed routes. Use a literal route such as
`/api/orders`. Select a **live** source and the matching configured entry.
Choose only the sources for which you have an approved exporter.

| Format | Source | Resource | Private destination |
| --- | --- | --- | --- |
| Nginx | `edge` | `edge-vps` | `inputs/nginx.jsonl` |
| Application | `backend` | `app-vps` | `inputs/app.jsonl` |
| Linux | `node` | `linux-vps` | `inputs/linux.jsonl` |

Paths are relative to the private data directory. Keep them mode 600.
Arrange an approved export running under this account. Each source has
its own file. Append one UTF-8 object per line, including a final newline.
Use synchronized clocks, stable event IDs and fresh timestamps with zones.
Never copy complete access or system logs. Exclude query strings, headers,
client addresses, arguments, usernames and secrets **before writing**.
Do not grant the web server access to the private data directory.

Here are input shapes for a disposable exercise. Do not insert sample data
in a working site. Nginx reports seconds and the application reports
milliseconds. Trust request IDs only if the proxy generates them, replaces
the inbound header and is the application's sole ingress.

```jsonl
{"ts":"2026-03-10T11:00:00Z","id":"edge-1","method":"GET","route":"/api/orders","status":200,"request_time":0.025,"request_id":"00112233445566778899aabbccddeeff"}
{"ts":"2026-03-10T10:59:59.995Z","id":"app-1","method":"GET","route":"/api/orders","status":200,"latency_ms":20,"request_id":"00112233445566778899aabbccddeeff"}
{"ts":"2026-03-10T11:00:00Z","id":"node-1","kind":"heartbeat"}
```

Confirm the first fresh record with this site, source and resource in
**Log Explorer**. Compare its occurrence and receipt times. A Linux source needs
regular heartbeats. An isolated service or process change cannot establish
that the reader is still healthy. A paired request shows both observations
and counts once. A running panel cannot establish website availability.

For an optional separate local duty inbox, choose `--inbox` at initialization.
See `docs/service-inbox.md` in the project or `README.md` in the separate
inbox kit for installation and local testing.
Configure the separately verified listener for workspace `svc-site`, service
`site`, receiver `duty` and loopback port 19120. Review the local recipient
in **Notifications** before enabling delivery and confirming a test in that
inbox. With the manual `bluesoc-vps` procedure you start this inbox
separately. The managed `one-site.sh` procedure starts both user services.
Neither procedure sends external messages.

## Import an approved snapshot

For a one-time import, keep the source outside `inputs`. Prepare the file
on the machine that already holds it. For example, select one Cloudflare
zone and host for this service. Save an approved `firewall_events` JSONL
copy in `$HOME/blue-export` (directory mode 0700, file mode 0600). Run this
from the kit directory. The first command writes nothing.

```sh
./bluesoc-lite prepare-export -format cloudflare -file "$HOME/blue-export/firewall.jsonl"
```

Check `rows`, `edge_actions` and `repeated_rows`. To approve this input,
replace `REVIEW_SHA256` with `review_sha256` from the result. Choose a new
output name if `ready.jsonl` already exists.

```sh
./bluesoc-lite prepare-export -format cloudflare -file "$HOME/blue-export/firewall.jsonl" -out "$HOME/blue-export/ready.jsonl" -confirm REVIEW_SHA256
```

Review the private output. Open **Add Infrastructure**, select this
service and **Cloudflare Logpush export**, then import only `ready.jsonl`.
One provider decision can be part of a longer chain for the same request.
This command never starts a live reader or contacts the provider.
Docker and CloudTrail snapshots use the same review process with
`-format docker` or `-format cloudtrail`. Their container IDs and event
UUIDs remain visible in the prepared file. See `./bluesoc-lite prepare-export -h`
for input limits.

## Optional local application check

Use this for an application you control **on the same VPS**. Prepare a
read-only `GET /healthz` on IPv4 loopback. It must need no credentials and
have no side effects. On success, return HTTP 200 or 204 with exactly one
`X-Blue-SOC-Service: svc-site/site/production` header. Return the same
label with 503 during maintenance. The label is public within this setup.

Choose a dedicated application port from 1024 through 65535. Keep it
separate from the panel, Fleet, inbox and administration services.
Replace 8211 with that port. In detached mode, run the following from
the kit directory. For a user unit, stop it first.

```sh
./bluesoc-vps stop "$site" &&
./bluesoc-vps bind-check "$site" readiness --port 8211 &&
./bluesoc-vps review "$site"
```

Check the source ID, port and expected label. Only if you agree,
substitute the new approval digest. For a user unit, update its approval
and start that unit instead of running a second manager.

```sh
approval=REVIEWED_CHECK_DIGEST &&
./bluesoc-vps start "$site" --approve "$approval" &&
./bluesoc-vps diagnose "$site"
```

Open **Services → Add Infrastructure → Local application check** for
`site`. Select `readiness` on `app-vps`. Confirm permission for periodic
checks and for storing these observations. A newly configured endpoint
receives no checks before owner registration. If the same binding was
already approved and active, checks resume on startup without a browser
prompt. The checker allows two seconds per request and waits 30 seconds
after completion.

For API clients with the same owner authorization, the equivalent body
for `POST /api/v1/services/site/sources` in workspace `svc-site` is below.
Use **one** registration method. The address stays in the private operator
file.

```json
{"id":"readiness","mode":"live","format":"availability","resource":"app-vps","trusted_request_id":false,"confirm_local_check":true}
```

Verify the result and last successful time. Blue SOC retains IDs, scope,
times, outcome, HTTP code and latency. It discards headers and bodies.
This check does not measure public uptime, establish log coverage or add
to your traffic chart. See `docs/service-availability.md` in the project.

Pause or revoke the source in **Infrastructure**. To retire it, revoke
first, then remove the endpoint locally. Review the new scope before
restarting. A changed port needs a new source ID and fresh permission.

```sh
./bluesoc-vps stop "$site" &&
./bluesoc-vps unbind-check "$site" readiness &&
./bluesoc-vps review "$site"
```

Unbinding alone leaves stored permission and historical evidence intact.
Prior results cannot confirm current readiness. Neither backup command
copies the endpoint selection. Restore into a profile with no check bound.
Recheck the authorized application and earlier permissions before binding
again, especially when the backup held an active source.

## Optional local Linux agent

If the first start reports an unavailable port, check both ports with
`./bluesoc-vps review "$site"`. Wait until they are free and repeat
`./bluesoc-vps start "$site" --approve "$approval"` after confirming the
approved scope. Do not stop an unrelated service. The check is temporary.
If a port was taken later and the database exists without receiver state,
keep that directory intact. Restore a verified pair elsewhere or use a new
directory for a new installation. Never supply an unrelated registry.

Use a new profile initialized with `--local-agent 18443`. Start the panel
after reviewing its additional scope. Keep both listeners on loopback.
The local receiver uses HTTPS at `127.0.0.1:18443` on the VPS. Do not
forward that port to a remote server. The management port still uses HTTP
on loopback. The panel cannot start or stop collection through Fleet.

1. Install the separately verified **node** archive for the same Linux
   architecture into `$HOME/bluesoc-node` with its own guide. This also
   requires GNU coreutils and util-linux. Stop before starting the agent.
2. Open **fleet-site**, then **Fleet → Add server**. Select Linux, the
   matching architecture, a distinct alias and **Minimal**. Check the
   loopback address and alias before transferring the single-use grant
   privately to the VPS. Use the node guide for `check`, `enroll` and
   `verify`. These send a registration and a connection test. Remove the
   spent grant. No background collection is running yet.
3. Confirm the connection in Fleet. Stop the panel. Pipe the non-secret
   status of the idle agent to the manager. Use a new source ID. The
   manager verifies the enrollment against this site's private registry.

```sh
node="$HOME/bluesoc-node" &&
site="$HOME/bluesoc-data" &&
cd "$HOME/bluesoc-vps" &&
./bluesoc-vps stop "$site" &&
"$node/tools/bluesoc-agent" status -state "$node/device" |
  ./bluesoc-vps bind-agent "$site" linux-health &&
./bluesoc-vps review "$site"
```

Confirm the alias, device suffix, source, profiles and ports. Enter the
new approval digest only after review.

```sh
approval=REVIEWED_AGENT_DIGEST &&
./bluesoc-vps start "$site" --approve "$approval" &&
"$node/kit/bluesoc-service" review "$node/tools" "$node/device"
```

Open **svc-site**, then **Add Infrastructure**, select service **site**
in **production**, live **Linux** and the configured **linux-health** device.
Register it before starting the agent. Only new receipts can enter the
service. Review the node's own data notice and any pending deliveries. **Minimal**
sends device health and operating metadata to Fleet over mutual TLS.
Only if authorized, start the separate agent.

```sh
"$node/kit/bluesoc-service" start "$node/tools" "$node/device" --allow-health &&
"$node/kit/bluesoc-service" status "$node/tools" "$node/device"
```

Confirm a new `endpoint_health` in **fleet-site** and a `heartbeat` for
**linux-health** in **svc-site**. Check both timestamps. A panel stop
leaves the agent independent. It may queue locally until the panel returns.
Pausing the service source suspends only the copy from Fleet. Pause the
agent locally before maintenance. A local `resume` clears its pause gate.
Review the selection and explicitly start when ready.

**Custom requires a separate enrollment.** Review the node kit's
`FLEET.md` first. For a reviewed unit, use the Custom state directory for
`status` and replace the binding command with
`./bluesoc-vps bind-agent "$site" linux-selected --unit shop.service`.
The optional switches `--login-outcomes` and `--process NAME` select
login outcomes and an exact process name. They cannot authorize a local
file or PID. The node guide covers explicit file review and optional
single-process selection. Fleet may retain source addresses, PIDs and
other enrolled data. This `bind-agent` mapping sends the service only health,
selected unit changes, selected process names and approved login outcomes.
It has no file comparison option. Review both scopes.

One device can be bound at a time. Before replacement, pause the original
agent, revoke the old service source and revoke the old **device** in
Fleet. Confirm its ID. Retain its state, queue and evidence. Enroll a
replacement with a fresh directory and source ID, then repeat the review.
Binding a device does not revoke another device.

## Back up the site and local Fleet together

For `--local-agent`, a database alone is insufficient. Pause the agent and
inspect pending records, then stop Lite. Retain the private agent identity,
queue and authorized exports separately. Use an unused snapshot path under
a private directory. Create its parent only once. For a Custom enrollment,
substitute its device directory below.

```sh
"$node/kit/bluesoc-service" pause "$node/tools" "$node/device" &&
"$node/tools/bluesoc-agent" queue -state "$node/device" &&
./bluesoc-vps stop "$site" &&
mkdir -m 700 "$HOME/bluesoc-pairs" &&
snapshot="$HOME/bluesoc-pairs/current" &&
./bluesoc-vps backup-site "$site" "$snapshot"
```

The snapshot includes private signing keys, enrollment and revocation
state, links, source selection and full SQLite evidence. Store it encrypted
with restricted access. Keep the printed manifest SHA-256 separately.
The snapshot omits the owner credential, agent keys, queue and exports.

For an isolated restore test, use the same panel and receiver ports and
the same inbox option. The example uses the default panel port without
an inbox. Keep the original stopped. Use a new directory and the recorded
digest from your separate copy. A missing or exchanged part fails validation.

```sh
copy="$HOME/bluesoc-recovered" &&
expected=RECORDED_SNAPSHOT_SHA256 &&
./bluesoc-vps init "$copy" --local-agent 18443 &&
./bluesoc-vps restore-site "$copy" "$snapshot" --sha256 "$expected" &&
./bluesoc-vps review "$copy"
```

The restored site has a new owner credential. Secure it and follow the
initial access procedure. Review the new approval. Keep agents paused
while checking the latest revocations, outstanding grants, device identities,
pending notifications and file baselines. Changes after the backup may be
absent. Original exports remain separate. The restored file targets are
empty. Confirm any changed baseline before reading. If recovery was
interrupted, keep the partial directory for inspection and repeat into
another fresh directory. Never remove a lock or restore marker to force
startup. Confirm a new heartbeat after resuming the approved node.
## Check a stalled source

```sh
./bluesoc-vps diagnose "$site"
```

`status` reports the local process. `diagnose` also checks the approved
files, their sizes and free bytes on the evidence filesystem. It needs
no token. A ready process can still have stopped readers. In
**Infrastructure**, inspect the latest check and receipt for each source.

* `storage=below_reserve` means less than 512 MiB is free. Keep all
  evidence, source files and backups. Increase the available storage.
  Each write needs additional space for four times its normalized batch.
  Active readers retry automatically. Confirm fresh receipts and compare
  counts after recovery.
* If `storage_limit` persists, check the service workspace limits of
  100,000 records and 128 MiB of normalized evidence. More disk space
  alone cannot raise those limits. Stop the site, preserve a verified
  backup and retain pending exports for review.
* `approval=changed` requires a new review before restarting. Check the
  kit, owner policy, configuration and export identities. For a rotated
  file also review the old position and new baseline in the panel before
  authorizing a read from the beginning. Preserve the previous file.
* A final line without a newline remains pending across restart. Check
  that the approved exporter finishes complete lines before retrying.

## Replace a retired source

Use **Pause** for a temporary interruption. For a permanent replacement,
first revoke the original registration in the panel and stop its exporter.
Stop Lite and keep all prior records. Select a fresh, short lowercase ID,
for example `node_two`. The command below prepares a separate empty Linux
export. It never changes the SQLite catalog or revokes access itself.

```sh
./bluesoc-vps stop "$site" &&
./bluesoc-vps replace-source "$site" linux node_two &&
./bluesoc-vps review "$site"
```

Review the new selection. Repeat the explicit start with its **new** digest.
Register live source `node_two` for `linux-vps` and direct the approved
exporter to `inputs/replacement-node_two.jsonl`. Confirm a fresh heartbeat
and the original evidence. The prior file stays in place. To replace the
proxy or application, use `nginx` or `app` and its own unused source ID.
For rotation of an existing export, inspect the changed file and earlier
checkpoint in the panel before choosing a new baseline.

## Stop, recover and update

* Closing the browser leaves the server, readers and any authorized local
  notification delivery running. **Pause** on a source stops its reader and
  retains its position. **Resume** can process a backlog. **Revoke** removes
  that registration from active use. Existing evidence stays available.
* `stop` ends the panel and its background workers via a private Unix socket.
  Exporters run independently. Keep files available and monitor free space.
  A stopped panel cannot detect or deliver events. A whole-VPS outage needs
  independent monitoring on another machine.
* The manager rechecks consent before up to two recovery attempts after an
  unexpected signal. It does not install itself for boot. To opt into the
  example systemd **user** unit, first stop detached mode. Review all paths
  and replace `REPLACE_AFTER_REVIEW` with the current approval digest.
  Install and explicitly enable it through the user manager. Use one manager.
  Boot availability depends on the server's user-session policy. Disable
  the unit before maintenance or removal. For a separate check without
  changing login or startup settings, see `docs/service-vps-vm.md` in
  the source checkout.

To revoke the owner credential, stop Lite and keep your secret manager
available. Check that the former transfer file has been removed. Generate
a replacement and review its new approval digest.

```sh
./bluesoc-vps stop "$site" &&
./bluesoc-vps rotate-owner "$site" &&
./bluesoc-vps review "$site"
```

Transfer the new `owner.token` privately. Start with the newly approved
digest, confirm access, then remove that transfer copy. The former token
can no longer unlock the API. Replace the approval digest in any enabled
unit before re-enabling it.

For a **profile without Fleet**, use the current approval and a fresh
snapshot directory for this restart and offline backup. A local Fleet
profile requires the paired commands described above.

```sh
./bluesoc-vps restart "$site" --approve "$approval" &&
./bluesoc-vps stop "$site" &&
./bluesoc-vps status "$site" &&
mkdir -m 700 "$HOME/bluesoc-snapshots" &&
./bluesoc-vps backup "$site" "$HOME/bluesoc-snapshots/site.db"
```

Use a fresh snapshot name each time. Backup verifies the stopped evidence
database. Store its configuration, secret and exports separately. Test a
trusted backup with `restore` in a **new** profile on an isolated machine.
The command refuses an existing destination and starts no server.

```sh
copy="$HOME/bluesoc-restore" &&
./bluesoc-vps init "$copy" --port 8134 &&
./bluesoc-vps restore "$copy" "$HOME/bluesoc-snapshots/site.db"
```

The restored profile has its own owner credential. A stored read position
is tied to the original file and path. Changed files require operator review.
Keep the original evidence. Never reset a position by deleting the database.

For updates verify the new kit in a sibling directory. Stop, back up and
retain the original kit. From the new kit run `review` against the **same**
data directory. Approve its new digest and start explicitly. Confirm the
existing history and one fresh event. Roll back only with a compatible
version and a verified backup. To remove the software, disable any enabled
unit, stop the service, confirm `stopped` and remove only the verified kit
directory. Preserve the private data directory and backups.
