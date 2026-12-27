# I have one website on a VPS

[Русский](one-site.ru.md) · [Full setup and recovery](service-vps.md)

## Ubuntu 24.04 x64 with systemd

Use this path for a new installation of the local candidate with
**one-site.sh**. For an existing site, skip installation and go to
**Pause, recover and remove** or **Existing manual profiles** below.
The panel and Blue Inbox stay on this server. A receipt in Blue Inbox
confirms local storage. It does not page a phone or cover a whole-host outage.

Use an ordinary dedicated account with an active systemd user session,
a local home directory and more than 512 MiB free beyond installation,
evidence and backup space. The installer uses sh, GNU coreutils, grep,
sed, cmp, flock and systemctl. No compiler, Node.js, Docker or root is needed.
For background operation across logout and boot, ask the administrator
to arrange user lingering. Confirm **linger=yes** and check again after a
reboot. Installation never changes login policy, Nginx or traffic.

Before installing, reserve loopback ports 8123 and 19120. Use the default
`$HOME/.config` and a home owned by this account, writable only by its owner.
Check that the site can provide a separate, approved JSONL export for each
selected reader. Reading standard access logs directly requires conversion.
The installer does not generate those exports or change your logging setup.

Verify the unsigned console and Blue Inbox kits against separately trusted
SHA-256 values before opening them. Unpack the console archive into a new
private directory with its outer folder removed. Place the contents of
the separate receiver kit directly in `$HOME/verified-inbox`, with its
own `SHA256SUMS`. The installer sets up the receiver. Skip the standalone
Inbox installation and its optional unit. Two listeners cannot share the
same port. The optional Linux node kit is separate. This profile never
installs an endpoint or enables host observation.

Run in the extracted console directory. Stop on the first error.
Keep that directory. The installed release contains the programs, while
`one-site.sh` stays in the verified kit. Return there for each new session.
After an upgrade, use the corresponding new console directory.

```sh
umask 077 &&
sha256sum -c SHA256SUMS &&
(cd "$HOME/verified-inbox" && sha256sum -c SHA256SUMS) &&
sh one-site.sh install "$HOME/verified-inbox" &&
sh one-site.sh review
```

This creates private data under `$HOME/blue-soc-site` and starts nothing.
Save `$HOME/blue-soc-site/site/owner.token` directly in a password manager.
Keep it out of commands and URLs. Review the three empty exports and the local ports.
Only after agreeing, replace `REVIEWED_DIGEST` with the non-secret
`approval` value from the review. This starts both user services and
configures them to run when the user manager starts.

```sh
sh one-site.sh enable REVIEWED_DIGEST &&
sh one-site.sh status
```

Wait for both services to be active and `panel=ready`. If startup is
in progress, repeat status. Use a private tunnel to the same loopback
port. Open the `services_url` from status in your browser. Check that it uses
HTTP and points to `127.0.0.1:8123/#services?workspace=svc-site`.
Check **Workspace ID** before entering the owner token. If you see
`demo-third-export`, replace it with `svc-site`. After successful sign-in,
confirm the saved copy and remove only the token transfer file.
Keep `access.json`. The **owner** has the Lite **admin** role for **svc-site**
only. This account can manage sources and delivery, save a regression test
and confirm a filter for this service. It cannot create workspaces, approve
Team requests or apply a traffic restriction here.

### Verify the website and the channel separately

1. In **Add Infrastructure**, select the configured live readers for
   **site** in **production**. Use route `/api/orders` for practice.
   Nginx uses **edge / edge-vps**, the app uses **backend / app-vps**.
   Review each reader before connecting it. A missing reader requires a
   separate approved export. Cancel setup if the only data available is
   a full access log. Keep request-ID trust off unless the gateway replaces
   inbound IDs, generates unique IDs and is the only ingress.
2. The same account must append one cleaned JSON object per line to
   `$HOME/blue-soc-site/site/inputs/nginx.jsonl` and
   `$HOME/blue-soc-site/site/inputs/app.jsonl` respectively.
   Keep files at 0600 and directories at 0700. See the [input examples](service-vps.md).
   Never give the web server access to the data directory.
   Open **Infrastructure → Check sources and notification delivery**.
   Compare **Last successful check** with **Last record received** for
   each reader. Reading an empty file can succeed. In **Log Explorer**
   verify a fresh ordinary request from **each source** by route, status,
   occurrence and receipt time. A Fleet heartbeat confirms device contact
   only. Public availability needs a separate check from outside the server.
3. Run `sh one-site.sh test-inbox` to check the listener and its journal
   only. The separate panel test under **Notifications → duty** verifies
   the queue too. Choose **Send test notification** once. The first message
   confirms queueing. Look for **Test · Accepted by channel** and the time
   under that ID, or check **Delivery history → Delivery ID** for the same
   receiver. The CLI and panel tests have distinct IDs. Replace `DELIVERY_ID`
   below with all 64 characters from the panel test.

```sh
sh one-site.sh receipt DELIVERY_ID &&
sh one-site.sh inbox
```

Once the local receipt matches, you can enable incident notifications.
Under **duty**, choose **Send incident updates**, set **Minimum severity**
and select **Preview route**. Check which incidents would qualify before
choosing **Save route**. Earlier incidents will not be sent again.

With the browser closed, both services must keep running for local
delivery on port 19120. The listener accepts local requests without
verifying the sending process. Use a trusted single-owner host and keep
both ports private.

From the verified console folder, `sh one-site.sh inbox` shows up to 20 recent unread
messages. The two commands above also work while paused and leave read
marks unchanged. A `retained` receipt shows when the message arrived.
After rotation, `rotated` confirms only that the ID is still on record.
That record can expire 30 days after rotation. If a lookup fails, check
the queue and retries, then look up the original ID again. A fresh test
gets a new ID.

**Optional read mark.** At 256 unread messages the inbox stops accepting
new messages. After reading a retained item, replace `REVIEWED_DELIVERY_ID`
with its full ID to mark that item as read. This leaves the panel's
acknowledgement and case status unchanged.

```sh
root="$HOME/blue-soc-site" &&
bin="$root/release-$(cat "$root/current")" &&
"$bin/blue-inbox" checkout -dir "$root/receipts" -id REVIEWED_DELIVERY_ID
```

### Check a filter from an incident

1. Choose **Overview → Review cases**. Select the **API availability** row
   for the route and time you want, then expand **Regression test**.
   **Open incident** on the overview goes to one priority case only.
   The gateway filter needs complete, unambiguous pairs
   of gateway and application records, including 5xx and 2xx responses on
   the same route. Pairing requires a trusted gateway ID on both sources.
   If you cannot establish that trust, keep it off and review each source
   separately. Never trigger errors on a live site to complete this step.
2. Review the expected matches and exclusions. Choose **Save regression
   test → Check impact**. In **Rule impact**, keep **Saved test** or choose
   **Service history** and a UTC interval. Click **Check impact** to run
   the comparison. Review the changed records and any missed examples.
   Resolve a failed check or insufficient coverage before proceeding.
3. The same rule ID covers the whole site. If you monitor two routes,
   save a test for each and include both in one draft, for example
   `route: ['/api/orders', '/api/basket']`. Check **Service history**
   and both saved test results. A new revision replaces the previous
   filter for that ID. If the draft is already active, check the existing
   filter under **Monitoring new events**.
4. To enable an eligible passing draft, choose **Monitor new events**, check the
   service and rule digest, then **Confirm**. Only records committed after
   confirmation can match, even if their event time is older. The filter
   leaves case history, incident thresholds, notifications and traffic
   unchanged. Choose **Tests → Refresh checks**, then expand the service
   under **Monitoring new events** to inspect retained matches and their IDs.

### Pause, recover and remove

`sh one-site.sh pause` stops and unregisters both units. It keeps their
approval, queue, evidence and receipts. Pause the upstream exporter
separately. Resume with `sh one-site.sh resume` if the reviewed scope has
not changed. After reboot, check status, a fresh record from each source
and a new channel receipt.

#### Back up before an upgrade

Verify the new delivery against its own separately supplied SHA-256.
Prepare both kits in fresh directories, here `$HOME/verified-console-next`
and `$HOME/verified-inbox-next`. Keep the previous kits and access policy
private. Stop the exporter, check outstanding deliveries and return to
the **previous** verified console folder. Keep this shell open. Use a new
backup directory each time.

```sh
sh one-site.sh pause &&
root="$HOME/blue-soc-site" &&
bin="$root/release-$(cat "$root/current")" &&
copy="$HOME/blue-site-backup" &&
mkdir -m 700 "$copy" &&
"$bin/bluesoc-vps" backup "$root/site" "$copy/site.db" &&
cp -a "$root/receipts" "$root/site/inputs" "$copy/" &&
"$bin/blue-inbox" status -dir "$copy/receipts"
```

#### Check the copy

Keep the original services paused. Test the backup in a fresh, isolated
profile. The database, approved export files and private Inbox journal
are separate. These commands leave the copy stopped.

```sh
restore="$HOME/blue-site-restore" &&
"$bin/bluesoc-vps" init "$restore" --port 8143 --inbox &&
"$bin/bluesoc-vps" restore "$restore" "$copy/site.db" &&
mkdir -m 700 "$restore/receipts" &&
cp -p "$copy/receipts/inbox.json" "$restore/receipts/inbox.json" &&
"$bin/blue-inbox" status -dir "$restore/receipts" &&
"$bin/bluesoc-vps" review "$restore"
```

Compare the Inbox counts. Keep the backup untouched. Secure the fresh
credential from `$restore/owner.token`. Copy only approved exports from
`$copy/inputs` into the matching empty files under `$restore/inputs`.
Keep file mode 0600. Recheck the copy with `"$bin/bluesoc-vps" review "$restore"`.

For a running rehearsal, isolate the copy from any active recipient on
port 19120. Pending deliveries can retry. If you approve the restored
scope, replace `RESTORE_DIGEST` with the copy's approval value in
`"$bin/bluesoc-vps" start "$restore" --approve RESTORE_DIGEST`.
Check history on port 8143. For each changed file, verify its
source and contents before choosing **Infrastructure → Review rotation →
Confirm and read from start**. Check duplicate counts and retained event IDs.
Stop with `"$bin/bluesoc-vps" stop "$restore"` before continuing.
`one-site.sh` always controls the original site.

#### Upgrade the managed site

Keep both units paused. Use the new console and its matching receiver.
If you chose different fresh names, use them throughout. Stop on any error.

```sh
cd "$HOME/verified-console-next" &&
sha256sum -c SHA256SUMS &&
(cd "$HOME/verified-inbox-next" && sha256sum -c SHA256SUMS) &&
sh one-site.sh upgrade "$HOME/verified-inbox-next" &&
sh one-site.sh review
```

Upgrade clears the previous approval. Review the new scope. If you agree,
replace `NEW_REVIEWED_DIGEST` with the **approval** just printed. Stay in
the new console directory.

```sh
sh one-site.sh enable NEW_REVIEWED_DIGEST &&
sh one-site.sh status
```

Confirm both services are active, `panel=ready` and the earlier history
is present. Resume the exporter. Check a fresh record from each source
and match a new channel test to its receipt.

#### Roll back or remove

If an upgrade fails, stop the exporter and pause both services. Preserve
the newer state. Use the prior verified programs and a fresh restore of
the **pre-upgrade** backup for rollback. Never point an older program at
the newer database. Replaying reviewed HTTP exports cannot recover later
notes, queue changes or read marks. Reconcile these separately before
resuming delivery.

Use **pause** for a reversible stop. After a verified offline backup,
`sh one-site.sh remove` unregisters both services and deletes all installed
releases and the current selection. It keeps the private site, credentials,
exports and receipts. The remaining directory blocks a new `install`, and
`upgrade`, `resume` and the receipt shortcuts require installed programs.
To return after removal, recover into a fresh environment with the saved
kits and backup. Keep the original directory intact.

### Existing manual profiles

An earlier RC3 installation without `one-site.sh` uses the manual manager.
Keep using that profile even when a new kit includes the installer.
Skip `one-site.sh install` and `upgrade`. Follow the [manual update and
recovery guide](service-vps.md) in the verified kit.

Stop the exporter, the original manager and any separately installed
receiver. Back up the stopped profile, exports and any Inbox journal.
Local Fleet profiles require the paired `backup-site` and `restore-site`
commands. Test a restored copy first. From the new verified console, run
`./bluesoc-vps review "$site"` with `site` set to the existing data
directory. Restart any separately managed receiver. Use the new approval
for `./bluesoc-vps start "$site" --approve NEW_REVIEWED_DIGEST` in detached
mode or update and start your existing user unit. Use only one manager.
Resume exports. Check the earlier history, a fresh record and, if
configured, a new receipt.

<!-- manual-profile -->

Received a folder with `linux-kits/` and `inbox/`?
[Unpack the two kits for systemd](one-site-folder.md) before installing.

## Manual practice profile without systemd

Use a fresh, private **practice** directory on an authorized Linux VPS.
This walkthrough uses one synthetic Nginx line without sending traffic to your site.
The local, unsigned Lite package needs GNU tar, gzip and coreutils. No
compiler or root access is needed. Keep more than 512 MiB free after
installation, plus room for data and backups.

## Start privately

Check the archive's SHA-256 against a trusted value obtained separately.
Start in the archive directory under an ordinary account. Replace
`linux-arm64` with `linux-amd64` for x64. Stop at any error.

```sh
umask 077 &&
archive=blue-soc-vps-linux-arm64.tar.gz &&
sha256sum -c "$archive.sha256" &&
mkdir -m 700 "$HOME/bluesoc-vps" &&
tar -xzf "$archive" --strip-components=1 -C "$HOME/bluesoc-vps" &&
cd "$HOME/bluesoc-vps" &&
sha256sum -c SHA256SUMS &&
site="$HOME/bluesoc-data" &&
./bluesoc-vps init "$site" &&
./bluesoc-vps review "$site"
```

Save the secret from `owner.token` in the private data directory directly
in your password manager. Never put it in a command or URL. Review the
files and local port. If you agree, use the printed **approval digest**
in place of `REVIEWED_DIGEST`. Keep this shell open.

```sh
approval=REVIEWED_DIGEST &&
./bluesoc-vps start "$site" --approve "$approval" &&
./bluesoc-vps status "$site"
```

Continue when `status` shows `ready`. If startup was interrupted,
[check the existing site](#return-to-an-existing-site) first.
Open the panel over HTTP at the local address `127.0.0.1:8123` through
your existing private tunnel on the same port. Never expose the console
publicly. Unlock **svc-site** using
the saved token. Confirm access, then remove only the transfer copy
`owner.token`. Keep `access.json`.

## Verify the first record

Open **Add Infrastructure → Website · Nginx → Configured live reader**.
Select `site` and `edge` for `edge-vps`. Choose **Review connection**, set
the name to **Shop** and keep `site` in `production`. Set the only route to
`/api/orders`. Leave extra sources and trusted request IDs off. Confirm
permission and select **Connect sources**.

Append this test line **once** in the fresh practice site. Repeating it
with a new time and the same ID creates a conflict.

```sh
now=$(date -u +%Y-%m-%dT%H:%M:%SZ) &&
printf '{"ts":"%s","id":"first-check-1","method":"GET","route":"/api/orders","status":200,"request_time":0.024}\n' "$now" >> "$site/inputs/nginx.jsonl"
```

Open **Log Explorer**. Find source `edge`, GET `/api/orders`, status 200 and
24 ms. Select the row and compare **Occurred** and **Received**. After
restarting, confirm the same event ID appears once.

```sh
./bluesoc-vps restart "$site" --approve "$approval" &&
./bluesoc-vps diagnose "$site"
```

For real use, create a separate profile. Stop the practice site before
reusing its port. Arrange an approved append-only
[redacted export](service-input.md) under the same account. Give no web
server access to the private data directory. If you also export application
records, [check the two samples offline](service-input-pair.md) before
connecting either reader. Then check a fresh event.
If your application runs on the same VPS, you can separately approve a
[local readiness check](service-vps.md#optional-local-application-check).
This cannot verify public uptime.

## Stop or revoke

**Pause reader** suspends ingestion. **Revoke source → Confirm revocation**
retires a source. Neither action erases input files or prior evidence.
Check the [retention policy](service-console.md#review-storage-and-retention)
and stop the exporter separately.
Closing the browser leaves readers running. These commands stop Lite and
should report `stopped`.

```sh
./bluesoc-vps stop "$site" &&
./bluesoc-vps status "$site"
```

To retire the owner credential, follow the stopped `rotate-owner` procedure
in the full guide.

If a signal kills a running Lite process, its manager can retry twice with
the same approval. While Lite is down, ingestion and notifications stop.
Preserve the export file. After recovery, run `diagnose` again and verify
a fresh event. Monitor whole-server outages independently.
This launch does not configure startup after a reboot. The
[systemd user service check](service-vps-vm.md) requires a separate VM.

## Return to an existing site

In a new shell, use `cd "$HOME/bluesoc-vps" && site="$HOME/bluesoc-data"`.
Keep the existing directories. Never repeat extraction or `init` over them.
Run `./bluesoc-vps status "$site"` and `./bluesoc-vps diagnose "$site"`.

* If `ready`, check the latest receipt in Infrastructure. Do not start a second copy.
* If `stopped`, resolve any reported issue. Run `./bluesoc-vps review "$site"`
  and repeat the approved `start` step. Only a running panel accepts `restart`.
* If readiness is unconfirmed, keep all files and check the
  [recovery guide](service-vps.md) before trying again.

For two Linux nodes or separate staff roles, follow the
[Team guide](team-services.md). Keep your Lite evidence and device queue.
Use separate Team storage and new enrollments.

This setup cannot change production traffic. Only in the
[private lab](protection-lab.md), choose **Roll back limit** on an active
measure. Confirm the restored gateway state and a new allowed request.
