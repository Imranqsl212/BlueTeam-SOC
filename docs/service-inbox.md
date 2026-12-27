# Blue Inbox for one Linux service

The Russian guide is available as `service-inbox.ru.md` in the source checkout and `README.ru.md` in the kit.

Blue Inbox receives Blue SOC notifications on the same machine. It keeps a private, restartable list of incident, recovery and channel-test receipts. The command line can show unread items and mark selected items as read. It runs independently of the browser. It requires an ordinary account, a local filesystem with locking and a trusted single-owner machine. No root privileges, runtime package manager, Node.js or third-party account are required on the VPS.

Use a separate directory and port for each recipient. A local process can reach a loopback listener. The workspace, service, receiver and message checks enforce intended routing but do not authenticate the sending process. Keep the port private and never expose it through a proxy. The running listener makes no outgoing connection. The optional local test command contacts only this machine. Read and checkout operations have no HTTP route. An outage of the whole machine requires independent monitoring elsewhere.

## Verify and install the local kit

Before registering a Fleet file check, upgrade Blue Inbox and the sender
to the same build. Start with the receiver. The source checkout includes
configuration details in `docs/service-integrity.md`. Older
receivers reject `file_review` with HTTP 400. Blue SOC marks such a delivery
as rejected and does not retry it. After an upgrade, check for rejected
messages in delivery history and review those cases in the console. A channel
test checks connectivity. It cannot prove support for a new rule.

Use a trusted copy of the kit. Compare its `SHA256SUMS` file against an independently supplied digest before running the checks below. The enclosed manifest detects transfer errors. This kit is unsigned.

From the kit directory on Linux, check every file and select the executable for the VPS. Stop on any error. Use a non-root account with a private home directory. The install example refuses an existing executable, including a symbolic link.

```sh
(
  set -eu
  umask 077
  sha256sum -c SHA256SUMS
  case "$(uname -m)" in
    x86_64) program=blue-inbox-linux-amd64 ;;
    aarch64|arm64) program=blue-inbox-linux-arm64 ;;
    *) echo "Unsupported Linux architecture" >&2; exit 1 ;;
  esac
  mkdir -p "$HOME/.local/bin"
  dest="$HOME/.local/bin/blue-inbox"
  test ! -e "$dest" && test ! -L "$dest" || exit 1
  install -m 700 "$program" "$dest"
  "$dest" help
)
```

## Set up one recipient

The following example matches a **new** Blue SOC Lite VPS profile initialized with `./bluesoc-vps init "$site" --inbox`. In that profile, register service `site` in `production` under workspace `svc-site`. The VPS profile offers the local target. It never starts this inbox or enables a route automatically.

Create the inbox once. Use a new absolute path. Reuse the same path after restarting.

```sh
umask 077
inbox="$HOME/.local/bin/blue-inbox"
state="$HOME/.local/state/blue-inbox"
"$inbox" init -dir "$state" -workspace svc-site -service site -receiver duty -port 19120
"$inbox" status -dir "$state"
```

`init` prints the matching operator configuration. If you manage a Blue SOC service configuration independently, review this entry for its `receivers` list. Use the same workspace, service and receiver on both sides. The port must be available in the range 1024 through 65535.

```json
{"workspace":"svc-site","service":"site","id":"duty","port":19120,"channel":"webhook"}
```

Run one foreground listener for the first check.

```sh
"$inbox" serve -dir "$state"
```

Wait for `Blue Inbox ready on local loopback`. In a second terminal under the same account, try one local webhook delivery. This check works before Blue SOC starts.

```sh
inbox="$HOME/.local/bin/blue-inbox"
state="$HOME/.local/state/blue-inbox"
"$inbox" test -dir "$state"
"$inbox" list -dir "$state"
```

Each `test` sends one synthetic message to the configured loopback port. It checks the HTTP 202 result and the exact stored receipt in this directory. The printed ID must match a new unread entry. This is a local recipient check. It leaves no entry in Blue SOC and never enables a route. If the result is unconfirmed, **keep the printed ID**. Each new `test` sends a separate message with its own ID.

Replace `DELIVERY_ID` with all 64 lowercase hexadecimal characters from the command or the panel. The following lookup works with the listener stopped and also finds receipts outside the default list. It reads this inbox without sending a request, writing files or marking a message as read.

```sh
"$inbox" receipt -dir "$state" -id DELIVERY_ID
```

* `retained` gives the local `received_at` and, when present, `checked_at`.
* `rotated` gives `rotated_at` and the earliest possible cleanup time, `earliest_expiry`. Only the duplicate record remains. Cleanup can happen later.
* A missing ID, a busy inbox or a read failure exits with an error. Delivery remains unconfirmed. Check the original directory, the full ID and the sender's status. Retry the lookup after a busy period. A newer message may still be in flight, or a prior receipt may have expired.

A match confirms a local record for this ID. It cannot tell you whether the sender received a reply, the channel is currently running or an analyst acknowledged the delivery. If a write was unconfirmed, reading the ID alone cannot prove the filesystem finished synchronizing the change. A lookup never retries a delivery.

Next, use a local session or an administrator account to open the service's **Notifications** view. Under **duty**, select **Send test notification** once. This separate test checks the sender, queue and recipient together. It leaves the delivery rule unchanged. Wait for **Accepted by channel** on the new **Test** entry, expand **Delivery ID** and match all 64 characters to the local list. The earlier CLI test has its own ID.

```sh
inbox="$HOME/.local/bin/blue-inbox"
state="$HOME/.local/state/blue-inbox"
"$inbox" list -dir "$state"
"$inbox" status -dir "$state"
```

The list starts with the newest unread item and shows at most 20 by default. `status` validates the journal and reports counters. It cannot prove the listener is running. Check the actual receipt before enabling the desired minimum severity. Review alerts in Blue SOC before taking action.

Replace `DELIVERY_ID` with one exact 64-character ID from the list. Checkout is local and idempotent. It never acknowledges a delivery in the panel, closes a case or changes a policy. Use the panel's separate acknowledgement for the analyst audit trail.

```sh
"$inbox" checkout -dir "$state" -id DELIVERY_ID
"$inbox" list -dir "$state" -all -limit 50 -json
```

For a first check, run `checkout` on the panel test ID. Wait for the delivery list to update. If nobody has acknowledged that test, **No human acknowledgement** should still appear. After reviewing the message, select **Acknowledge** on that same entry to record your name and time in Blue SOC. A local user, administrator, analyst or approver can do this. Confirm the name and time in the panel. This action leaves the local read time unchanged.

To mark several reviewed messages in one update, supply a separate `-id` for each. Replace both placeholders below with actual IDs. The command accepts up to 20 distinct retained IDs. It refuses the entire selection if an ID is invalid, repeated in the command, missing or already rotated out. Existing read times survive a repeat. A single ID returns one JSON object. Several IDs return an array in the requested order. There is no bulk action for unselected messages.

```sh
"$inbox" checkout -dir "$state" -id FIRST_DELIVERY_ID -id SECOND_DELIVERY_ID
```

## Optional user service

Stop the foreground command with Ctrl+C. Review `blue-inbox.service` in the verified kit. It uses the installation and state paths above. For a different path, change the local unit after verification. Run one listener per directory. On a system with a [systemd user manager](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html), explicitly opt in from the kit directory.

```sh
(
  set -eu
  umask 077
  units="$HOME/.config/systemd/user"
  mkdir -p "$units"
  test ! -e "$units/blue-inbox.service" && test ! -L "$units/blue-inbox.service" || exit 1
  install -m 600 blue-inbox.service "$units/blue-inbox.service"
  systemctl --user daemon-reload
  systemctl --user enable --now blue-inbox.service
  systemctl --user status blue-inbox.service
)
```

Repeat the channel test after switching modes. The example [restarts on failure](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html) with a five-second delay and a four-start limit in 90 seconds. Availability after logout or reboot depends on the host's user-session policy. If the user manager is unavailable, use foreground mode with an approved local supervisor.

## Delivery and recovery

* The local test receiver listens on `127.0.0.1:19120` and accepts only HTTP `POST /notify`. Each JSON message has a 4 KiB limit, a fixed summary and a matching idempotency key. Raw events, headers, credentials and analyst notes are excluded. The text and route templates can still reveal operational details. Keep the directory and backups private.
* A successful new receipt returns HTTP 202 after writing and synchronizing the replacement journal and its directory. A repeated ID with the same body returns 200 and creates no second item. A changed body under an existing ID returns 409. A wrong workspace, service or receiver returns 403. Check the sender's configured identity and use matching sender and receiver versions.
* The private journal has a 2 MiB limit. It keeps up to 256 items. When full, the oldest checked item can rotate out. An unread item can never rotate out. After rotation, up to 4,096 delivery IDs and body digests protect against duplicate receipts for at least 30 days. Expired digests are removed on a subsequent new receipt. A redelivery after expiry can create a new item.
* During HTTP delivery, the receiver retries a busy journal lock for up to 500 ms. A short concurrent read can finish within the same delivery attempt. If the journal stays busy, the receiver returns 503. A cancelled request stops waiting. Local commands still report lock contention immediately. HTTP 507 means the recipient could not confirm storage. The panel reports `receiver_storage_unavailable` for this response. Review `status` locally. Never edit or truncate the journal to free space. Monitor the panel's failed and dropped counters. A full panel queue can drop new notifications.
* The panel retries temporary failures for up to 12 automatic attempts per cycle. If these are exhausted, repair the receiver and test it first. The panel can retry an eligible, current incident or recovery using the same delivery ID. The panel and inbox both need to be running for delivery.

## Check storage pressure

`status` includes a `storage` object with the current journal size, limit, free bytes for this account and the minimum free space for each write. A complete temporary snapshot can coexist with the old file during a durable replacement. Local checkout requires 2,162,688 free bytes, the 2 MiB limit plus 64 KiB of headroom. Admitting a new receipt requires twice that amount, 4,325,376 bytes, to leave room for one more checkout. This check reserves no physical blocks. Other writers, quotas and filesystem errors can still prevent a write.

At 3 MiB free, new receipts pause while checkout remains available. At zero free bytes, both kinds of updates pause. An already accepted duplicate or repeated checkout can still succeed without a new write when the state is readable. Look for `storage.receive_block` and `storage.checkout_block`. Both fields are omitted when clear.

| Reason | What to do |
| --- | --- |
| `insufficient_space` | Free space outside the journal and check the available byte count again. |
| `space_check_failed` | Resolve the local filesystem error before sending more messages. |
| `unread_limit` | Review unread items and check out at least one. |
| `receipt_limit` | Wait for the next eligibility time in `next_receipt_expiry`. Old digests expire when another new message arrives. |
| `journal_limit`, `storage_unavailable` or `write_unconfirmed` in the HTTP reply | Check the private files, available storage and verified backups. Check the original ID with `receipt`. After repair use a panel retry only when eligible. |

## Backup, restore and removal

Pause the corresponding route and stop the listener first. Reconcile any request already in flight. Stop foreground mode with Ctrl+C or run `systemctl --user disable --now blue-inbox.service` for the unit. The panel's evidence backup does not include this private journal.

Keep a fresh, private backup directory for each stopped snapshot. Verify a copy before relying on it.

```sh
(
  set -eu
  umask 077
  backup="$HOME/blue-inbox-snapshot"
  mkdir -m 700 "$backup"
  cp -p "$HOME/.local/state/blue-inbox/inbox.json" "$backup/inbox.json"
  "$HOME/.local/bin/blue-inbox" status -dir "$backup"
)
```

After a storage failure, preserve the original directory. If its checksum or ownership check fails, the inbox refuses the file. Restore the verified `inbox.json` into a **new** private directory under the same account, with mode 700 on the directory and 600 on the file. Run `status` there and compare the recipient and counts. Do not run `init` on a restored copy. Start only the selected copy and verify a fresh channel test before resuming the route. A backup predating some receipts can lose local read marks or allow those deliveries to reappear.

To remove the executable, pause delivery and stop the listener. Disable the user service if installed. Remove only the verified executable and unit, then reload the user manager. Preserve the private journal and snapshots according to the owner's retention policy.

## Build from source

From a trusted Blue SOC source checkout with the [Go toolchain](https://go.dev/doc/install/source) specified in `go.mod`, use a new absolute output directory. The offline script builds both Linux architectures in sequence with CGO disabled. It writes checksums, this guide, the optional unit and licensing files. The script starts no service and changes no host settings.

```sh
sh ops/service-inbox/build.sh "$HOME/blue-inbox-kit"
BLUE_TEST_INBOX_KIT="$HOME/blue-inbox-kit" go test -run TestLinuxKit -count=1 ./tests/serviceinbox
```

The kit test inspects hashes, architecture, Go build metadata and static ELF linkage. It does not execute Linux binaries on another operating system.

For an optional process-level exercise, use Python 3 and a local Docker engine with a cached `debian:bookworm-slim` image matching the machine's CPU. Supply the verified checksum of the **manifest file** as `MANIFEST_SHA256`. Use `--context desktop-linux` for Docker Desktop on macOS.

```sh
python3 -I -B tests/serviceinbox/verify-linux.py "$HOME/blue-inbox-kit" MANIFEST_SHA256 --context default
```

The exercise compiles a temporary Go test client locally and runs the selected executable as an unprivileged user. The guest permits only active loopback addresses and rejects every other active interface. Inactive devices with no addresses may exist. It has read-only root, a 48 MiB temporary filesystem for executables, 6 MiB of separate temporary storage for state, half a CPU, 96 MiB of memory and a 48-process limit. It receives the client and inbox through standard input, with no host mounts, ports or image pulls. It checks test and incident delivery, HTTP 507 with 3 MiB of free state space, local checkout under pressure, restart, a duplicate receipt and a matching recovery after releasing the temporary allocation. On an ARM64 engine with existing x64 translation, add `--also-emulated` for a second guest. That result is labeled **EMULATED**. It also checks two standalone deliveries, a batch checkout, its replay and three receipt lookups while running, stopped and restarted. It does not start the optional systemd unit.

To include the actual SQLite sender, set `ZIG` to the absolute path of a trusted local Zig executable with a Linux musl cross compiler. This builds the test client with CGO. The packaged inbox remains a standalone executable.

```sh
python3 -I -B tests/serviceinbox/verify-linux.py "$HOME/blue-inbox-kit" MANIFEST_SHA256 --context default --zig "$ZIG"
```

This additional test uses two temporary filesystems. The sender's SQLite queue stays writable while the recipient has 3 MiB and then zero bytes free. Two incidents and their recoveries wait in the queue. The test checks four storage failures, verifies a receipt lookup with zero free bytes and confirms unchanged journal contents. It reopens SQLite and restarts the recipient under pressure. It checks message IDs, retry deadlines and attempts across the restart. After releasing the temporary allocation, it expects five accepted receipts including the original channel test, one retained local checkout and each recovery after its own incident. It also checks SQLite integrity and references. The test covers recipient pressure and orderly restarts. Failure of the sender's disk or the whole machine requires a separate exercise.

| Exercise | Guest memory limit | Initial five-request exercise on an ARM64 engine |
| --- | --- | --- |
| Native ARM64 | 96 MiB | Passed the five requests, checkout and restart. |
| Translated x64 | 96 MiB | Failed when the kernel stopped two processes at the memory limit during the first status check. |
| Translated x64 with `--also-emulated --emulated-memory-mib 192` | 192 MiB | Passed the same exercise with unchanged executable bytes and storage thresholds. |

These limits cover the entire guest, including its temporary files, test client and any translation process. They do not establish a minimum RAM requirement for the application. Native Linux x64 still requires a separate run.
